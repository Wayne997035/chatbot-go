package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// maxButtonLabelLen LINE Flex 按鈕 label 的字數上限；超過時整則回覆會被 LINE 以 400 拒收
// （正式環境 log 2026-11-03 21:22:12「label must not be longer than 40 characters」）.
const maxButtonLabelLen = 40

// maxQuickReplyLabelLen LINE 快速回覆 label 的字數上限；超過時整則回覆會被拒收.
const maxQuickReplyLabelLen = 20

// buttonLabel [F24-03][F24-07] 把按鈕文字截到 LINE 上限內，被截斷時結尾加「…」.
// LINE 以字素（grapheme cluster）計 label 字數（https://developers.line.biz/en/docs/messaging-api/text-character-count/）；
// 這裡刻意改用 UTF-16 長度計算（emoji 算 2），比 LINE 的算法嚴格，只會截得更保守、不會超限.
// 以字素單元為單位截斷，不會切出半個國旗、孤立的 ZWJ / variation selector / 膚色.
func buttonLabel(s string) string {
	return truncateLabel(s, maxButtonLabelLen)
}

// truncateLabel [F24-87] 把 s 以 UTF-16 長度截到 limit 內，被截斷時結尾加「…」；地點卡片與快速回覆共用這一份.
//
// [F37-05] 兩個已知邊界：
//   - 第一個字素單元就超過 limit-1（例如 47 個 UTF-16 單元的 ZWJ 序列）時結果只有「…」：
//     自己的字素切分只是 LINE 切法的近似，切進一個序列中間可能產生半個 ZWJ 序列或國旗；
//     實際來源（Nominatim / CWA 地名）不會以 40 單元的單一字素開頭，按鈕點下去送出的文字另由 City+District 決定，所以接受只剩「…」.
//   - 非法 UTF-8：先以 strings.ToValidUTF8 把連續壞位元組收成一個 U+FFFD，輸出永遠是合法 UTF-8，單元數不會比原本多.
func truncateLabel(s string, limit int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if utf16Len(s) <= limit {
		return s
	}
	var b strings.Builder
	n := 0
	for _, unit := range graphemeUnits(s) {
		l := utf16Len(unit)
		if n+l > limit-1 {
			break
		}
		b.WriteString(unit)
		n += l
	}
	b.WriteString("…")
	return b.String()
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// isClusterExtender 跟著前一個字走的修飾字元：variation selector、膚色、keycap、tag.
func isClusterExtender(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0x1F3FB && r <= 0x1F3FF) || r == 0x20E3 || (r >= 0xE0020 && r <= 0xE007F)
}

// graphemeUnits 把字串切成不可分割的單元：成對的國旗、base + 修飾字元、以 ZWJ 連起來的序列.
func graphemeUnits(s string) []string {
	rs := []rune(s)
	var units []string
	for i := 0; i < len(rs); {
		end := unitEnd(rs, i)
		units = append(units, string(rs[i:end]))
		i = end
	}
	return units
}

// unitEnd 回傳從 i 開始的字素單元結束位置（不含）.
func unitEnd(rs []rune, i int) int {
	if isRegionalIndicator(rs[i]) && i+1 < len(rs) && isRegionalIndicator(rs[i+1]) {
		i += 2
	} else {
		i++
	}
	for i < len(rs) {
		switch {
		case isClusterExtender(rs[i]):
			i++
		case rs[i] == 0x200D: // ZWJ 連同其後一個字元
			i++
			if i < len(rs) {
				i++
			}
		default:
			return i
		}
	}
	return i
}

const (
	// intentGeocodeTimeout [F39-01] 意圖路徑（「X天氣」）等地名服務的上限；逾時照舊往下走.
	intentGeocodeTimeout = 10 * time.Second
	// geocodeLoadingDelay [F39-02] 地名查詢超過這個時間還沒回來，先送「輸入中」動畫；快取命中的常打短字不多付一趟 LINE API.
	geocodeLoadingDelay = 300 * time.Millisecond
	// geocodeLoadingSeconds [F39-02] 動畫秒數（LINE 限 5 的倍數）.
	geocodeLoadingSeconds = 10
	// geocodeLoadingCallTimeout [F39-02] StartLoading 這次呼叫自己的期限；LINE API 變慢時總等待最多多這個時間.
	geocodeLoadingCallTimeout = time.Second
)

// geocodeMode [F38-02] replyWeatherQuery 對地名服務（geocoding）的用法.
type geocodeMode int

const (
	// geocodeOff 只走精確與模糊（官方縣市鄉鎮名），不送地名服務.
	geocodeOff geocodeMode = iota
	// geocodeExtracted 意圖 AI 抽出的地名（「陽明山天氣」→「陽明山」）：唯一且非公車站結果直接回天氣.
	geocodeExtracted
)

// replyWeatherQuery 依序用精確、模糊、geocoding 比對地名並回覆天氣；回傳 true 表示已回覆.
// [F30-66] 打字原文只走精確與模糊（geocodeOff）；[F1204-09] 使用者直接打的短文字不再送地名服務；意圖 AI 抽出的地名（intentWeatherQuery）傳 geocodeExtracted.
func (h *WebhookHandler) replyWeatherQuery(ctx context.Context, userID, text, replyToken string, mode geocodeMode) bool {
	// 精確比對
	forecasts, err := h.weatherLookup.ByDistrict(ctx, text)
	if err != nil {
		// [F24-95] 不記使用者輸入原文與位置，只記字數.
		slog.Error("weather lookup by district", "query_len", utf8.RuneCountInString(text), "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
		return true
	}

	if len(forecasts) == 1 {
		h.replyForecast(ctx, userID, replyToken, &forecasts[0])
		return true
	}
	if len(forecasts) > 1 {
		reply := weather.FormatForecasts(forecasts)
		if err := h.markManyPlacesTurn(ctx, userID); err != nil { // [F1215-66] 同名多處一起回也是回了天氣
			reply += "\n" + eraseFailedMessage
		}
		_ = h.line.ReplyText(ctx, replyToken, reply, weatherQuickReplies()...)
		return true
	}

	// Fuzzy 比對
	if h.weatherRepo != nil {
		if done := h.handleFuzzyMatch(ctx, userID, text, replyToken); done {
			return true
		}
	}

	// Geocoding fallback
	if h.geocoder != nil {
		switch mode {
		case geocodeExtracted:
			// [F1207-01][F1208-89] 決策 9843a45c：地名含任何數字字元（「體重70」「一百多斤」「九份」）不外送第三方地名服務、也不寫地名快取（geocode3: 唯一寫入點在 Geocode 內，沒呼叫就不寫）；
			// 回 false = 交回呼叫端既有出口（intentWeatherQuery 回 false → 問答）.
			if fitness.HasNumeral(text) {
				return false
			}
			return h.handleGeocodingFallback(ctx, userID, text, replyToken)
		case geocodeOff:
		}
	}
	return false
}

// maxCandidateButtons [F24-89] 候選卡片按鈕數上限：鄉鎮最多的縣市高雄市有 38 個，
// 且 LINE bubble JSON 上限 30 KB.
const maxCandidateButtons = 40

// handleFuzzyMatch 執行模糊比對，回傳 true 表示已處理（不需繼續往下）.
func (h *WebhookHandler) handleFuzzyMatch(ctx context.Context, userID, text, replyToken string) bool {
	candidates, err := h.weatherRepo.FindAllDistricts(ctx)
	if err != nil {
		slog.Error("find all districts", "error", err)
		return false
	}

	matches := weather.FuzzyMatch(candidates, text)

	// [F24-89] 候選太多不出卡片，請使用者打完整地名；不設對話狀態.
	if len(matches) > maxCandidateButtons {
		_ = h.line.ReplyText(ctx, replyToken,
			fmt.Sprintf("符合的地點有 %d 個，請打得更完整，例如「台北市大安區」", len(matches)))
		return true
	}

	switch len(matches) {
	case 0:
		return false

	case 1:
		forecast, err := h.weatherLookup.ByCityAndDistrict(ctx, matches[0].City, matches[0].District)
		if err != nil {
			slog.Error("weather lookup by city and district (fuzzy)", "error", err)
			_ = h.line.ReplyText(ctx, replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
			return true
		}
		if forecast == nil {
			return false
		}
		h.replyForecast(ctx, userID, replyToken, forecast)
		return true

	default:
		// 多個結果 → 存 TypeLocationClarify state，回覆候選清單
		convCandidates := make([]conversation.CandidateLocation, 0, len(matches))
		for _, m := range matches {
			convCandidates = append(convCandidates, conversation.CandidateLocation{
				City:        m.City,
				District:    m.District,
				DisplayName: m.City + m.District,
				Source:      "fuzzy",
			})
		}

		clarifyState := &conversation.State{
			Type:       conversation.TypeLocationClarify,
			Candidates: convCandidates,
		}
		err := h.convManager.Set(ctx, userID, clarifyState)
		// [F291-03] 候選地名由使用者文字查得；刪除後落地的候選狀態要清掉，不送候選卡片.
		if h.guardAfterWrite(ctx, userID, replyToken, h.undoState(userID)) {
			return true
		}
		if err != nil {
			slog.Error("set location clarify state", "error", redact.Error(err))
		}

		_ = h.line.ReplyFlex(ctx, replyToken, "找到多個符合的地點，請選擇", buildCandidateFlexMessage(convCandidates))
		return true
	}
}

// geocodeOutcome [F39-02] geocodeWithLoading 的 goroutine 回傳給呼叫端的結果.
type geocodeOutcome struct {
	results []geocoding.GeocodeResult
	err     error
}

// geocodeLoadingDelayOrDefault [F40-03] 注入的 loadingDelay > 0 就用它（測試用），否則用常數 geocodeLoadingDelay.
func (h *WebhookHandler) geocodeLoadingDelayOrDefault() time.Duration {
	if h.loadingDelay > 0 {
		return h.loadingDelay
	}
	return geocodeLoadingDelay
}

// geocodeWithLoading [F39-02] 用預算 ctx（gctx）查地名；超過 geocodeLoadingDelay 還沒回來就先同步送「輸入中」動畫再等結果，
// 所以動畫一定排在回覆之前. 快取命中（300 毫秒內回來）不送.
// Geocode 在 goroutine 跑、結果走容量 1 的 channel（goroutine 永不阻塞）；goroutine 自己 recover，
// 因為 handleEventSafely 的 recover 罩不到新 goroutine，panic 轉成錯誤，呼叫端照出錯路徑往下.
// StartLoading 用自己的短期限 ctx（由事件 ctx 派生），且地名結果提早到達也不取消它：取消會讓動畫請求半途中止，「動畫先於回覆」就失效.
func (h *WebhookHandler) geocodeWithLoading(ctx, gctx context.Context, userID, text string) ([]geocoding.GeocodeResult, error) {
	// [F40-02] 地名服務的呼叫都經過這裡（直接打地名的路徑已刪，現在只剩意圖路徑）：把帳號放進 ctx，geocoding 層據此讓同一帳號同時只有一個未命中快取的查詢佔共用限速.
	// userID 只放 ctx，不進 log 與錯誤字串.
	gctx = geocoding.WithGateKey(gctx, userID)
	ch := make(chan geocodeOutcome, 1)
	go func() {
		var out geocodeOutcome
		defer func() {
			if rec := recover(); rec != nil {
				// log 只記過 redact 的 panic 值與堆疊，不記使用者原文.
				slog.Error("geocoder panicked", "query_len", utf8.RuneCountInString(text),
					"panic", redact.Error(fmt.Errorf("%v", rec)), "stack", string(debug.Stack()))
				out = geocodeOutcome{err: fmt.Errorf("geocoder panic: %v", rec)}
			}
			ch <- out
		}()
		out.results, out.err = h.geocoder.Geocode(gctx, text)
	}()

	timer := time.NewTimer(h.geocodeLoadingDelayOrDefault())
	defer timer.Stop()
	select {
	case out := <-ch:
		return out.results, out.err
	case <-timer.C:
	}

	lctx, cancel := context.WithTimeout(ctx, geocodeLoadingCallTimeout)
	if err := h.line.StartLoading(lctx, userID, geocodeLoadingSeconds); err != nil {
		slog.Debug("start loading animation", "error", redact.Error(err))
	}
	cancel()

	// Geocode 在 gctx 到期時會返回（F39-03）；再加 gctx.Done() 防假設落空.
	select {
	case out := <-ch:
		return out.results, out.err
	case <-gctx.Done():
		select {
		case out := <-ch:
			return out.results, out.err
		default:
			return nil, gctx.Err()
		}
	}
}

// handleGeocodingFallback 執行 geocoding 查詢，回傳 true 表示已處理.
func (h *WebhookHandler) handleGeocodingFallback(ctx context.Context, userID, text, replyToken string) bool {
	// [F39-01] 只有地名查詢用 10 秒預算（逾時照錯誤路徑回 false）；其後查天氣與回覆照舊用事件 ctx.
	gctx, cancel := context.WithTimeout(ctx, intentGeocodeTimeout)
	results, err := h.geocodeWithLoading(ctx, gctx, userID, text)
	cancel()
	if err != nil {
		// [F38-06] 錯誤可能夾帶請求 URL（q= 是原文）：過 redact.Error 才記.
		slog.Error("geocode query failed", "query_len", len([]rune(text)), "error", redact.Error(err))
		return false
	}

	switch {
	case len(results) == 0:
		return false

	// [F241-14] 唯一結果且只來自公車站（NeedsConfirm）時不直接回天氣，走 default 的確認卡片.
	case len(results) == 1 && !results[0].NeedsConfirm:
		h.replyGeocodeForecast(ctx, userID, replyToken, results[0])
		return true

	default:
		h.replyGeocodeCandidates(ctx, userID, replyToken, results)
		return true
	}
}

// replyGeocodeForecast 地名服務的唯一結果直接回該區天氣（意圖路徑）.
func (h *WebhookHandler) replyGeocodeForecast(ctx context.Context, userID, replyToken string, r geocoding.GeocodeResult) {
	forecast, err := h.weatherLookup.ByCityAndDistrict(ctx, r.City, r.District)
	if err != nil {
		slog.Error("weather lookup by city and district (geocode)", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
		return
	}
	if forecast == nil {
		_ = h.line.ReplyText(ctx, replyToken, "抱歉找不到該地點的天氣資料")
		return
	}
	h.replyForecast(ctx, userID, replyToken, forecast) // [F44-09] user 不要秀出 OpenStreetMap 來源標示
}

// replyGeocodeCandidates 把地名服務的候選存成 TypeLocationClarify 狀態並回候選選項卡（handleGeocodingFallback 用，意圖路徑）.
func (h *WebhookHandler) replyGeocodeCandidates(
	ctx context.Context, userID, replyToken string, results []geocoding.GeocodeResult,
) {
	convCandidates := make([]conversation.CandidateLocation, 0, len(results))
	for _, r := range results {
		displayName := r.DisplayName
		if displayName == "" {
			displayName = r.City + r.District
		}
		convCandidates = append(convCandidates, conversation.CandidateLocation{
			City:        r.City,
			District:    r.District,
			DisplayName: displayName,
			Source:      "geocode",
		})
	}

	clarifyState := &conversation.State{
		Type:       conversation.TypeLocationClarify,
		Candidates: convCandidates,
	}
	err := h.convManager.Set(ctx, userID, clarifyState)
	// [F291-03] 同上（geocode 候選）.
	if h.guardAfterWrite(ctx, userID, replyToken, h.undoState(userID)) {
		return
	}
	if err != nil {
		slog.Error("set location clarify state (geocode)", "error", redact.Error(err))
	}

	altText := "找到多個符合的地點，請選擇"
	if len(convCandidates) == 1 {
		altText = candidateConfirmAltText
	}
	card := buildCandidateFlexMessage(convCandidates)
	_ = h.line.ReplyFlex(ctx, replyToken, altText, card)
}

// candidateConfirmAltText [F241-14][F38-02] 只有一個候選（只來自公車站，或意圖抽出的地名只有一個區域）時的通知文字.
const candidateConfirmAltText = "找到一個符合的地點，請確認"

// buildCandidateFlexMessage [F24-03] 產生候選地點選擇 Flex Message.
// [F241-14] 只有一個候選時標題寫「找到一個符合的地點」，2 個以上維持「找到多個符合的地點」.
func buildCandidateFlexMessage(candidates []conversation.CandidateLocation) *models.BubbleContainer {
	candidateTitle := "找到多個符合的地點"
	if len(candidates) == 1 {
		candidateTitle = "找到一個符合的地點"
	}

	buttons := make([]any, 0, len(candidates))
	for i, c := range candidates {
		style := "secondary"
		if i == 0 {
			style = "primary"
		}
		// [F24-86] 送出「縣市+鄉鎮」讓聊天紀錄看得懂；缺任一則送編號.
		text := strconv.Itoa(i + 1)
		if c.City != "" && c.District != "" {
			text = c.City + c.District
		}
		buttons = append(buttons, models.ButtonComponent{
			Type:   "button",
			Style:  style,
			Height: "sm",
			Action: &models.MessageAction{
				Type:  actionTypeMessage,
				Label: buttonLabel(c.DisplayName),
				Text:  text,
			},
		})
	}

	return &models.BubbleContainer{
		Type: "bubble",
		Body: &models.BoxComponent{
			Type:    "box",
			Layout:  "vertical",
			Spacing: "sm",
			Contents: []any{
				models.TextComponent{
					Type:   "text",
					Text:   candidateTitle,
					Weight: "bold",
					Size:   "md",
				},
				models.TextComponent{
					Type:  "text",
					Text:  "請點選要查詢的地點",
					Size:  "sm",
					Color: "#888888",
				},
			},
		},
		Footer: &models.BoxComponent{
			Type:     "box",
			Layout:   "vertical",
			Spacing:  "sm",
			Contents: buttons,
		},
	}
}

func (h *WebhookHandler) handleLocationMessage(ctx context.Context, userID, address, replyToken string) {
	address = strings.ReplaceAll(address, "臺", "台")
	city, district := ParseAddress(address)
	if city == "" || district == "" {
		_ = h.line.ReplyText(ctx, replyToken, "無法解析地址，請傳送正確的位置資訊")
		return
	}

	forecast, err := h.weatherLookup.ByCityAndDistrict(ctx, city, district)
	if err != nil {
		slog.Error("weather lookup by location", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
		return
	}

	if forecast == nil {
		_ = h.line.ReplyText(ctx, replyToken, "找不到「"+city+district+"」的天氣資料")
		return
	}

	h.replyForecast(ctx, userID, replyToken, forecast)
}

// markManyPlacesTurn [F1215-66][F1215-74][F1215-75] 一次回了好幾個地點（同名多處、多地名）：記「上一輪是查天氣」，
// 並刪掉上次查詢的地點 —— 這一輪沒有單一個地點，接著的「那明天呢」NEVER 猜成更早查過的地方（交給 AI）.
// 比照 replyForecast 寫後再查刪除標記，寫入與刪除交錯時補刪 —— 否則使用者被告知已刪除後標記還留 30 分鐘
// （s1215c security-engineer R1-01）. 補刪失敗回傳 error，呼叫端在回覆最後附 eraseFailedMessage.
func (h *WebhookHandler) markManyPlacesTurn(ctx context.Context, userID string) error {
	if h.erasedAfterSent(ctx, userID) {
		return nil
	}
	// 上次地點刪不掉（Redis 失敗）就不記「上一輪是查天氣」：記了，接著的「那明天呢」會回成更早查過的地點.
	// 代價是下一則追問少一次直接回（交給 AI）.
	if err := h.locations.ForgetLastPlace(ctx, userID); err != nil {
		slog.WarnContext(ctx, "forget last place before weather turn", "error", err)
		return nil
	}
	h.locations.MarkWeatherTurn(ctx, userID)
	_, undoErr := h.recheckAfterWrite(ctx, userID, func(cctx context.Context) error {
		return h.locations.Forget(cctx, userID)
	})
	return undoErr
}

// replyForecast 回覆單一地區天氣，附上生活建議與快速回覆按鈕.
func (h *WebhookHandler) replyForecast(
	ctx context.Context, userID, replyToken string, forecast *weatherstore.WeatherForecast,
) {
	// [F1215-77] 建議依今天的數字算，所以接在今天段後面、明天段前面 —— NEVER 排在明天段下面讓人當成明天的建議.
	h.replyForecastCard(ctx, userID, replyToken, forecast, forecastCard{
		body: weather.FormatTodayForecast(forecast), tipFrom: forecast, after: weather.FormatTomorrowSection(forecast),
	})
}

// forecastCard [F1215-75] 一張天氣卡：body 格式化好的預報；tipFrom 算建議用的預報（「那明天呢」的卡用明天那段，
// NEVER 拿今天的數字給明天的建議）；after 接在建議之後（[F1215-77] 今天卡的明天段）；
// note 非空時接在 after 之後、刪除失敗說明之前.
type forecastCard struct {
	body    string
	tipFrom *weatherstore.WeatherForecast
	after   string
	note    string
}

// replyForecastCard 記住 forecast 的地點、回 card. replyForecast 與「那明天呢」共用.
func (h *WebhookHandler) replyForecastCard(
	ctx context.Context, userID, replyToken string, forecast *weatherstore.WeatherForecast, card forecastCard,
) {
	// [F24-64] 刪除資料之前送出的查詢不把地點記回去；天氣預報本身是公開資料，照常回覆
	var undoErr error
	if !h.erasedAfterSent(ctx, userID) {
		h.locations.Remember(ctx, userID, forecast.City, forecast.District)
		h.locations.MarkWeatherTurn(ctx, userID) // [F1215-66] 下一則「那士林呢」是在接著查天氣
		// [F241-07][F291-05] 寫後再查：刪除流程先 mark 再 Forget，所以檢查與寫入之間完成的刪除，這裡一定看得到標記；
		// 補刪失敗要讓使用者知道（預報照回，最後附一行），不能默默留著已承諾刪除的地點.
		_, undoErr = h.recheckAfterWrite(ctx, userID, func(cctx context.Context) error {
			return h.locations.Forget(cctx, userID)
		})
	}
	reply := card.body
	if tip := h.advisor.Tip(ctx, card.tipFrom); tip != "" {
		reply += "建議：" + tip + "\n"
	}
	reply += card.after
	reply = strings.TrimRight(reply, "\n")
	if card.note != "" {
		reply += "\n" + card.note
	}
	if undoErr != nil {
		reply += "\n" + eraseFailedMessage
	}
	_ = h.line.ReplyText(ctx, replyToken, reply, weatherQuickReplies()...)
}

// weatherQuickReplies 天氣回覆下方的快速按鈕.
func weatherQuickReplies() []models.QuickReplyItem {
	return []models.QuickReplyItem{
		models.LocationItem("傳送我的位置"),
		models.MessageItem("開啟天氣特報", keywordWeatherWarningOn),
		models.MessageItem("使用說明", keywordHelp),
	}
}

// clarifyNoSuchOptionMessage [F37-04] 選單開著時打了選不到候選的數字.
const clarifyNoSuchOptionMessage = "沒有這個選項，請點選上方卡片的地點"

// isDigitOnly s 非空且全是 ASCII 0-9 或全形 ０-９.
func isDigitOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < '０' || r > '９') {
			return false
		}
	}
	return true
}

// asciiDigits 把全形數字 ０-９ 轉成半形，其他字元原樣保留（foldFullwidthNumber 也用它 [F1208-70]）.
func asciiDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '０' && r <= '９' {
			return r - '０' + '0'
		}
		return r
	}, s)
}

// hasAskPrefix [F38-09] 文字以「問 」「問:」「問：」開頭（askPrefixes）.
func hasAskPrefix(text string) bool {
	for _, p := range askPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// handleLocationClarify 處理地點澄清對話（多候選地點時）.
// [F26-04] 回傳 false 表示使用者的字對不上任何候選（換話題了）：狀態已清除、沒有回覆，呼叫端照一般流程處理這則訊息.
func (h *WebhookHandler) handleLocationClarify(
	ctx context.Context, userID, text, replyToken string, state *conversation.State,
) bool {
	candidates := state.Candidates
	if len(candidates) == 0 {
		_ = h.convManager.Delete(ctx, userID)
		_ = h.line.ReplyText(ctx, replyToken, "找不到候選地點，請重新輸入地區名稱")
		return true
	}

	// [F38-09] 「問 …」（含「不是要查天氣」按鈕送的「問 <原文>」）是換話題：不拿去比對候選（原文含區名時會被誤選成天氣）.
	selected := findClarifyCandidate(text, candidates)
	if hasAskPrefix(text) {
		selected = nil
	}
	if selected == nil && isDigitOnly(strings.TrimSpace(text)) {
		// [F37-04] 只含數字、選不到候選（0、超出張數、長到 Atoi 解析不了）：選單保留（不 Delete、不 Set，
		// 到期時間不延長）、不進 AI；卡片按鈕沒有編號，所以不出現「1~N」.
		_ = h.line.ReplyText(ctx, replyToken, clarifyNoSuchOptionMessage)
		return true
	}
	if selected == nil {
		if err := h.convManager.Delete(ctx, userID); err != nil {
			slog.Error("delete location clarify state", "error", err)
		}
		return false
	}

	// 清除對話狀態
	if err := h.convManager.Delete(ctx, userID); err != nil {
		slog.Error("delete location clarify state", "error", err)
	}

	// 查詢天氣
	forecast, err := h.weatherLookup.ByCityAndDistrict(ctx, selected.City, selected.District)
	if err != nil {
		slog.Error("weather lookup after clarify", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "查詢天氣資料時發生錯誤，請稍後再試")
		return true
	}

	if forecast == nil {
		_ = h.line.ReplyText(ctx, replyToken, "抱歉找不到該地點的天氣資料")
		return true
	}

	h.replyForecast(ctx, userID, replyToken, forecast)
	return true
}

// findClarifyCandidate 從 candidates 中根據 user 輸入找到選擇的候選地點.
// 支援（依序）：縣市+鄉鎮完全相同、數字索引（"1"、"2"...）、包含 district 名稱的文字.
// [F26-04] District 為空的候選不參與文字比對；「候選區名包含使用者打的字」只在使用者打 ≥2 個字時成立.
func findClarifyCandidate(text string, candidates []conversation.CandidateLocation) *conversation.CandidateLocation {
	text = strings.TrimSpace(text)

	// [F24-86] 先精確比對「縣市+鄉鎮」（臺→台 正規化後相等）；同名鄉鎮才不會選錯.
	for i, c := range candidates {
		if c.City != "" && c.District != "" && strings.ReplaceAll(c.City+c.District, "臺", "台") == text {
			result := candidates[i]
			return &result
		}
	}

	// 嘗試數字選擇
	// [F37-04] 全形數字（「２」）只在整串都是數字時轉成半形再交給 Atoi；Atoi 本身接受的範圍（例如「+2」）不變.
	// [F1208-76] 入口 router.go 的 handleTextMessage 已用 foldFullwidthNumber 摺成半形，production 走到這裡永遠是半形；全形分支只剩直接呼叫的單元測試可達，不是第二道防線.
	numText := text
	if isDigitOnly(text) {
		numText = asciiDigits(text)
	}
	if idx, err := strconv.Atoi(numText); err == nil {
		if idx >= 1 && idx <= len(candidates) {
			c := candidates[idx-1]
			return &c
		}
		return nil
	}

	// 嘗試地名比對（包含 district）
	for i, c := range candidates {
		if c.District == "" {
			continue
		}
		if strings.Contains(text, c.District) || (utf8.RuneCountInString(text) >= 2 && strings.Contains(c.District, text)) {
			result := candidates[i]
			return &result
		}
	}

	return nil
}
