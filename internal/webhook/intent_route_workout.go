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

// recordWorkoutIntent [F1204-12] log_workout 的記錄函式：回 false = 沒處理也沒回覆（交問答）.
// 否決與日期固定句都在這裡，所以記錄又問時它們一樣經 composeAlsoAsk 的擷取、接得到問答.
func (h *WebhookHandler) recordWorkoutIntent(ctx context.Context, m *textMessage) bool {
	// 規則 6：AI 判 log_workout 但句子像記餐 → 不寫、不改道.
	if nutrition.LooksLikeMealLog(m.text) {
		return false
	}
	offset, stop, handled := h.dayRoute(ctx, m, fitness.LooksLikeStrength(m.text), fitness.LooksLikeWorkout(m.text))
	if stop {
		return handled
	}
	// 規則 6：願望句不寫（guideOrPass 不改，願望句否決在這裡做，裁決 b#9）.
	if nutrition.LooksLikePlan(m.text) {
		return false
	}
	// 有氧分支 = handleWorkoutText 的記錄分支，去掉問句閘、混合句反問、身體資料寫入.
	if parsed := fitness.Parse(m.text); parsed.Activity != nil && !fitness.NeedsStrengthAI(m.text) {
		switch {
		case parsed.HasAmount():
			h.recordWorkout(ctx, m.userID, m.replyToken, parsed, workout.SourceText, offset)
			return true
		case fitness.IsActivityOnly(m.text):
			h.askDuration(ctx, m.userID, m.replyToken, parsed.Activity.Name)
			return true
		}
	}
	if h.strengthStep(ctx, m) {
		return true
	}
	return false
}
