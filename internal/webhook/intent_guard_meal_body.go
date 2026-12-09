package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"context"
	"log/slog"
)

// forceMealWithBody [F1209-20] 帶身體資料關鍵字、沒有運動的記餐句（「我體重50公斤 午餐吃了牛肉麵」）由程式保證記餐並附提醒（定案 463a596b 第 1 點），
// 不論模型給的信心與 alt：低信心會出「記成一餐 / 記成運動」卡、判 log_workout 不記餐、判 update_profile 會把體重寫成 50.
// 條件全成立才改寫：意圖在 writeVetoScope、mealRoutable（述詞 NEVER 用 HasBodyData，會中食物重量）、沒有運動、不是計畫句.
// 只改 Decision 的 intent / confidence / alt / args（AlsoAsk、Provider、Model 保留）；log 不帶原文.
func (h *WebhookHandler) forceMealWithBody(ctx context.Context, text string, d *intent.Decision) bool {
	if !writeVetoScope[d.Intent] || !h.mealRoutable(text) {
		return false
	}
	if fitness.LooksLikeWorkout(text) || fitness.LooksLikeStrength(text) || nutrition.LooksLikePlan(text) {
		return false
	}
	slog.InfoContext(ctx, "intent guard: meal with body data forced to log_meal", "intent", d.Intent, "confidence", d.Confidence)
	d.Intent = intent.LogMeal
	d.Confidence = intent.ConfidenceHigh
	d.Alt = ""
	d.Args = map[string]string{}
	return true
}
