package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// routeQuakeQuery 地震查詢；還沒接上資料前交給問答.
func (h *WebhookHandler) routeQuakeQuery(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeDeclined
}
