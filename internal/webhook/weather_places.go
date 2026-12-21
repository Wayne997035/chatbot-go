package webhook

import (
	"chatbot-go/internal/weather"
	"context"
	"log/slog"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// maxPlaceForecasts [F1215-61] 一則訊息最多回幾個地點的天氣（多個地名，或同名鄉鎮在不同縣市）.
const maxPlaceForecasts = 5

// tooManyPlacesNote [F1215-61] 地點超過上限時附在最後一行.
const tooManyPlacesNote = "一次最多查 5 個地點，其餘請分開傳"

// placeScope 原句裡哪些官方地名算數.
type placeScope int

const (
	// placesOnlyMessage [F1215-60] 整句只有地名與分隔字（AI 判意圖之前的單打地名）.
	placesOnlyMessage placeScope = iota
	// placesInWeatherQuery [F1215-64] 整句只有地名、分隔字與查天氣用語，且有天氣字眼（AI 不可用時的退路）.
	placesInWeatherQuery
	// placesAnywhere [F1215-61] 句中任何官方地名（AI 已判成查天氣）.
	placesAnywhere
	// placesFollowUp [F1215-66] 整句只有地名、分隔字與追問字（上一輪剛回天氣時的「那士林呢」）.
	placesFollowUp
)

// replyPlacesInText [F1215-60][F1215-61] 用原句裡的官方鄉鎮名回天氣（只走本地官方清單，不送地名服務，決策 ca1567e6）；
// 哪些地名算數看 scope. 一個地名 → 照 replyWeatherQuery 的精確 → 模糊（同名多處出候選卡）；兩個以上 → 各地點的天氣合成一則
// （上限 maxPlaceForecasts）. 回傳 true 表示已回覆.
func (h *WebhookHandler) replyPlacesInText(ctx context.Context, userID, text, replyToken string, scope placeScope) bool {
	tokens := h.placeTokens(ctx, text, scope)
	if len(tokens) == 0 {
		return false
	}
	if len(tokens) == 1 {
		return h.replyWeatherQuery(ctx, userID, tokens[0].Name, replyToken, geocodeOff)
	}
	return h.replyManyPlaces(ctx, userID, replyToken, tokens)
}

// placeTokens 原句裡依 scope 算數的官方地名（去重）；不合 scope、官方清單讀不到或沒有天氣資料庫時回空.
func (h *WebhookHandler) placeTokens(ctx context.Context, text string, scope placeScope) []weather.PlaceMatch {
	if h.weatherRepo == nil {
		return nil
	}
	candidates, err := h.weatherRepo.FindAllDistricts(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "find all districts", "error", err)
		return nil
	}
	switch scope {
	case placesInWeatherQuery:
		return weather.WeatherQueryPlaces(text, candidates)
	case placesFollowUp:
		return weather.FollowUpPlaces(text, candidates)
	}
	tokens, only := weather.FindPlaces(text, candidates)
	if scope == placesOnlyMessage && !only {
		return nil
	}
	return tokens
}

// replyManyPlaces [F1215-61] 兩個以上地名：依出現順序查每個鄉鎮的天氣，合成一則回覆；只查到一筆回那裡的天氣卡.
func (h *WebhookHandler) replyManyPlaces(ctx context.Context, userID, replyToken string, tokens []weather.PlaceMatch) bool {
	return h.replyManyPlacesWith(ctx, userID, replyToken, tokens, h.replyForecast)
}

// replyManyPlacesWith [F1215-61][F1215-77] 同 replyManyPlaces，只查到一筆時改用 replyOne 回（換地點問明天傳 replyTomorrowCard，
// 同名多處只剩一筆有預報也回明天卡，NEVER 退回今天卡）. 兩筆以上照舊合成一則今天 + 明天、不附建議.
func (h *WebhookHandler) replyManyPlacesWith(
	ctx context.Context, userID, replyToken string, tokens []weather.PlaceMatch,
	replyOne func(ctx context.Context, userID, replyToken string, f *weatherstore.WeatherForecast),
) bool {
	var forecasts []weatherstore.WeatherForecast
	seen := make(map[string]bool)
	truncated := false
	for _, t := range weather.NarrowToCommonCity(tokens) {
		for _, e := range t.Entries {
			key := e.City + "\x00" + e.District
			if seen[key] {
				continue
			}
			seen[key] = true
			if len(forecasts) == maxPlaceForecasts {
				truncated = true
				break
			}
			f, err := h.weatherLookup.ByCityAndDistrict(ctx, e.City, e.District)
			if err != nil {
				slog.ErrorContext(ctx, "weather lookup by city and district (places)", "error", err)
				_ = h.line.ReplyText(ctx, replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
				return true
			}
			if f != nil {
				forecasts = append(forecasts, *f)
			}
		}
	}
	switch len(forecasts) {
	case 0:
		return false
	case 1:
		replyOne(ctx, userID, replyToken, &forecasts[0])
		return true
	}
	reply := weather.FormatForecasts(forecasts)
	if truncated {
		reply += "\n" + tooManyPlacesNote
	}
	if err := h.markManyPlacesTurn(ctx, userID); err != nil { // [F1215-66][F1215-74]
		reply += "\n" + eraseFailedMessage
	}
	_ = h.line.ReplyText(ctx, replyToken, reply, weatherQuickReplies()...)
	return true
}

// tomorrowPendingNote [F1215-75] 問明天、但這個地點還沒有明天的預報（部署後第一次同步前、或資料沒有明天的時段）時附的一行.
const tomorrowPendingNote = "明天的預報還在更新，晚點再問我一次"

// replyLastPlace [F1215-75] 上一輪剛回天氣、這一句只換時間（「那明天呢」，呼叫端已用 weather.TomorrowFollowUp 判過）→
// 回上次查詢地點明天的天氣卡（只有明天那段，建議也依明天算；決策 fa58663a）. 沒有地點記憶、查不到預報回 false
// （交給後面的步驟）；這筆還沒有明天的時段 → 回今天的天氣卡並附 tomorrowPendingNote，不假裝那是明天.
func (h *WebhookHandler) replyLastPlace(ctx context.Context, m *textMessage) bool {
	city, district, ok := h.locations.LastPlace(ctx, m.userID)
	if !ok || h.weatherLookup == nil {
		return false
	}
	f, err := h.weatherLookup.ByCityAndDistrict(ctx, city, district)
	if err != nil {
		slog.ErrorContext(ctx, "weather lookup by city and district (last place)", "error", err)
		return false
	}
	if f == nil {
		return false
	}
	h.replyTomorrowCard(ctx, m.userID, m.replyToken, f)
	return true
}

// replyTomorrowCard [F1215-75][F1215-77] 問明天的天氣卡：只有明天那段，建議也依明天算（決策 fa58663a）；
// 這筆還沒有明天的時段 → 回今天的天氣卡並附 tomorrowPendingNote，不假裝那是明天.
// 「那明天呢」（上次查詢的地點）與「那內湖明天呢」（換地點問明天）共用 —— 同一個問題 NEVER 因問法不同拿到相反的建議.
func (h *WebhookHandler) replyTomorrowCard(ctx context.Context, userID, replyToken string, f *weatherstore.WeatherForecast) {
	card := forecastCard{body: weather.FormatTodayForecast(f), tipFrom: f, note: tomorrowPendingNote}
	if tomorrow := weather.TomorrowForecast(f); tomorrow != nil {
		card = forecastCard{body: weather.FormatTomorrowForecast(tomorrow), tipFrom: tomorrow}
	}
	h.replyForecastCard(ctx, userID, replyToken, f, card)
}

// replyPlacesFollowUp [F1215-66][F1215-77] 上一輪剛回天氣、整句只有地名與追問字（呼叫端已確認 afterWeather）：
// 沒提明天 → 換個地點再查（「那士林呢」）；明天類字恰好一次（「那內湖明天呢」）→ 那個地點明天的天氣卡（replyTomorrowCard，
// 經 replyForecastCard 記住地點、寫後再查刪除標記）. 明天類字兩次以上不是單純問明天，交給後面的步驟（[F1215-78]）.
// 好幾個地點（同名多處、多地名）合成一則今天 + 明天、不附建議；只查到一筆照樣回明天卡（replyManyPlacesWith）.
func (h *WebhookHandler) replyPlacesFollowUp(ctx context.Context, m *textMessage) bool {
	n := weather.TomorrowMentions(m.text)
	if n == 0 {
		return h.replyPlacesInText(ctx, m.userID, m.text, m.replyToken, placesFollowUp)
	}
	if n > 1 {
		return false
	}
	tokens := h.placeTokens(ctx, m.text, placesFollowUp)
	if len(tokens) == 0 {
		return false
	}
	return h.replyManyPlacesWith(ctx, m.userID, m.replyToken, tokens, h.replyTomorrowCard)
}

// scanPlaces 測試用：同 weather.FindPlaces.
func scanPlaces(text string, candidates []weather.DistrictEntry) ([]weather.PlaceMatch, bool) {
	return weather.FindPlaces(text, candidates)
}
