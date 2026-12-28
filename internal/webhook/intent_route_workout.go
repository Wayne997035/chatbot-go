package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"context"
)

// 運動類意圖的 route（T3b 擁有）[F1204-03][F1204-12][F1204-13].

// routeLogWorkout [F1204-12] log_workout：有氧句照規則記，重訓句交既有 strengthStep；AI 路徑不套 PassesGate 與寬問句表.
// 否決（餐點句、願望句）只降級成問答、不改道；未來日與日期衝突回既有固定句；前置不成立回 routeDeclined（問答），絕不回 legacy.
// 低信心與規則 7 窄字集在分派前的 intentClarifyGate，這裡只留「非 high 不寫」的防呆.
// [F1209-08] 混合句反問在 recordWorkoutIntent（askMixedSport）.
func (h *WebhookHandler) routeLogWorkout(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	// 順序固定（裁決 X1）：先判信心，再碰 handler 欄位；TestRoutesDeclineNonHighConfidence 用空的 WebhookHandler 呼叫.
	if d.Confidence != intent.ConfidenceHigh {
		return routeDeclined
	}
	if h.workoutRepo == nil {
		return routeDeclined
	}
	ctx = withProfileNote(ctx, m.text)
	ctx = withAIStage(ctx)
	if !d.AlsoAsk {
		if !h.recordWorkoutIntent(ctx, m) {
			return routeDeclined
		}
		return routeHandled
	}
	// [F1204-13] 記錄又問：記錄、擷取回覆、問答與兩則組裝都在 composeAlsoAsk.
	return h.composeAlsoAsk(ctx, m, func(rctx context.Context) bool { return h.recordWorkoutIntent(rctx, m) })
}

// askMixedSport [F1209-08] 非重訓運動句同時帶身體資料關鍵字（「跑步 30分鐘 體重 70」）→ 重用 askWorkoutOrProfile 出反問卡、什麼都不寫，回 true；
// 不是混合句回 false（不碰回覆）. 記錄又問時卡片不接問答（否則卡片會和問答合併成同一次 Reply）.
func (h *WebhookHandler) askMixedSport(ctx context.Context, m *textMessage) bool {
	workoutText, profileText, mixed := fitness.SplitMixedSport(m.text)
	if !mixed {
		return false
	}
	markRecordSkipAnswer(ctx, skipFollowUp)
	// [F1214-38] 按鈕文字先過第三人否決（與 AI 關閉的退路共用 mixedProfileText）：按鈕送出的是新訊息，原文的第三人詞已不在，只能在這裡擋.
	return h.askWorkoutOrProfile(ctx, m, m.replyToken, workoutText, mixedProfileText(ctx, m.text, profileText))
}

// recordWorkoutIntent [F1204-12] log_workout 的記錄函式：回 false = 沒處理也沒回覆（交問答）.
// 否決與日期固定句都在這裡，所以記錄又問時它們一樣經 composeAlsoAsk 的擷取、接得到問答.
func (h *WebhookHandler) recordWorkoutIntent(ctx context.Context, m *textMessage) bool {
	// 規則 6：AI 判 log_workout 但句子像記餐 → 不寫、不改道.
	// [F1208-29] 先去掉購買詞再判：「買了」不單獨讓真運動紀錄被當記餐（決策 a7703994）；只動 AI 路徑.
	if nutrition.LooksLikeMealLog(stripPurchaseWords(m.text)) {
		return false
	}
	day, stop, handled := h.dayRoute(ctx, m, fitness.LooksLikeStrength(m.text), fitness.LooksLikeWorkout(m.text))
	if stop {
		return handled
	}
	// [F1215-44][F1215-46] 日期判完只看做完的那段：句中附註不算願望句，明天那段不寫、不送 AI.
	done, _ := workoutDone(m.text, h.dailyNow())
	m = m.withText(done)
	// 規則 6：願望句不寫（guideOrPass 不改，願望句否決在這裡做，裁決 b#9）.
	if nutrition.LooksLikePlan(m.text) {
		return false
	}
	// [F1209-08] 非重訓運動句 + 身體資料關鍵字 → 反問（餐點句、日期、願望句都已先處理）；已被通用卡反問過的訊息不再問.
	if !m.clarified && h.askMixedSport(ctx, m) {
		return true
	}
	// 有氧分支 = handleWorkoutText 的記錄分支，去掉問句閘與身體資料寫入；混合句反問已在上方 askMixedSport（非重訓運動句 + 身體資料關鍵字 → 反問，定案 463a596b 第 2 點）.
	if parsed := fitness.Parse(m.text); parsed.Activity != nil && !fitness.NeedsStrengthAI(m.text) {
		switch {
		case parsed.HasAmount():
			h.recordWorkout(ctx, m.userID, m.replyToken, parsed, workout.SourceText, day)
			return true
		case fitness.IsActivityOnly(m.text):
			h.askDuration(ctx, m.userID, m.replyToken, parsed.Activity.Name, day) // [F1214-22] dayRoute 的日期（整句只有運動名時為 0）
			return true
		}
	}
	// [F1208-21][F1208-22] 購買句（購買詞、無動作詞、無組數）不是運動紀錄：不進重訓流程、不回問組數，落問答（決策 5f885e9c）.
	if isPurchaseNotRecord(m.text) {
		return false
	}
	if h.strengthStep(ctx, m) {
		return true
	}
	return false
}
