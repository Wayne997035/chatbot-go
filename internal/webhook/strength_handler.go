package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"log/slog"
	"math"
	"time"
)

// 重訓 AI 解析的上限與等待時間.
const (
	// strengthDailyLimit [F1203-06] 每人每天（台灣日）最多叫幾次重訓 AI；超過走依組數數的退路（決策 81a5d4b4）.
	strengthDailyLimit = 20
	// strengthLoadingSeconds 叫 AI 前顯示「輸入中」的秒數（best-effort）.
	strengthLoadingSeconds = 10
)

// WithStrength [F1203-10] 啟用重訓 AI 解析；p 為 nil（AI 停用）時重訓句照規則與依組數數的退路處理.
func (h *WebhookHandler) WithStrength(p *fitness.StrengthParser) *WebhookHandler {
	h.strength = p
	return h
}

// strengthRoutable [F1203-13] 規則抓得到時間的組數句也要交給 stepWorkout 的 AI 路徑：含組數句型且含重訓動作詞或活動為重訓/划船.
// 條件與 stepWorkout 的前置（非問句、不含意圖提示字）及 strengthStep 的計畫判斷刻意同值：
// 交棒了卻被同一條件拒收，這句就沒有人記.
func strengthRoutable(text string) bool {
	return !nutrition.LooksLikeQuestion(text) && !intent.PassesGate(text) && !nutrition.LooksLikePlan(text) && fitness.NeedsStrengthAI(text)
}

// ruleRecordable [F1203-13] 規則（fitness.Parse）本來就記得起來：有活動且有明寫的時間、距離或熱量.
func ruleRecordable(p *fitness.Parsed) bool {
	return p.Activity != nil && p.HasAmount()
}

// activityIsStrength 文字對到的活動是重訓或划船.
func activityIsStrength(text string) bool {
	a := fitness.FindActivity(text)
	return a != nil && (a.Name == "重訓" || a.Name == "划船")
}

// fallbackOK [F1203-06] 依組數數的退路只在句子有重訓訊號時啟用：只有句型的「我買了兩組沙發」不記成重訓.
func fallbackOK(text string) bool {
	return fitness.HasStrengthLexicon(text) || activityIsStrength(text)
}

// strengthEntry 一筆要寫入的重訓紀錄的材料.
type strengthEntry struct {
	details     []workout.Exercise
	durationMin float64
	estimate    *fitness.StrengthEstimate // nil = 使用者寫了總時間，不印「依組數估算」
	comment     string
	source      string
	fallback    bool
}

// strengthStep [F1203-06] stepWorkout 通過既有前置後的重訓流程：回傳 true 表示已處理.
// 順序：重訓訊號 → 計畫句 → AI（額度 → 每日計數 → 解析）→ 規則結果 → 非運動 → 依組數數的退路.
func (h *WebhookHandler) strengthStep(ctx context.Context, m *textMessage) bool {
	strong := fitness.LooksLikeStrength(m.text)
	sport := fitness.LooksLikeWorkout(m.text)
	if !strong {
		return h.guideOrPass(ctx, m, sport)
	}
	if nutrition.LooksLikePlan(m.text) {
		return h.guideOrPass(ctx, m, sport)
	}
	res, ok := h.parseStrength(ctx, m)
	if ok {
		if h.applyStrengthResult(ctx, m, &res) {
			return true
		}
		res.Kind = "" // 估算失敗視同 AI 失敗（不是「AI 答了非重訓」）
	}
	parsed := fitness.Parse(m.text)
	if ruleRecordable(parsed) {
		h.recordWorkout(ctx, m.userID, m.replyToken, parsed, workout.SourceText)
		return true
	}
	if res.Kind != "" {
		return h.guideOrPass(ctx, m, sport)
	}
	if fallbackOK(m.text) {
		if c, good := fitness.CountSetsRule(m.text); good {
			h.replyFallback(ctx, m, c)
			return true
		}
	}
	return h.guideOrPass(ctx, m, sport)
}

// guideOrPass sport 為真回固定教學句；否則回 false 讓訊息往下走意圖/問答.
func (h *WebhookHandler) guideOrPass(ctx context.Context, m *textMessage, sport bool) bool {
	if !sport {
		return false
	}
	_ = h.line.ReplyText(ctx, m.replyToken, workoutGuideMessage, activityQuickReplies()...)
	return true
}

// parseStrength [F1203-06] 叫 AI 一次；任一前置不過（parser 為 nil、這則訊息的額度用完、每日 20 次用完）都視為失敗（Kind 為空）.
// 順序固定：額度 → 每日計數 → 輸入中 → 解析；額度用完不白扣每日計數.
func (h *WebhookHandler) parseStrength(ctx context.Context, m *textMessage) (fitness.StrengthResult, bool) {
	if h.strength == nil || !ai.CanSpend(ctx, false) || !h.withinDailyLimit(ctx, "strength:count", m.userID, strengthDailyLimit) {
		return fitness.StrengthResult{}, false
	}
	if err := h.line.StartLoading(ctx, m.userID, strengthLoadingSeconds); err != nil {
		slog.Debug("start loading animation", "error", err)
	}
	res, parsed := h.strength.Parse(ctx, m.text)
	// log 只記類別、動作數與供應商，不記原文、動作名、評價或 userID.
	slog.Info("strength parsed", "kind", res.Kind, "exercises", len(res.Exercises), "provider", res.Provider)
	return res, parsed
}

// applyStrengthResult [F1203-06] AI 回了重訓明細：使用者寫了總時間照寫的記，否則依組數估算；回傳 false = 估算不成立（視同 AI 失敗）.
func (h *WebhookHandler) applyStrengthResult(ctx context.Context, m *textMessage, res *fitness.StrengthResult) bool {
	var est *fitness.StrengthEstimate
	duration := 0.0
	if res.TotalMinutes > 0 {
		duration = math.Round(res.TotalMinutes*10) / 10
	} else {
		e, good := fitness.EstimateFromExercises(res.Exercises)
		if !good {
			return false
		}
		duration, est = e.DurationMin, &e
	}
	h.recordStrength(ctx, m.userID, m.replyToken, res, duration, est)
	return true
}

// replyFallback [F1203-06] AI 不可用時依組數數：超出範圍回數字不合理句、不記.
func (h *WebhookHandler) replyFallback(ctx context.Context, m *textMessage, c fitness.SetCount) {
	est, good := fitness.EstimateFromCount(c)
	if !good {
		_ = h.line.ReplyText(ctx, m.replyToken, implausibleWorkoutMessage, activityQuickReplies()...)
		return
	}
	h.recordSetsFallback(ctx, m.userID, m.replyToken, &est)
}

// recordStrength [F1203-06] AI 解析成功的重訓紀錄：Source=ai、附動作明細與評價.
func (h *WebhookHandler) recordStrength(
	ctx context.Context, userID, replyToken string, res *fitness.StrengthResult, durationMin float64, est *fitness.StrengthEstimate,
) {
	h.writeStrength(ctx, userID, replyToken, &strengthEntry{
		details: res.Exercises, durationMin: durationMin, estimate: est, comment: res.Comment, source: workout.SourceAI,
	})
}

// recordSetsFallback [F1203-06] 依組數數的退路：Source=text、沒有明細與評價.
func (h *WebhookHandler) recordSetsFallback(ctx context.Context, userID, replyToken string, est *fitness.StrengthEstimate) {
	h.writeStrength(ctx, userID, replyToken, &strengthEntry{
		durationMin: est.DurationMin, estimate: est, source: workout.SourceText, fallback: true,
	})
}

// writeStrength [F1203-06] 兩條重訓寫入路徑共用的寫入段，順序與 recordWorkout 相同：
// 數值檢查 → blockedByErasure → Insert → guardAfterWrite（只補刪這次寫的那筆）→ 失敗回覆 → 今日合計 → 快速回覆.
func (h *WebhookHandler) writeStrength(ctx context.Context, userID, replyToken string, e *strengthEntry) {
	weight := h.weightOf(ctx, userID)
	calories := fitness.StrengthCalories(e.durationMin, weight)
	if !fitness.Plausible(e.durationMin, 0, calories) {
		_ = h.line.ReplyText(ctx, replyToken, implausibleWorkoutMessage, activityQuickReplies()...)
		return
	}
	now := time.Now()
	w := &workout.Workout{
		UserID: userID, Activity: "重訓", DurationMin: e.durationMin, Calories: calories,
		Source: e.source, Details: e.details, DoneAt: now, CreateTime: now,
	}
	if h.blockedByErasure(ctx, userID, replyToken) {
		return
	}
	err := h.workoutRepo.Insert(ctx, w)
	if h.guardAfterWrite(ctx, userID, replyToken, func(cctx context.Context) error {
		_, delErr := h.workoutRepo.DeleteByID(cctx, userID, w.ID)
		return delErr
	}) {
		return
	}
	if err != nil {
		slog.Error("save strength workout", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, replyToken, "記錄失敗，請稍後再試")
		return
	}
	todayBurned := calories
	if workouts, listErr := h.todayWorkouts(ctx, userID); listErr == nil {
		todayBurned = 0
		for i := range workouts {
			todayBurned += workouts[i].Calories
		}
	}
	items := append([]models.QuickReplyItem{}, statsQuickReplies()[:2]...)
	items = append(items, models.MessageItem("刪除這筆", keywordDeleteWorkout))
	items = append(items, h.fixThisButtons()...)
	reply := fitness.FormatStrengthReply(fitness.StrengthReply{
		Workout: w, WeightKG: weight, TodayBurned: todayBurned, Estimate: e.estimate, Fallback: e.fallback, Comment: e.comment,
	})
	_ = h.line.ReplyText(ctx, replyToken, reply, items...)
}
