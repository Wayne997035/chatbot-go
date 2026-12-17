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

// replyPlacesInText [F1215-60][F1215-61] 用原句裡的官方鄉鎮名回天氣（只走本地官方清單，不送地名服務，決策 ca1567e6）.
// onlyPlaces：句子必須只有地名（AI 判意圖之前的單打地名）；否則句中任何官方地名都算（AI 已判成查天氣）.
// 一個地名 → 照 replyWeatherQuery 的精確 → 模糊（同名多處出候選卡）；兩個以上 → 各地點的天氣合成一則（上限 maxPlaceForecasts）.
// 回傳 true 表示已回覆.
func (h *WebhookHandler) replyPlacesInText(ctx context.Context, userID, text, replyToken string, onlyPlaces bool) bool {
	tokens, only := h.placeTokens(ctx, text)
	if len(tokens) == 0 || onlyPlaces && !only {
		return false
	}
	if len(tokens) == 1 {
		return h.replyWeatherQuery(ctx, userID, tokens[0].Name, replyToken, geocodeOff)
	}
	return h.replyManyPlaces(ctx, userID, replyToken, tokens)
}

// placeTokens 原句裡的官方地名（去重）；官方清單讀不到或沒有天氣資料庫時回空.
func (h *WebhookHandler) placeTokens(ctx context.Context, text string) ([]weather.PlaceMatch, bool) {
	if h.weatherRepo == nil {
		return nil, false
	}
	candidates, err := h.weatherRepo.FindAllDistricts(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "find all districts", "error", err)
		return nil, false
	}
	return weather.FindPlaces(text, candidates)
}

// replyManyPlaces [F1215-61] 兩個以上地名：依出現順序查每個鄉鎮的天氣，合成一則回覆.
func (h *WebhookHandler) replyManyPlaces(ctx context.Context, userID, replyToken string, tokens []weather.PlaceMatch) bool {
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
		h.replyForecast(ctx, userID, replyToken, &forecasts[0])
		return true
	}
	reply := weather.FormatForecasts(forecasts)
	if truncated {
		reply += "\n" + tooManyPlacesNote
	}
	_ = h.line.ReplyText(ctx, replyToken, reply, weatherQuickReplies()...)
	return true
}

// scanPlaces 測試用：同 weather.FindPlaces.
func scanPlaces(text string, candidates []weather.DistrictEntry) ([]weather.PlaceMatch, bool) {
	return weather.FindPlaces(text, candidates)
}
