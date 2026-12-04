package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 天氣與訂閱類意圖的 route（T3d 擁有）[F1204-03]：目前都是 stub，一律 routeDeclined，不寫入、不回覆.

func (h *WebhookHandler) routeWeatherQuery(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeListSubscriptions(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeWeatherWarningOn(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeWeatherWarningOff(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeQuakeOn(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (h *WebhookHandler) routeQuakeOff(_ context.Context, _ *textMessage, _ *intent.Decision) routeOutcome {
	return routeNotMigrated
}
