package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 問答、閒聊、修改紀錄類意圖的 route（T3e 擁有）[F1204-03]：目前都是 stub，一律 routeDeclined，不寫入、不回覆.

func (h *WebhookHandler) routeAskQuestion(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeChitchat(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeNone(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeEditRecord(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}
