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
	entries := allTownshipEntries()
	f := newIntentFixture(t, "")
	byDistrict := make(map[string][]weatherstore.WeatherForecast)
	for _, e := range entries {
		byDistrict[e.District] = append(byDistrict[e.District], forecastOf(e.City, e.District))
	}
	repo := &namedWeatherRepo{byDistrict: byDistrict, districts: entries}
	lookup := weather.NewLookup(repo, nil, 60)
	locs := weather.NewUserLocations(nil, lookup)
	f.h = NewWebhookHandlerWithOptions(f.api.client, nil, lookup, f.alert, f.conv, bareGeo(), repo).
		WithAssistant(assistant.New(&assistant.Config{Completer: f.qa, Weather: locs}), locs).
		WithIntent(intent.New(rec))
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
