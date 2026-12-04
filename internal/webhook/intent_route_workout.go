package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 運動類意圖的 route（T3b 擁有）[F1204-03]：目前是 stub，一律 routeDeclined，不寫入、不回覆.

func (h *WebhookHandler) routeLogWorkout(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}
