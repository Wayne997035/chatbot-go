package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/weather"
	"context"
	"log/slog"
	"strings"
	"time"
)

// 一週天氣分析路由的測試接縫（不用 init）：預設指向正式實作，測試用 t.Cleanup 還原.
var (
	// weekDateRange [F1221-06] 判斷 weather_query 的 args 有沒有日期範圍.
	weekDateRange = intent.DateRange
	// buildWeekReply [F1221-06] 組一週分析的回覆訊息.
	buildWeekReply = weather.BuildWeekReply
)

// weekAnalysisTimeout [F1221-06] 一週分析（含 AI）的總時限；與問答路徑的總時限同值（internal/assistant answerTimeout）.
// 一週路徑不經 assistant.AnswerWith，ai.Router 又沒有整體上限，所以在這裡只為 buildWeekReply 派生子 ctx.
var weekAnalysisTimeout = 40 * time.Second

// weekAIRouter [F1221-06] *ai.Router 滿足；測試換成假的.
type weekAIRouter interface {
	Complete(ctx context.Context, req *ai.Request) ai.Result
}

type routerWeekCompleter struct{ r weekAIRouter }

// NewRouterWeekCompleter [F1221-06] 把 AI 路由器接成一週分析用的 WeekCompleter（weather 套件不得 import ai，轉接器放這裡）.
func NewRouterWeekCompleter(r weekAIRouter) weather.WeekCompleter {
	return routerWeekCompleter{r: r}
}

// CompleteJSON 要求 JSON、標成這則訊息的最後一步（額度保證留 1 次給它）.
func (c routerWeekCompleter) CompleteJSON(
	ctx context.Context, system, prompt string, accept func(text string) bool,
) (text string, ok bool) {
	res := c.r.Complete(ctx, &ai.Request{System: system, Prompt: prompt, JSON: true, Accept: accept, Final: true})
	if !res.OK() {
		return "", false
	}
	return res.Text, true
}

// WithWeekAnalysis [F1221-06] 注入一週天氣分析用的 AI；不呼叫（或傳 nil）時一週分析只回程式排的摘要.
func (h *WebhookHandler) WithWeekAnalysis(c weather.WeekCompleter) *WebhookHandler {
	h.weekAI = c
	return h
}

// WeekAnalysis [F1221-06] 目前接上的一週分析 AI（接線測試用；可為 nil）.
func (h *WebhookHandler) WeekAnalysis() weather.WeekCompleter { return h.weekAI }

// quotaWeekCompleter [F1221-06] 被呼叫時才扣問答額度（不需要 AI 的回覆不扣）；超額回 ("", false) 不呼叫內層.
type quotaWeekCompleter struct {
	h      *WebhookHandler
	userID string
	inner  weather.WeekCompleter
}

func (q quotaWeekCompleter) CompleteJSON(
	ctx context.Context, system, prompt string, accept func(text string) bool,
) (text string, ok bool) {
	if !q.h.withinDailyLimit(ctx, "qa:count", q.userID, q.h.limits.question()) {
		return "", false
	}
	return q.inner.CompleteJSON(ctx, system, prompt, accept)
}

// weekCompleter 這則訊息用的 completer；AI 停用回 nil（未具型別）.
func (h *WebhookHandler) weekCompleter(userID string) weather.WeekCompleter {
	if h.weekAI == nil {
		return nil
	}
	return quotaWeekCompleter{h: h, userID: userID, inner: h.weekAI}
}

// intentWeekQuery [F1221-06] 帶日期範圍的 weather_query → 一週分析. 回 false = 交給問答（查無官方地名、回覆為空）.
// [F1232-01] 沒講地名、也沒有可接續的地點 → 反問想看哪裡.
func (h *WebhookHandler) intentWeekQuery(ctx context.Context, m *textMessage, args map[string]string, from, to string) bool {
	entries, ok := h.weekPlaceEntries(ctx, m, args)
	if !ok {
		if _, hasPlace := args["place"]; hasPlace {
			return false
		}
		h.askWeekPlace(ctx, m, from, to)
		return true
	}
	entries, truncated := capEntries(entries, maxPlaceForecasts)
	places, lookupFailed := h.weekPlaces(ctx, entries)
	if lookupFailed {
		_ = h.line.ReplyText(ctx, m.replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
		return true
	}
	req := weather.WeekRequest{Places: places, Now: h.dailyNow(), From: from, To: to, UserText: m.text}
	if err := h.line.StartLoading(ctx, m.userID, loadingSeconds); err != nil {
		slog.WarnContext(ctx, "start loading (week analysis)", "error", err)
	}
	bctx, cancel := context.WithTimeout(ctx, weekAnalysisTimeout)
	defer cancel()
	texts := buildWeekReply(bctx, h.weekCompleter(m.userID), &req)
	if len(texts) == 0 {
		return false
	}
	var undoErr error
	if !h.erasedAfterSent(ctx, m.userID) {
		undoErr = h.rememberWeekPlaces(ctx, m.userID, entries)
	}
	if truncated {
		texts[len(texts)-1] += "\n" + tooManyPlacesNote
	}
	if undoErr != nil {
		texts[len(texts)-1] += "\n" + eraseFailedMessage
	}
	_ = h.line.Reply(ctx, m.replyToken, weekMessages(texts, entries)...)
	return true
}

// weekPlaceEntries 一週路徑的地點（去重、依出現順序）. 原句有兩個以上官方地名 → 以原句為準（AI 可能只抽到其中一個，
// 同 intentWeatherQuery）；否則先用 AI 的 place，查不到或沒給就用原句的地名. 句中沒有任何地名、AI 也沒給 place 時，
// 只有上一輪剛回天氣且有上次地點才用它（J9），否則回 false.
func (h *WebhookHandler) weekPlaceEntries(
	ctx context.Context, m *textMessage, args map[string]string,
) ([]weather.DistrictEntry, bool) {
	place, hasPlace := args["place"]
	tokens := h.placeTokens(ctx, m.text, placesAnywhere)
	if hasPlace && len(tokens) < 2 {
		place = strings.ReplaceAll(strings.TrimSpace(place), "臺", "台")
		if fromAI := h.placeTokens(ctx, place, placesAnywhere); len(fromAI) > 0 {
			tokens = fromAI
		}
	}
	if entries := distinctEntries(tokens); len(entries) > 0 {
		return entries, true
	}
	if hasPlace || !m.afterWeather {
		return nil, false
	}
	city, district, ok := h.locations.LastPlace(ctx, m.userID)
	if !ok {
		return nil, false
	}
	return []weather.DistrictEntry{{City: city, District: district}}, true
}

// capEntries 取前 limit 個；超過回 truncated.
func capEntries(entries []weather.DistrictEntry, limit int) ([]weather.DistrictEntry, bool) {
	if len(entries) > limit {
		return entries[:limit], true
	}
	return entries, false
}

// weekPlaces 每個地點查一次預報（查無預報放 Forecast nil）；查詢出錯回 lookupFailed.
func (h *WebhookHandler) weekPlaces(ctx context.Context, entries []weather.DistrictEntry) (places []weather.WeekPlace, lookupFailed bool) {
	if h.weatherLookup == nil {
		return nil, true
	}
	for _, e := range entries {
		f, err := h.weatherLookup.WeekByCityAndDistrict(ctx, e.City, e.District)
		if err != nil {
			slog.ErrorContext(ctx, "weather lookup by city and district (week)", "error", err)
			return nil, true
		}
		places = append(places, weather.WeekPlace{Label: weekLabel(e), Forecast: f})
	}
	return places, false
}

// weekLabel 標題用地點名：縣市 + 空白 + 鄉鎮（同天氣卡標題）；縣市級資料只寫鄉鎮欄.
func weekLabel(e weather.DistrictEntry) string {
	if weather.NormalizePlace(e.City) == "台灣" {
		return e.District
	}
	return e.City + " " + e.District
}

// rememberWeekPlaces 記地點（同 replyForecastCard / markManyPlacesTurn）；回補刪失敗的 error.
func (h *WebhookHandler) rememberWeekPlaces(ctx context.Context, userID string, entries []weather.DistrictEntry) error {
	if len(entries) != 1 {
		return h.markManyPlacesTurn(ctx, userID)
	}
	h.locations.Remember(ctx, userID, entries[0].City, entries[0].District)
	h.locations.MarkWeatherTurn(ctx, userID)
	_, undoErr := h.recheckAfterWrite(ctx, userID, func(cctx context.Context) error {
		return h.locations.Forget(cctx, userID)
	})
	return undoErr
}

// weekMessages 每則一個文字訊息；只有最後一則掛「查○○天氣」按鈕與天氣快速按鈕.
func weekMessages(texts []string, entries []weather.DistrictEntry) []any {
	msgs := make([]any, 0, len(texts))
	for i, t := range texts {
		if i < len(texts)-1 {
			msgs = append(msgs, models.NewText(t))
			continue
		}
		var items []models.QuickReplyItem
		for _, e := range entries {
			items = append(items, models.MessageItem(
				truncateLabel("查"+weather.PlaceLabel(e)+"天氣", maxQuickReplyLabelLen), weather.PlaceQueryText(e)))
		}
		msgs = append(msgs, models.NewText(t, append(items, weatherQuickReplies()...)...))
	}
	return msgs
}
