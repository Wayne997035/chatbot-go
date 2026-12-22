package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database/alertsub"
	"chatbot-go/internal/subscription"
	"chatbot-go/internal/weather"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"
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
	// [F1221-06] 帶日期範圍 → 一週分析；沒帶照舊走天氣卡.
	if from, to, ok := weekDateRange(d.Args); ok {
		return alertRouteOutcome(h.intentWeekQuery(ctx, m, d.Args, from, to))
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
	return alertRouteSubscribe(ctx, m, d, h.handleWeatherWarningSubscribe)
}

// alertRouteSubscribe 兩個「開啟」路由共用：信心不足 Declined；否則呼叫傳入的既有訂閱流程並回 Handled.
func alertRouteSubscribe(
	ctx context.Context, m *textMessage, d *intent.Decision,
	subscribe func(ctx context.Context, userID, replyToken string),
) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	subscribe(ctx, m.userID, m.replyToken)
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
	return alertRouteSubscribe(ctx, m, d, h.handleEarthquakeTsunamiSubscribe)
}

// routeQuakeOff [F1204-17] 只出確認卡，不直接寫.
func (h *WebhookHandler) routeQuakeOff(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !alertRouteConfident(d) {
		return routeDeclined
	}
	return alertRouteOutcome(h.intentConfirmClose(ctx, m, alertsub.TypeEarthquakeTsunami))
}

// [F1204-30] 列表（intentList）與關閉確認卡（intentConfirmClose）用的兩個常數.
const (
	// maxListedRegions 「我開了什麼」最多列出幾個地區，其餘寫「等 N 個地區」.
	maxListedRegions = 10
	// intentCloseLabel 關閉確認卡唯一的按鈕.
	intentCloseLabel = "確認關閉"
)

// subscriptionItem 傳訊者的某一種訂閱；沒有這筆或 Enabled=false 都算沒開. 讀取失敗回 err（呼叫端不得當成沒開）.
func (h *WebhookHandler) subscriptionItem(ctx context.Context, userID, alertType string) (item subscription.Item, on bool, err error) {
	items, err := h.subscriptions().List(ctx, userID)
	if err != nil {
		return subscription.Item{}, false, err
	}
	for _, it := range items {
		if it.AlertType == alertType {
			return it, it.Enabled, nil
		}
	}
	return subscription.Item{}, false, nil
}

// intentList [F30-62] 「我現在開了什麼通知」：固定樣板列出傳訊者的訂閱，只讀不寫.
func (h *WebhookHandler) intentList(ctx context.Context, m *textMessage) bool {
	items, err := h.subscriptions().List(ctx, m.userID)
	if err != nil {
		// 讀不到不能回「未開啟」，交給後面的問答.
		slog.Error("intent list subscriptions", "error", redact.Error(err))
		return false
	}
	weatherOn, quakeOn := false, false
	var regions []string
	for _, it := range items {
		switch {
		case it.AlertType == alertsub.TypeWeatherWarning && it.Enabled:
			weatherOn, regions = true, it.Regions
		case it.AlertType == alertsub.TypeEarthquakeTsunami && it.Enabled:
			quakeOn = true
		}
	}
	var b strings.Builder
	b.WriteString("目前的通知設定：\n天氣特報：")
	var buttons []models.QuickReplyItem
	if weatherOn {
		b.WriteString("已開啟（地區：" + listRegions(regions) + "）")
		buttons = append(buttons, models.MessageItem(truncateLabel("關閉天氣特報", maxQuickReplyLabelLen), keywordWeatherWarningOff))
	} else {
		b.WriteString("未開啟")
		buttons = append(buttons, models.MessageItem(truncateLabel("開啟天氣特報", maxQuickReplyLabelLen), keywordWeatherWarningOn))
	}
	b.WriteString("\n地震海嘯警告：")
	if quakeOn {
		b.WriteString("已開啟")
		buttons = append(buttons, models.MessageItem(truncateLabel("關閉地震海嘯警告", maxQuickReplyLabelLen), keywordQuakeOff))
	} else {
		b.WriteString("未開啟")
		buttons = append(buttons, models.MessageItem(truncateLabel("開啟地震海嘯警告", maxQuickReplyLabelLen), keywordQuakeOn))
	}
	_ = h.line.ReplyText(ctx, m.replyToken, b.String(), buttons...)
	return true
}

// listRegions 地區清單；太多時只列前幾個.
func listRegions(regions []string) string {
	if len(regions) <= maxListedRegions {
		return strings.Join(regions, "、")
	}
	return strings.Join(regions[:maxListedRegions], "、") + fmt.Sprintf(" 等 %d 個地區", len(regions))
}

// intentConfirmClose [F30-62] 關閉類：先讀狀態；沒開就說沒開，有開就出確認卡，不寫入.
// 確認卡只有一個快速回覆，文字就是固定的關閉指令，按下去由既有的關閉指令處理（不再叫 AI）.
func (h *WebhookHandler) intentConfirmClose(ctx context.Context, m *textMessage, alertType string) bool {
	item, on, err := h.subscriptionItem(ctx, m.userID, alertType)
	if err != nil {
		slog.Error("intent read subscription", "alertType", alertType, "error", redact.Error(err))
		return false
	}
	name, command, prompt := "地震海嘯警告", keywordQuakeOff, "要關閉地震海嘯警告通知嗎？"
	if alertType == alertsub.TypeWeatherWarning {
		name, command, prompt = "天氣特報", keywordWeatherWarningOff, "要關閉天氣特報通知嗎？"
		if on {
			prompt += "目前訂閱的地區：" + listRegions(item.Regions) + "，關閉後這些地區都會取消。"
		}
	}
	if !on {
		_ = h.line.ReplyText(ctx, m.replyToken, "目前沒有開啟"+name)
		return true
	}
	_ = h.line.ReplyText(ctx, m.replyToken, prompt,
		models.MessageItem(truncateLabel(intentCloseLabel, maxQuickReplyLabelLen), command))
	return true
}

// intentWeatherQuery [F30-62] weather_query：地名必須是傳訊者原文的子字串、2~50 字；走精確 → 模糊 → 地名服務.
// 查不到回 false（交給問答），這一步不回「找不到」.
func (h *WebhookHandler) intentWeatherQuery(ctx context.Context, m *textMessage, place string) bool {
	// [F302-01] 與 router.go 對原文的轉換相同（臺→台），否則 AI 回「臺北」時比不上已轉換的 m.text.
	place = strings.ReplaceAll(strings.TrimSpace(place), "臺", "台")
	// [F1215-61] 原句有兩個以上官方地名、AI 的地名只涵蓋其中一個（「士林跟內湖的天氣」AI 只抽「士林」或抽成「士林跟內湖」）→ 每個都回.
	if tokens := h.placeTokens(ctx, m.text, placesAnywhere); len(tokens) >= 2 && placesCovered(tokens, place) <= 1 &&
		h.replyManyPlaces(ctx, m.userID, m.replyToken, tokens) {
		return true
	}
	n := utf8.RuneCountInString(place)
	if n >= minPlaceQueryRunes && n <= maxPlaceQueryRunes && strings.Contains(m.text, place) &&
		// [F1208-89] 決策 dc4326fb C：本地鄉鎮清單（三峽、五股、八里、萬華）照舊允許含數字字元的地名；外送由 replyWeatherQuery 的 geocodeExtracted 單點用 HasNumeral 把關.
		// [F30-66][F38-03] 只有 AI 抽出（且是原文子字串）的地名才送地名服務；用 geocodeExtracted（唯一且非公車站直接回天氣）；單打短句原文一律不送地名服務 [F1204-09].
		h.replyWeatherQuery(ctx, m.userID, place, m.replyToken, geocodeExtracted) {
		return true
	}
	// [F1215-61] AI 的地名查不到或不在原文 → 退回原句裡的官方地名（只走本地官方清單，不送地名服務）；都沒有才交給問答.
	return h.replyPlacesInText(ctx, m.userID, m.text, m.replyToken, placesAnywhere)
}

// placesCovered AI 抽出的地名涵蓋了幾個原句官方地名.
func placesCovered(tokens []weather.PlaceMatch, place string) int {
	p := weather.NormalizePlace(place)
	n := 0
	for _, t := range tokens {
		if strings.Contains(p, t.Name) {
			n++
		}
	}
	return n
}
