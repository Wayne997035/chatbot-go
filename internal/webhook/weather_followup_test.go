package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/intent"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// promptRecorder 意圖 AI 的假 completer：固定回 answer，記下每次送出的使用者訊息段.
type promptRecorder struct {
	mu      sync.Mutex
	answer  string
	prompts []string
}

func (r *promptRecorder) Complete(_ context.Context, req *ai.Request) ai.Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompts = append(r.prompts, req.Prompt)
	if req.Accept != nil && !req.Accept(r.answer) {
		return ai.Result{Errors: []string{"invalid"}}
	}
	return ai.Result{Text: r.answer, Provider: "groq", Model: "m1"}
}

// newFollowUpFixture [F1215-66][F1215-67][F1215-68] 全台官方清單、有地點記憶（上一輪標記與上次查詢地點）、問答與意圖 AI 都開.
// 意圖 AI 由 rec 回答（none/low = 判不出來），問答固定回 assistantAnswer.
func newFollowUpFixture(t *testing.T, rec *promptRecorder) *intentFixture {
	t.Helper()
	return newFollowUpFixtureWith(t, rec, false)
}

// newFollowUpFixtureWith [F1215-75] withTomorrow 為真時每筆預報都有明天的時段（12小時降雨機率 70%，
// 開始時間是台灣時間的明天 06:00 —— 天氣卡依顯示當下的日期挑「明天」）.
func newFollowUpFixtureWith(t *testing.T, rec *promptRecorder, withTomorrow bool) *intentFixture {
	t.Helper()
	tomorrowPoP := ""
	if withTomorrow {
		tomorrowPoP = "70"
	}
	return newFollowUpFixturePoP(t, rec, "30", tomorrowPoP)
}

// newFollowUpFixturePoP [F1215-77] 同 newFollowUpFixtureWith，每筆預報今天、明天的 12 小時降雨機率由參數給；
// tomorrowPoP 空字串 = 沒有明天的時段.
func newFollowUpFixturePoP(t *testing.T, rec *promptRecorder, todayPoP, tomorrowPoP string) *intentFixture {
	t.Helper()
	entries := allTownshipEntries()
	f := newIntentFixture(t, "")
	// 明天、後天兩段同值：測試剛好跨過台灣午夜時，顯示端改挑後天那段，斷言照樣成立（挑哪天由 weather 套件的固定時鐘測試守）.
	cst := time.FixedZone("CST", 8*3600)
	tomorrow := time.Now().In(cst).AddDate(0, 0, 1).Format("2006-01-02") + "T06:00:00+08:00"
	dayAfter := time.Now().In(cst).AddDate(0, 0, 2).Format("2006-01-02") + "T06:00:00+08:00"
	byDistrict := make(map[string][]weatherstore.WeatherForecast)
	for _, e := range entries {
		fc := forecastOf(e.City, e.District)
		fc.Elements[0].Value = todayPoP
		if tomorrowPoP != "" {
			fc.NextDays = []weatherstore.ForecastElement{
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: tomorrowPoP, StartTime: tomorrow},
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: tomorrowPoP, StartTime: dayAfter},
			}
		}
		byDistrict[e.District] = append(byDistrict[e.District], fc)
	}
	repo := &namedWeatherRepo{byDistrict: byDistrict, districts: entries}
	lookup := weather.NewLookup(repo, nil, 60)
	locs := weather.NewUserLocations(nil, lookup)
	f.h = NewWebhookHandlerWithOptions(f.api.client, nil, lookup, f.alert, f.conv, bareGeo(), repo).
		WithAssistant(assistant.New(&assistant.Config{Completer: f.qa, Weather: locs}), locs).
		WithIntent(intent.New(rec)).
		WithAdvisor(weather.NewAdvisor())
	return f
}

// quickReplyLabels 最後一則回覆的快速回覆按鈕標籤.
func (f *intentFixture) quickReplyLabels(t *testing.T) []string {
	t.Helper()
	var msg struct {
		Messages []struct {
			QuickReply struct {
				Items []struct {
					Action struct {
						Label string `json:"label"`
						Text  string `json:"text"`
					} `json:"action"`
				} `json:"items"`
			} `json:"quickReply"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(f.api.lastReply(t)), &msg); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range msg.Messages {
		for _, it := range m.QuickReply.Items {
			out = append(out, it.Action.Label+"="+it.Action.Text)
		}
	}
	return out
}

func hasLabel(labels []string, want string) bool {
	for _, l := range labels {
		if strings.HasPrefix(l, want+"=") {
			return true
		}
	}
	return false
}

// [F1215-66] 上一輪剛回天氣：「那士林呢」直接回士林天氣、不送意圖 AI；聊過別的之後「那內湖呢」不直接回（送 AI）.
func TestFollowUpAfterWeatherRepliesDirectly(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixture(t, rec)
	mustContain(t, f.say(t, "中正區"), "中正區", "降雨機率")
	before := len(rec.prompts)
	reply := f.say(t, "那士林呢")
	mustContain(t, reply, "士林區", "降雨機率")
	if len(rec.prompts) != before {
		t.Errorf("a place-only follow-up right after a weather reply must not go to the intent AI")
	}
	mustContain(t, f.say(t, "內湖的呢"), "內湖區", "降雨機率") // 接著再換一次地點

	// [F1221-13] 含明天的追問不再直接回天氣卡：「那士林明天呢」送意圖分類（明天一律走分析），不回士林的卡.
	before = len(rec.prompts)
	if reply = f.say(t, "那士林明天呢"); len(rec.prompts) != before+1 || strings.Contains(reply, "降雨機率") {
		t.Errorf("「那士林明天呢」 must go to the intent AI and not reply a weather card: prompts +%d, %s", len(rec.prompts)-before, reply)
	}

	// 空白訊息也會取走標記（提前回覆的路徑）.
	f.say(t, "大安區")
	f.h.handleTextMessage(context.Background(), "U1", "   ", "tok")
	before = len(rec.prompts)
	if reply = f.say(t, "那士林呢"); strings.Contains(reply, "降雨機率") || len(rec.prompts) == before {
		t.Errorf("an empty message in between must consume the mark: %s", reply)
	}

	// [F1215-73] 超長訊息（提前回覆的路徑）也會取走標記（s1215c testing-reality-checker R1-02）.
	f.say(t, "大安區")
	f.h.handleTextMessage(context.Background(), "U1", strings.Repeat("字", maxInputRunes+1), "tok")
	before = len(rec.prompts)
	if reply = f.say(t, "那士林呢"); strings.Contains(reply, "降雨機率") || len(rec.prompts) == before {
		t.Errorf("an over-long message in between must consume the mark: %s", reply)
	}

	// 中間聊了別的：標記已被那一則取走，「那內湖呢」不再算接著查天氣.
	f.say(t, "士林夜市好吃嗎")
	before = len(rec.prompts)
	reply = f.say(t, "那內湖呢")
	if strings.Contains(reply, "降雨機率") || len(rec.prompts) == before {
		t.Errorf("after a chat turn the follow-up must go to the intent AI, not straight to weather: %s", reply)
	}
}

// [F1215-66][F1215-67] 沒查過天氣：「那士林呢」照舊送意圖 AI（不帶旗標）；剛查過天氣的其他句子送 AI 時帶旗標.
func TestFollowUpWithoutWeatherTurnGoesToAI(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixture(t, rec)
	f.say(t, "那士林呢")
	if len(rec.prompts) != 1 || strings.Contains(rec.prompts[0], "上一輪使用者剛查過天氣") {
		t.Fatalf("no weather turn: one AI call without the flag, got %q", rec.prompts)
	}
	f.say(t, "內湖")
	f.say(t, "士林夜市好吃嗎")
	if last := rec.prompts[len(rec.prompts)-1]; !strings.Contains(last, "上一輪使用者剛查過天氣") {
		t.Errorf("right after a weather reply the classifier must get the flag: %s", last)
	}
	f.say(t, "那大安呢")
	if last := rec.prompts[len(rec.prompts)-1]; strings.Contains(last, "上一輪使用者剛查過天氣") {
		t.Errorf("the turn after a chat answer must not carry the flag: %s", last)
	}
	t.Run("date range without place", followUpDateRangeWithoutLastPlace)
}

// [F1221-06][J9][F1232-01] 沒有查過天氣（上一輪不是天氣）時，分類回 from/to 無 place 也不取上次地點，反問想看哪裡；
// 剛查完天氣但沒有單一上次地點（一次回了好幾個地點）也不補地點.
func followUpDateRangeWithoutLastPlace(t *testing.T) {
	t.Run("previous turn was not weather", followUpIgnoresLastPlaceAfterChat)
	t.Run("no single last place", func(t *testing.T) {
		seam := installWeekSeam(t, "不該出現")
		f, _ := weekFixture(t, weekDecision(""))
		f.say(t, "中正區")
		asked := len(f.qa.asked)
		reply := f.say(t, "那明天呢")
		if seam.builds() != 0 {
			t.Errorf("builds=%d, want no analysis", seam.builds())
		}
		mustAskWeekPlace(t, f, reply, asked)
	})
}

func followUpIgnoresLastPlaceAfterChat(t *testing.T) {
	seam := installWeekSeam(t, "不該出現")
	f, c := weekFixture(t, &intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}})
	f.say(t, "內湖")
	f.say(t, "士林夜市好吃嗎") // 取走「上一輪是天氣」標記；上次地點仍在
	c.setRes(weekDecision(""))
	asked := len(f.qa.asked)
	reply := f.say(t, "那明天呢")
	if seam.builds() != 0 {
		t.Errorf("builds=%d, want no analysis", seam.builds())
	}
	mustAskWeekPlace(t, f, reply, asked)
	if last := c.hints[len(c.hints)-1]; last.AfterWeather {
		t.Errorf("the turn after a chat turn must not carry AfterWeather: %+v", last)
	}
}

// [F1215-68] 問答回覆：句中提到地點、看得出跟天氣有關 → 附「查○○天氣」按鈕；同形字句與聊吃的不附. AI 問答停用時固定句也附.
func TestAnswerOffersPlaceWeatherButtons(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixture(t, rec)
	// 「那士林\a呢」夾控制字元：問答背景用 CleanQuestion 後的字判，按鈕也要用同一份，否則背景說有按鈕、實際沒附.
	for text, place := range map[string]string{"我在內湖 體溫幾度算發燒": "台北市內湖區", "那士林呢": "台北市士林區", "那士林\a呢": "台北市士林區"} {
		mustContain(t, f.say(t, text), assistantAnswer)
		if labels := f.quickReplyLabels(t); !hasLabel(labels, "查"+place+"天氣") || len(labels) > 13 {
			t.Errorf("%q: quick replies %v, want 查%s天氣 and at most 13 items (LINE limit)", text, labels, place)
		}
		// 背景行與實際附的按鈕同一份：模型被告知的地點 = 按鈕上的地點.
		if p := f.qa.asked[len(f.qa.asked)-1]; !strings.Contains(p, "回答下方附查天氣按鈕的地點："+place) {
			t.Errorf("%q: the assistant context must list the same button place %s:\n%s", text, place, p)
		}
	}
	for _, text := range []string{"我要怎麼成功減重", "士林夜市好吃嗎"} {
		mustContain(t, f.say(t, text), assistantAnswer)
		for _, l := range f.quickReplyLabels(t) {
			if strings.HasPrefix(l, "查") && strings.Contains(l, "天氣=") {
				t.Errorf("%q must not offer a weather button: %v", text, l)
			}
		}
	}
	off := newPlacesFixtureWith(t, "", false, allTownshipEntries())
	off.say(t, "我在內湖 體溫幾度算發燒")
	if labels := off.quickReplyLabels(t); !hasLabel(labels, "查台北市內湖區天氣") {
		t.Errorf("AI-off fallback must offer the button too: %v", labels)
	}
}

// [F1215-68] 全台每個鄉鎮與縣市：按鈕送出的文字不經 AI 回得到那裡的天氣.
func TestEveryPlaceButtonRepliesWeather(t *testing.T) {
	entries := allTownshipEntries()
	f := newPlacesFixtureWith(t, answerJSON("none", "", "low"), true, entries)
	f.ai.failNow = true
	for _, e := range entries {
		if label := "查" + weather.PlaceLabel(e) + "天氣"; utf8.RuneCountInString(label) > maxQuickReplyLabelLen {
			t.Errorf("button label %q over the LINE limit %d", label, maxQuickReplyLabelLen)
		}
		name := weather.PlaceQueryText(e)
		reply := f.say(t, name)
		if !strings.Contains(reply, "降雨機率") ||
			!strings.Contains(reply, e.District) && !strings.Contains(reply, weather.NormalizePlace(e.District)) {
			t.Errorf("button text %q must reply the weather of %s%s: %.160s", name, e.City, e.District, reply)
		}
	}
}

// [F1215-70] 正式環境：查過內湖、之後收到別處的特報，回「結果沒雨捏 天氣又好」，問答卻答內湖的預報.
// 句中沒有地點：不論聊天或發問，問答背景都沒有任何地點的預報、也不附查天氣按鈕（模型講不到上次查的地方）；
// 句中有地點照舊帶那裡的天氣與按鈕（同一支測試裡的正向，證明背景真的有被檢查）.
func TestChatAboutWeatherDoesNotBringUpLastPlace(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixture(t, rec)
	mustContain(t, f.say(t, "內湖"), "內湖區", "降雨機率")
	for _, text := range []string{
		"結果沒雨捏 天氣又好", "天氣很好", "天氣很好呢", "天氣又好 可以出去跑步", "南部天氣超好 哪有下雨", "會下雨嗎", "明天會冷嗎",
	} {
		mustContain(t, f.say(t, text), assistantAnswer)
		if p := f.qa.asked[len(f.qa.asked)-1]; strings.Contains(p, "內湖") || strings.Contains(p, "降雨機率") || strings.Contains(p, "查天氣按鈕") {
			t.Errorf("%q: a message without a place must not bring any place's weather into the context:\n%s", text, p)
		}
		for _, l := range f.quickReplyLabels(t) {
			if strings.HasPrefix(l, "查") && strings.Contains(l, "天氣=") {
				t.Errorf("%q must not offer a weather button: %v", text, l)
			}
		}
	}
	mustContain(t, f.say(t, "士林會下雨嗎"), assistantAnswer)
	if p := f.qa.asked[len(f.qa.asked)-1]; !strings.Contains(p, "士林區") || !strings.Contains(p, "降雨機率") || strings.Contains(p, "內湖") {
		t.Errorf("a place in the question: the context carries that place only:\n%s", p)
	}
}

// [F1221-19] 決策 8b12f88a：剛查完天氣說「那明天呢」不再回明天卡 → 一律送意圖分類；分類帶日期範圍（沒有地點）時，
// 剛查完天氣才用上次查詢地點走一週分析（回覆文字內容由 B 與第三棒守；這裡驗送進去的請求與回覆 = 假 build 的訊息）.
// 「那士林明天呢」換地點也送分類、不回今天卡. 聊了別的、沒查過天氣沒有上次地點可用；一次回好幾個地點沒有單一地點，NEVER 猜成更早查過的內湖.
func TestTomorrowFollowUpAfterWeather(t *testing.T) {
	seam := installWeekSeam(t, "一週分析回覆")
	f, c := weekFixture(t, weekDecision(""))
	first := c.count()
	if reply := f.say(t, "那明天呢"); c.count() != first+1 || seam.builds() != 0 || strings.Contains(reply, "一週分析回覆") {
		t.Errorf("no weather turn: must go to the classifier and not use any last place: classifier=%d builds=%d %s", c.count()-first, seam.builds(), reply)
	}
	mustContain(t, f.say(t, "取消"), "已取消") // [F1232-04] 不回答反問
	mustContain(t, f.say(t, "內湖"), "內湖區", "降雨機率")
	for i, text := range []string{"那明天呢", "那明天會下雨嗎", "明天要帶傘嗎"} {
		before := c.count()
		reply := replyTextOf(t, f.say(t, text))
		if c.count() != before+1 {
			t.Errorf("%q right after a weather reply must go to the classifier", text)
		}
		req := seam.lastReq(t)
		if seam.builds() != i+1 || len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" || req.UserText != text {
			t.Errorf("%q: builds=%d request=%+v, want the last place 台北市 內湖區 and the original text", text, seam.builds(), req)
		}
		if reply != "一週分析回覆" || strings.Contains(reply, "降雨機率") {
			t.Errorf("%q: the reply must be the analysis, not a card: %s", text, reply)
		}
	}
	c.setRes(weekDecision("士林"))
	before := c.count()
	reply := replyTextOf(t, f.say(t, "那士林明天呢"))
	if req := seam.lastReq(t); c.count() != before+1 || len(req.Places) != 1 || req.Places[0].Label != "台北市 士林區" || strings.Contains(reply, "降雨機率") {
		t.Errorf("「那士林明天呢」 must go to the classifier and analyze 士林: request=%+v reply=%s", req, reply)
	}
	c.setRes(&intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}})
	f.say(t, "士林夜市好吃嗎")
	c.setRes(weekDecision(""))
	builds := seam.builds()
	f.say(t, "那明天呢")
	if seam.builds() != builds {
		t.Error("after a chat turn the last place must not be used")
	}
	f.say(t, "內湖")
	f.say(t, "中正區") // 台北、基隆兩筆：沒有單一上次地點
	builds = seam.builds()
	if reply := f.say(t, "那明天呢"); seam.builds() != builds || strings.Contains(reply, "內湖區") {
		t.Errorf("after a reply with several places there is no single last place; must not guess 內湖: %s", reply)
	}
}

// [F1221-14] 今天卡建議依今天的數字算（今天 80%、明天 10%）：卡裡只有今天，沒有明天段與明天的 10%；
// 問明天一律走分析（「那內湖明天呢」換地點也是）.
func TestTipFollowsTheDayItIsBasedOn(t *testing.T) {
	seam := installWeekSeam(t, "分析")
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixturePoP(t, rec, "80", "10")
	card := replyTextOf(t, f.say(t, "內湖"))
	mustContain(t, card, "建議：降雨機率偏高", "80%")
	if strings.Contains(card, "明天天氣預報") || strings.Contains(card, "10%") {
		t.Errorf("the card is about today only:\n%s", card)
	}
	f.h = f.h.WithIntent(&aiT2Classifier{res: *weekDecision("內湖")})
	reply := replyTextOf(t, f.say(t, "那內湖明天呢"))
	if seam.builds() != 1 || reply != "分析" {
		t.Errorf("tomorrow goes to the week analysis: builds=%d reply=%s", seam.builds(), reply)
	}
}

// [F1221-19] 換地點問明天也是查天氣：記住新地點（接著「那明天呢」= 內湖，不是更早的士林）並記「上一輪是查天氣」.
func TestTomorrowPlaceFollowUpRemembersPlace(t *testing.T) {
	seam := installWeekSeam(t, "分析")
	f, c := weekFixture(t, weekDecision("內湖"))
	mustContain(t, f.say(t, "士林"), "士林區")
	f.say(t, "那內湖明天呢")
	if req := seam.lastReq(t); len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" {
		t.Fatalf("request = %+v, want 內湖", req)
	}
	c.setRes(weekDecision(""))
	f.say(t, "那明天呢")
	if req := seam.lastReq(t); seam.builds() != 2 || len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" {
		t.Errorf("after 「那內湖明天呢」 the last place is 內湖: builds=%d request=%+v", seam.builds(), req)
	}
}

// [F1221-19] 換地點問明天時刪除資料剛好落在寫入當下：回覆照送，地點與「上一輪是查天氣」標記補刪不留.
func TestTomorrowPlaceFollowUpDropsPlaceAfterErasureRace(t *testing.T) {
	installWeekSeam(t, "分析")
	f, _ := weekFixture(t, weekDecision("內湖"))
	fake := newHookRedis()
	f.h.locations = weather.NewUserLocations(fake.client(t), weather.NewLookup(&namedWeatherRepo{districts: allTownshipEntries()}, nil, 60))
	mustContain(t, f.say(t, "士林"), "士林區")
	fake.beforeSet = func(key string) {
		if strings.HasPrefix(key, "loc2:") {
			markErased(t, f.h.erased, context.Background(), "U1")
		}
	}
	f.h.handleTextMessage(sentMinuteAgo(), "U1", "那內湖明天呢", "tok")
	if reply := replyTextOf(t, f.api.lastReply(t)); reply != "分析" {
		t.Errorf("reply = %s", reply)
	}
	if fake.has("loc2:U1") || fake.has("wturn:U1") {
		t.Error("the place and the weather-turn mark written while the user erased their data must be deleted again")
	}
}

// [F1221-19] 同名多處（中正區：台北、基隆）只有一筆有預報：兩筆都送進分析，沒預報那筆 Forecast 為 nil（B 出「還在更新」）.
func TestTomorrowPlaceFollowUpOneOfManyHasForecast(t *testing.T) {
	seam := installWeekSeam(t, "分析")
	f, _ := weekFixture(t, weekDecision("中正"))
	mustContain(t, f.say(t, "內湖"), "內湖區")
	named, ok := f.h.weatherRepo.(*namedWeatherRepo)
	if !ok {
		t.Fatalf("fixture repo is %T", f.h.weatherRepo)
	}
	f.h.weatherLookup = weather.NewLookup(&oneCityRepo{WeatherRepository: named, city: "台北市"}, nil, 60)
	f.say(t, "那中正明天呢")
	req := seam.lastReq(t)
	if len(req.Places) != 2 || req.Places[0].Label != "台北市 中正區" || req.Places[0].Forecast == nil ||
		req.Places[1].Label != "基隆市 中正區" || req.Places[1].Forecast != nil {
		t.Errorf("places = %+v, want 台北市 中正區 with a forecast and 基隆市 中正區 without", req.Places)
	}
}

// oneCityRepo 依城市與行政區查時只回 city 那個縣市的預報（其他縣市查無資料），其餘照內嵌的 repo.
type oneCityRepo struct {
	weatherstore.WeatherRepository
	city string
}

func (r *oneCityRepo) FindByDistrictAndCity(ctx context.Context, district, city string) (*weatherstore.WeatherForecast, error) {
	if city != r.city {
		return nil, nil
	}
	return r.WeatherRepository.FindByDistrictAndCity(ctx, district, city)
}

// [F1221-19] 換地點問明天、查那個地點的預報失敗：回查詢錯誤句，不呼叫分析；查無資料 → 照樣送進分析（Forecast nil）.
func TestTomorrowPlaceFollowUpLookupFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"lookup error", errors.New("mongo down")}, {"no forecast", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			seam := installWeekSeam(t, "分析")
			f, _ := weekFixture(t, weekDecision("士林"))
			mustContain(t, f.say(t, "內湖"), "內湖區")
			f.h.weatherLookup = weather.NewLookup(&failingCityRepo{err: tc.err}, nil, 60)
			reply := replyTextOf(t, f.say(t, "那士林明天呢"))
			if tc.err != nil && (seam.builds() != 0 || !strings.Contains(reply, "查詢天氣資料時發生錯誤")) {
				t.Errorf("lookup error: want the error reply without the analysis, builds=%d: %s", seam.builds(), reply)
			}
			if tc.err == nil && (seam.builds() != 1 || seam.lastReq(t).Places[0].Forecast != nil) {
				t.Errorf("no forecast: the place goes to the analysis with a nil forecast, builds=%d: %s", seam.builds(), reply)
			}
		})
	}
}

// [F1221-19] 預報有今天的 Elements、沒有一週資料（Week 空）：照樣把請求交給分析（由 B 出「還在更新」），NEVER 退回今天卡.
func TestTomorrowFollowUpWithoutTomorrowData(t *testing.T) {
	seam := installWeekSeam(t, "分析（資料還在更新）")
	f := newFollowUpFixtureWith(t, &promptRecorder{answer: answerJSON("none", "", "low")}, false)
	c := &aiT2Classifier{res: intent.Decision{
		Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh,
		Args: map[string]string{"from": "2026-12-23", "to": "2026-12-23"},
	}}
	f.h = f.h.WithIntent(c)
	f.say(t, "內湖")
	reply := replyTextOf(t, f.say(t, "那明天呢"))
	req := seam.lastReq(t)
	if seam.builds() != 1 || req.From != "2026-12-23" || req.To != "2026-12-23" || len(req.Places) != 1 || req.Places[0].Forecast == nil || len(req.Places[0].Forecast.Elements) == 0 {
		t.Errorf("builds=%d request=%+v, want one build for 內湖 with today's elements and no week data", seam.builds(), req)
	}
	if reply != "分析（資料還在更新）" || strings.Contains(reply, "降雨機率 :") {
		t.Errorf("the reply is the analysis, not the today card: %s", reply)
	}
}

// [F1215-75] 一次回好幾個地點時，上次查詢的地點在 Redis 刪不掉 → 不記「上一輪是查天氣」：
// 接著的「那明天呢」不用上次地點，NEVER 回成更早查過的內湖（標記記了，LastPlace 會從 Redis 讀回內湖）.
func TestManyPlacesForgetFailureLeavesNoFollowUp(t *testing.T) {
	seam := installWeekSeam(t, "分析")
	f, c := weekFixture(t, weekDecision(""))
	fake := newHookRedis()
	f.h.locations = weather.NewUserLocations(fake.client(t), weather.NewLookup(&namedWeatherRepo{districts: allTownshipEntries()}, nil, 60))
	mustContain(t, f.say(t, "內湖"), "內湖區")
	fake.failDelPrefix = "loc2:"
	mustContain(t, f.say(t, "中正區"), "台北市", "基隆市")
	before := c.count()
	if reply := replyTextOf(t, f.say(t, "那明天呢")); c.count() != before+1 || seam.builds() != 0 || strings.Contains(reply, "內湖區") {
		t.Errorf("the last place could not be forgotten: must not analyze 內湖, classifier=%d builds=%d: %s", c.count()-before, seam.builds(), reply)
	}
}

// [F1215-74] 一次回好幾個地點後寫「上一輪是查天氣」標記：刪除資料剛好落在寫入當下 → 寫後再查補刪，標記不留
// （s1215c security-engineer R1-01；對照 replyForecast 的 TestForecastDoesNotRememberLocationAfterErasureRace）.
func TestManyPlacesTurnIsDroppedAfterErasureRace(t *testing.T) {
	for _, text := range []string{"中正區", "士林 內湖"} {
		t.Run(text, func(t *testing.T) {
			fake := newHookRedis()
			f := newPlacesFixtureWith(t, "", false, allTownshipEntries())
			lookup := weather.NewLookup(&namedWeatherRepo{districts: allTownshipEntries()}, nil, 60)
			f.h.locations = weather.NewUserLocations(fake.client(t), lookup)
			fake.beforeSet = func(key string) {
				if strings.HasPrefix(key, "wturn:") {
					markErased(t, f.h.erased, context.Background(), "U1")
				}
			}
			f.h.handleTextMessage(sentMinuteAgo(), "U1", text, "tok")
			mustContain(t, f.api.lastReply(t), "降雨機率")
			if fake.has("wturn:U1") {
				t.Errorf("%q: the mark written while the user erased their data must be deleted again", text)
			}
		})
	}
}

// [F1225-24] TestConditionFollowUpUsesLastPlace 剛查完天氣、沒講地點的冷熱追問沿用上次地點；隔一輪聊天或沒有單一上次地點就不猜.
func TestConditionFollowUpUsesLastPlace(t *testing.T) {
	seam := installWeekSeam(t, "一週分析回覆")
	f, c := weekFixture(t, weekDecision(""))
	mustContain(t, f.say(t, "內湖"), "內湖區")
	before := c.count()
	f.say(t, "明天會很冷嗎")
	if c.count() != before+1 || seam.builds() != 1 {
		t.Fatalf("classifier=%d builds=%d, want one classification and one analysis", c.count()-before, seam.builds())
	}
	if req := seam.lastReq(t); len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" || req.UserText != "明天會很冷嗎" {
		t.Errorf("request = %+v, want the last place 台北市 內湖區 and the original text", req)
	}
	f.say(t, "內湖")
	c.setRes(&intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}})
	f.say(t, "士林夜市好吃嗎")
	c.setRes(weekDecision(""))
	f.say(t, "明天會很冷嗎")
	if seam.builds() != 1 {
		t.Errorf("after a chat turn the last place must not be used: builds=%d", seam.builds())
	}
	mustContain(t, f.say(t, "取消"), "已取消") // [F1232-04]
	f.say(t, "中正區")                       // 台北、基隆兩筆：沒有單一上次地點
	if reply := f.say(t, "明天適合出門嗎"); seam.builds() != 1 || strings.Contains(reply, "內湖區") {
		t.Errorf("no single last place, must not guess 內湖: builds=%d reply=%s", seam.builds(), reply)
	}
}
