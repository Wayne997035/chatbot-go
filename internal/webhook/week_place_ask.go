package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database/alertsub"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
)

// 有日期範圍的天氣問題沒講地名時：先反問想看哪裡，選了地點再回答原本的問題.
const (
	// weekPlacePrompt [F1232-01] 反問句；不帶任何實際地名（不猜使用者要哪裡）.
	weekPlacePrompt = "想看哪裡的天氣？點下面的選項，或直接打地名（鄉鎮區或縣市）、傳送位置都可以。"
	// weekPlaceQuoteRunes [F1232-01] 狀態存不了時，提示句引用原句的字數上限.
	weekPlaceQuoteRunes = 40
	// weekPlaceMaxSubscribed [F1232-02] 選項裡訂閱縣市最多幾個.
	weekPlaceMaxSubscribed = 3
	// weekPlaceLocationLabel [F1232-02] 傳送位置按鈕的字.
	weekPlaceLocationLabel = "傳送位置"
)

// askWeekPlace [F1232-01] 存下原句與日期範圍、反問地點；狀態存不了時請使用者連地名一起傳. 原句 NEVER 進 log.
func (h *WebhookHandler) askWeekPlace(ctx context.Context, m *textMessage, from, to string) {
	if h.blockedByErasure(ctx, m.userID, m.replyToken) {
		return
	}
	noState := "想看哪裡的天氣？請連地名一起傳，例如「板橋區 " + truncateRunes(m.text, weekPlaceQuoteRunes) + "」。"
	if !h.convManager.Available() {
		_ = h.line.ReplyText(ctx, m.replyToken, noState)
		return
	}
	options := h.weekPlaceOptions(ctx, m.userID)
	pending := &conversation.PendingWeatherPlace{Text: m.text, From: from, To: to}
	err := h.convManager.Set(ctx, m.userID, &conversation.State{Type: conversation.TypeWeatherPlace, WeatherPlace: pending})
	// 寫入之後才發現使用者已刪除資料：整份對話狀態清掉（寫入回錯也複查，可能已落地）.
	if h.guardAfterWrite(ctx, m.userID, m.replyToken, h.undoState(m.userID)) {
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "set weather place state", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, m.replyToken, noState)
		return
	}
	slog.InfoContext(ctx, "week place ask", "options", len(options))
	_ = h.line.ReplyText(ctx, m.replyToken, weekPlacePrompt, options...)
}

// weekPlaceOptions [F1232-02] 反問的按鈕：上次問過的地方、已訂閱天氣特報的地區、傳送位置、取消.
// 上次地點只當選項，不直接拿來回答.
func (h *WebhookHandler) weekPlaceOptions(ctx context.Context, userID string) []models.QuickReplyItem {
	var places []string
	if city, district, ok := h.locations.LastPlace(ctx, userID); ok {
		places = append(places, optionPlace(weather.PlaceLabel(weatherstore.DistrictEntry{City: city, District: district})))
	}
	subscribed := 0
	for _, region := range h.subscribedWeatherRegions(ctx, userID) {
		p := optionPlace(region)
		if subscribed == weekPlaceMaxSubscribed || slices.Contains(places, p) {
			continue
		}
		places = append(places, p)
		subscribed++
	}
	items := make([]models.QuickReplyItem, 0, len(places)+2)
	for _, p := range places {
		items = append(items, models.MessageItem(truncateLabel(p, maxQuickReplyLabelLen), p))
	}
	return append(items, models.LocationItem(weekPlaceLocationLabel), models.MessageItem(keywordCancel, keywordCancel))
}

// weekPlaceNotFound [F1232-03] 回答的地點查無預報；不再反問、不交問答.
func weekPlaceNotFound(place string) string {
	return "找不到「" + truncateRunes(place, weekPlaceQuoteRunes) + "」的天氣資料，請改打所在鄉鎮區（如：大安區）或直接傳送位置"
}

// weekPlaceTailRe [F1232-03] 回答地名時順口帶的字（「內湖天氣」「內湖天氣如何呢？」）；沒講「天氣」的只去標點，「那內湖呢」由 placesFollowUp 認.
var weekPlaceTailRe = regexp.MustCompile(`(?:天氣(?:預報)?(?:如何|怎麼樣|怎樣|好嗎|嗎|呢|啊|呀|吧|喔|咧)*)?[？?！!。~～\s]*$`)

// answerWeekPlace [F1232-03][F1232-04] 對話狀態為 TypeWeatherPlace 時的回覆；回 false = 這則訊息當新訊息往下處理（狀態已清）.
// 順序：清狀態 → 取消 → 整句只有官方地名（含「那內湖呢」「內湖天氣」）才算回答.
func (h *WebhookHandler) answerWeekPlace(ctx context.Context, m *textMessage) bool {
	h.clearState(ctx, m.userID)
	if m.state == nil || m.state.WeatherPlace == nil {
		return false
	}
	if cancelWords[m.text] {
		_ = h.line.ReplyText(ctx, m.replyToken, clarifyCancelled)
		return true
	}
	place := strings.TrimSuffix(weekPlaceTailRe.ReplaceAllString(m.text, ""), "的")
	if len(h.placeTokens(ctx, place, placesOnlyMessage)) == 0 && len(h.placeTokens(ctx, place, placesFollowUp)) == 0 {
		slog.InfoContext(ctx, "week place reply", "outcome", "not a place")
		return false
	}
	h.replyWeekForPlace(ctx, m, m.state.WeatherPlace, place)
	return true
}

// answerWeekPlaceLocation [F1232-03] 正在問地點時收到位置訊息：用該地點回答；沒在問回 false.
func (h *WebhookHandler) answerWeekPlaceLocation(ctx context.Context, userID, place, replyToken string) bool {
	state, err := h.convManager.Get(ctx, userID)
	if err != nil {
		slog.ErrorContext(ctx, "get conversation state (week place location)", "error", redact.Error(err))
		return false
	}
	if state == nil || state.Type != conversation.TypeWeatherPlace || state.WeatherPlace == nil {
		return false
	}
	h.clearState(ctx, userID)
	m := &textMessage{userID: userID, replyToken: replyToken}
	h.replyWeekForPlace(ctx, m, state.WeatherPlace, place)
	return true
}

// replyWeekForPlace [F1232-03] 原本的問題與日期範圍 + 使用者這次給的地點 → 一週分析.
func (h *WebhookHandler) replyWeekForPlace(ctx context.Context, m *textMessage, p *conversation.PendingWeatherPlace, place string) {
	slog.InfoContext(ctx, "week place reply", "outcome", "answer")
	if !h.intentWeekQuery(ctx, m.withText(p.Text), map[string]string{"place": place}, p.From, p.To) {
		_ = h.line.ReplyText(ctx, m.replyToken, weekPlaceNotFound(place))
	}
}

// optionPlace 臺→台（同打字訊息的整理方式），去重才比得到.
func optionPlace(s string) string { return strings.ReplaceAll(s, "臺", "台") }

// subscribedWeatherRegions [F1232-02] 已開啟的天氣特報地區；讀不到只記 log，反問照樣出其他選項.
func (h *WebhookHandler) subscribedWeatherRegions(ctx context.Context, userID string) []string {
	item, on, err := h.subscriptionItem(ctx, userID, alertsub.TypeWeatherWarning)
	if err != nil {
		slog.WarnContext(ctx, "list subscriptions for week place options", "error", redact.Error(err))
		return nil
	}
	if !on {
		return nil
	}
	return item.Regions
}
