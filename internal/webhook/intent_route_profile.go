package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 身體資料、報表、說明類意圖的 route（T3c 擁有）[F1204-03]：目前都是 stub，一律 routeDeclined，不寫入、不回覆.

func (*WebhookHandler) routeUpdateProfile(context.Context, *textMessage, *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (*WebhookHandler) routeShowReport(context.Context, *textMessage, *intent.Decision) routeOutcome {
	return routeNotMigrated
}

// routeShowHelp 與 routeShowReport 同為讀類意圖，stub 階段共用同一個結果；T3c 各自實作.
func (h *WebhookHandler) routeShowHelp(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	return h.routeShowReport(ctx, m, d)
}
