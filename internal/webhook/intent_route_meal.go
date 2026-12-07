package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 餐點類意圖的 route（T3a 擁有）：log_meal [F1204-10]、add_to_meal / adjust_portion [F1204-11].
// 只回 routeHandled / routeDeclined；前置不成立 → routeDeclined（交給問答），絕不回 legacy.
// 寫入一律走 meal_text_handler.go 既有函式（願望句、重送、估算額度、刪除資料守門都在裡面）.
// 本檔不判寬問句（nutrition.LooksLikeQuestion 等）：窄字集否決在分派前的單一閘門，窄集以外的問法信 AI.

// mealRoutePrecheck 三條路由共用的前置：①非 high → 不往下（防呆；必須排在②之前，空的 handler 也不能被碰）
// ②mealRepo 為 nil（記餐未啟用）→ 不往下 ③標記 AI 階段（估算時限只套 AI 呼叫的子 ctx，回覆與寫入走原 ctx）.
func (h *WebhookHandler) mealRoutePrecheck(ctx context.Context, d *intent.Decision) (context.Context, bool) {
	if d.Confidence != intent.ConfidenceHigh {
		return ctx, false
	}
	if h.mealRepo == nil {
		return ctx, false
	}
	ctx = withAIStage(ctx)
	return ctx, true
}

// recordMeal 既有記餐（explicit=true：AI 已判定這是記錄）；回傳值 = 這則訊息是否已處理.
func (h *WebhookHandler) recordMeal(ctx context.Context, m *textMessage) bool {
	handled := h.handleTextMeal(ctx, m.userID, m.text, m.replyToken, true)
	return handled
}

// routeLogMeal [F1204-10] log_meal（high）→ 既有記餐；also_ask → 先記再答（合併回覆在 composeAlsoAsk）.
func (h *WebhookHandler) routeLogMeal(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	ctx, ok := h.mealRoutePrecheck(ctx, d)
	if !ok {
		return routeDeclined
	}
	if !d.AlsoAsk {
		if !h.recordMeal(ctx, m) {
			return routeDeclined
		}
		return routeHandled
	}
	return h.composeAlsoAsk(ctx, m, func(rctx context.Context) bool { return h.recordMeal(rctx, m) })
}

// routeAddToMeal [F1204-11] add_to_meal（high）：food 參數交給既有加點；缺 food（反問卡確認後的空 Args）→ routeDeclined.
func (h *WebhookHandler) routeAddToMeal(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	ctx, ok := h.mealRoutePrecheck(ctx, d)
	if !ok {
		return routeDeclined
	}
	food := d.Args["food"]
	if food == "" {
		return routeDeclined
	}
	h.addToRecentMeal(ctx, m.userID, food, m.replyToken)
	return routeHandled
}

// aiPortionScale [F1204-11] portion 封閉四值 → portionScales 的倍數；其餘（含缺鍵、空字串）回 false.
func aiPortionScale(portion string) (float64, bool) {
	switch portion {
	case "half":
		return portionScales[keywordHalf], true
	case "large":
		return portionScales[keywordLarge], true
	case "double":
		return portionScales[keywordDouble], true
	case "original":
		return portionScales[keywordOriginal], true
	}
	return 0, false
}

// routeAdjustPortion [F1204-11] adjust_portion（high）：portion 映射倍數後交給既有改份量；不在四值 → routeDeclined.
func (h *WebhookHandler) routeAdjustPortion(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	ctx, ok := h.mealRoutePrecheck(ctx, d)
	if !ok {
		return routeDeclined
	}
	scale, ok := aiPortionScale(d.Args["portion"])
	if !ok {
		return routeDeclined
	}
	h.adjustPortion(ctx, m.userID, m.replyToken, scale)
	return routeHandled
}
