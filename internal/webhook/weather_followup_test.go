package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/intent"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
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
	entries := allTownshipEntries()
	f := newIntentFixture(t, "")
	// 明天、後天兩段同值：測試剛好跨過台灣午夜時，顯示端改挑後天那段，斷言照樣成立（挑哪天由 weather 套件的固定時鐘測試守）.
	cst := time.FixedZone("CST", 8*3600)
	tomorrow := time.Now().In(cst).AddDate(0, 0, 1).Format("2006-01-02") + "T06:00:00+08:00"
	dayAfter := time.Now().In(cst).AddDate(0, 0, 2).Format("2006-01-02") + "T06:00:00+08:00"
	byDistrict := make(map[string][]weatherstore.WeatherForecast)
	for _, e := range entries {
		fc := forecastOf(e.City, e.District)
		if withTomorrow {
			fc.NextDays = []weatherstore.ForecastElement{
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "70", StartTime: tomorrow},
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "70", StartTime: dayAfter},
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

// sendsToAI 說一句，回傳這句有沒有送意圖 AI 與回覆.
func sendsToAI(t *testing.T, f *intentFixture, rec *promptRecorder, text string) (toAI bool, reply string) {
	t.Helper()
	before := len(rec.prompts)
	reply = f.say(t, text)
	return len(rec.prompts) != before, reply
}

// [F1215-75] 決策 e27e61fb ③、fa58663a：剛查完天氣說「那明天呢」= 同一個地點問明天 → 不經 AI 回上次查詢地點明天的天氣
// （只有明天那段：明天 70%、依明天算的建議「帶傘」，不重複今天的 30%）；
// 「那士林明天呢」換地點. 聊了別的、沒查過天氣、「明天吃什麼」照舊送 AI；一次回了好幾個地點（中正區：台北、基隆）沒有單一地點 → 送 AI，
// NEVER 猜成更早查過的內湖.
func TestTomorrowFollowUpAfterWeather(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixtureWith(t, rec, true)
	if toAI, _ := sendsToAI(t, f, rec, "那明天呢"); !toAI {
		t.Error("no weather turn yet: 「那明天呢」 must go to the intent AI")
	}
	mustContain(t, f.say(t, "內湖"), "內湖區", "明天天氣預報", "70%")
	for _, text := range []string{"那明天呢", "那明天會下雨嗎", "明天要帶傘嗎"} {
		toAI, reply := sendsToAI(t, f, rec, text)
		mustContain(t, reply, "內湖區", "明天天氣預報", "70%", "帶傘")
		if strings.Contains(reply, "30%") {
			t.Errorf("%q asks about tomorrow only; today's numbers must not be repeated: %s", text, reply)
		}
		if toAI {
			t.Errorf("%q right after a weather reply must not go to the intent AI", text)
		}
	}
	mustContain(t, f.say(t, "那士林明天呢"), "士林區", "明天天氣預報")
	if toAI, reply := sendsToAI(t, f, rec, "明天後天會下雨嗎"); !toAI || strings.Contains(reply, "明天天氣預報") {
		t.Errorf("tomorrow and the day after is not a tomorrow-only follow-up; must go to the intent AI: %s", reply)
	}
	f.say(t, "士林夜市好吃嗎")
	if toAI, reply := sendsToAI(t, f, rec, "那明天呢"); !toAI || strings.Contains(reply, "天氣預報") {
		t.Errorf("after a chat turn 「那明天呢」 must go to the intent AI: %s", reply)
	}
	f.say(t, "內湖")
	if toAI, reply := sendsToAI(t, f, rec, "明天吃什麼"); !toAI || strings.Contains(reply, "天氣預報") {
		t.Errorf("「明天吃什麼」 is not a weather follow-up: %s", reply)
	}
	f.say(t, "內湖")
	mustContain(t, f.say(t, "中正區"), "台北市", "基隆市")
	if toAI, reply := sendsToAI(t, f, rec, "那明天呢"); !toAI || strings.Contains(reply, "內湖區") {
		t.Errorf("after a reply with several places there is no single last place; must not guess 內湖: %s", reply)
	}
}

// [F1215-75] 還沒有明天的預報（部署後第一次同步前）：「那明天呢」照回上次地點的天氣，最後附一行說明，不假裝那是明天.
func TestTomorrowFollowUpWithoutTomorrowData(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixtureWith(t, rec, false)
	f.say(t, "內湖")
	reply := f.say(t, "那明天呢")
	mustContain(t, reply, "內湖區", tomorrowPendingNote)
	if strings.Contains(reply, "明天天氣預報") {
		t.Errorf("no tomorrow data, no tomorrow section: %s", reply)
	}
	f.say(t, "內湖")
	if reply := f.say(t, "那士林呢"); strings.Contains(reply, tomorrowPendingNote) {
		t.Errorf("the note is only for questions about tomorrow: %s", reply)
	}
}

// [F1215-75] 一次回好幾個地點時，上次查詢的地點在 Redis 刪不掉 → 不記「上一輪是查天氣」：
// 接著的「那明天呢」交意圖 AI，NEVER 回成更早查過的內湖（標記記了，LastPlace 會從 Redis 讀回內湖）.
func TestManyPlacesForgetFailureLeavesNoFollowUp(t *testing.T) {
	rec := &promptRecorder{answer: answerJSON("none", "", "low")}
	f := newFollowUpFixtureWith(t, rec, true)
	fake := newHookRedis()
	f.h.locations = weather.NewUserLocations(fake.client(t), weather.NewLookup(&namedWeatherRepo{districts: allTownshipEntries()}, nil, 60))
	mustContain(t, f.say(t, "內湖"), "內湖區")
	fake.failDelPrefix = "loc2:"
	mustContain(t, f.say(t, "中正區"), "台北市", "基隆市")
	if toAI, reply := sendsToAI(t, f, rec, "那明天呢"); !toAI || strings.Contains(reply, "內湖區") {
		t.Errorf("the last place could not be forgotten: 「那明天呢」 must go to the intent AI, not 內湖: %s", reply)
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
