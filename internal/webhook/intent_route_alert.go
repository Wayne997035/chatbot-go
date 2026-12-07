package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/alertsub"
	"context"
)

// 天氣與訂閱類意圖的 route（T3d 擁有）[F1204-16][F1204-17]：高信心才處理；前置不成立一律 routeDeclined（交問答，絕不回 legacy）.
// 所有動作只用 m.userID；除了 weather_query 的 place，AI 輸出的任何字串都不進回覆、userID 或地區.

// alertRouteConfident 分派前閘門之外的防呆：只有 high 的決策才處理；回之前不碰任何 handler 欄位.
func alertRouteConfident(d *intent.Decision) bool {
	return d.Confidence == intent.ConfidenceHigh
}

// alertRouteOutcome handler 的 bool（true = 已回覆）對映成分派結果；false 交給問答.
func alertRouteOutcome(handled bool) routeOutcome {
	if handled {
		return routeHandled
	}
	return routeDeclined
}

// routeWeatherQuery [F1204-16] 地名服務只收 d.Args["place"]（intentWeatherQuery 再驗原文子字串與 2~50 字）；絕不把 m.text 當地名.
func (h *WebhookHandler) routeWeatherQuery(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	return alertRouteOutcome(h.intentWeatherQuery(ctx, m, d.Args["place"]))
}

// routeListSubscriptions [F1204-17] 列表只讀；讀取失敗回 false → 問答，不回「未開啟」.
func (h *WebhookHandler) routeListSubscriptions(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	return alertRouteOutcome(h.intentList(ctx, m))
}

// routeWeatherWarningOn [F1204-17] 走既有訂閱流程（出縣市卡、進選地區狀態）.
func (h *WebhookHandler) routeWeatherWarningOn(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	h.handleWeatherWarningSubscribe(ctx, m.userID, m.replyToken)
	return routeHandled
}

// routeWeatherWarningOff [F1204-17] 只出確認卡，不直接寫.
func (h *WebhookHandler) routeWeatherWarningOff(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	return alertRouteOutcome(h.intentConfirmClose(ctx, m, alertsub.TypeWeatherWarning))
}

// routeQuakeOn [F1204-17] 走既有地震海嘯訂閱流程，只對傳訊者.
func (h *WebhookHandler) routeQuakeOn(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	h.handleEarthquakeTsunamiSubscribe(ctx, m.userID, m.replyToken)
	return routeHandled
}

// routeQuakeOff [F1204-17] 只出確認卡，不直接寫.
func (h *WebhookHandler) routeQuakeOff(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	return alertRouteOutcome(h.intentConfirmClose(ctx, m, alertsub.TypeEarthquakeTsunami))
}
