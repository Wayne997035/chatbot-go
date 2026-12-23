package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/quakereport"
	"context"
)

// WithQuakeReports [F1223-20] 注入地震與海嘯報告的唯讀來源；不呼叫（或傳 nil）時地震問句照舊走問答.
func (h *WebhookHandler) WithQuakeReports(r quakereport.Reader) *WebhookHandler {
	h.quakes = r
	return h
}

// QuakeReports 目前接上的報告來源（給接線測試看）.
func (h *WebhookHandler) QuakeReports() quakereport.Reader { return h.quakes }

// routeQuakeQuery [F1223-20] 地震查詢：讀存好的報告回覆；非 high 或沒有資料來源時交給問答.
func (h *WebhookHandler) routeQuakeQuery(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if d.Confidence != intent.ConfidenceHigh || !h.replyQuakeIfWired(ctx, m, d.Args) {
		return routeDeclined
	}
	return routeHandled
}

// replyQuakeIfWired [F1223-20][F1223-21] 有資料來源就回地震資料並回 true；沒有則什麼都不做.
func (h *WebhookHandler) replyQuakeIfWired(ctx context.Context, m *textMessage, args map[string]string) bool {
	if h.quakes == nil {
		return false
	}
	h.replyQuake(ctx, m, args)
	return true
}
