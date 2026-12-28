package integration

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/line"
	"chatbot-go/internal/models"
	"chatbot-go/internal/storage/database/alertsub"
	userstore "chatbot-go/internal/storage/database/user"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"chatbot-go/internal/webhook"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
)

// journeyAI 假模型：byText 有這句就回它，否則回 answer（意圖分類預設判不出來 none / low，問答固定回 journeyAnswer）；
// 記下每次收到的 Prompt.
type journeyAI struct {
	mu      sync.Mutex
	answer  string
	byText  map[string]string
	prompts []string
}

const journeyAnswer = "（問答的回答）"

func (a *journeyAI) Complete(_ context.Context, req *ai.Request) ai.Result {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prompts = append(a.prompts, req.Prompt)
	answer := a.answer
	// 意圖分類的 Prompt 把使用者原句當 JSON 字串放在這個標籤後面.
	if _, quoted, ok := strings.Cut(req.Prompt, "使用者訊息（JSON 字串）："); ok {
		var text string
		if json.NewDecoder(strings.NewReader(quoted)).Decode(&text) == nil && a.byText[text] != "" {
			answer = a.byText[text]
		}
	}
	if req.Accept != nil && !req.Accept(answer) {
		return ai.Result{Errors: []string{"invalid"}}
	}
	return ai.Result{Text: answer, Provider: "groq", Model: "m1"}
}

func (a *journeyAI) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts)
}

func (a *journeyAI) last() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.prompts) == 0 {
		return ""
	}
	return a.prompts[len(a.prompts)-1]
}

// countingGeocoder 外部地名服務的替身：只計數、不連網. 官方鄉鎮名 NEVER 該送到這裡.
type countingGeocoder struct{ n atomic.Int32 }

func (g *countingGeocoder) Geocode(context.Context, string) ([]geocoding.GeocodeResult, error) {
	g.n.Add(1)
	return nil, nil
}

// weatherJourney 照 internal/app/app.go 的接法：真 MongoDB 存預報、真 Redis 給天氣快取 / 對話狀態 / 地點記憶 /
// 「上一輪是查天氣」標記 / 問答歷史；只有模型、LINE 與外部地名服務是替身.
type weatherJourney struct {
	h       *webhook.WebhookHandler
	line    *editLine
	intent  *journeyAI
	qa      *journeyAI
	geocode *countingGeocoder
	// lastQuick 上一句回覆的快速回覆按鈕標籤.
	lastQuick []string
	// today 種子與假分類器共用的台灣今天；「明天」一律以它算（跨台灣午夜也一致）.
	today time.Time
}

// date 台灣今天起第 n 天（YYYY-MM-DD）.
func (j *weatherJourney) date(n int) string { return j.today.AddDate(0, 0, n).Format("2006-01-02") }

// label 台灣今天起第 n 天在回覆裡的寫法「M/D(X)」.
func (j *weatherJourney) label(n int) string {
	d := j.today.AddDate(0, 0, n)
	return fmt.Sprintf("%d/%d(%s)", int(d.Month()), d.Day(), []string{"日", "一", "二", "三", "四", "五", "六"}[d.Weekday()])
}

// journeyWeek [F1221-24] 今天起 7 天、每天 06-18 與 18-06 兩段的一週預報（照同步寫入的形）.
func journeyWeek(today time.Time, todayPoP, tomorrowPoP string) []weatherstore.ForecastElement {
	var out []weatherstore.ForecastElement
	for n := range 7 {
		pop := "40"
		switch n {
		case 0:
			pop = todayPoP
		case 1:
			pop = tomorrowPoP
		}
		morning := time.Date(today.Year(), today.Month(), today.Day()+n, 6, 0, 0, 0, today.Location())
		for _, start := range []time.Time{morning, morning.Add(12 * time.Hour)} {
			for _, e := range [][2]string{{"MinT", "17"}, {"MaxT", "22"}, {"PoP12h", pop}} {
				out = append(out, weatherstore.ForecastElement{
					ElementName: e[0], Description: e[0], Value: e[1],
					StartTime: start.Format(time.RFC3339), EndTime: start.Add(12 * time.Hour).Format(time.RFC3339),
				})
			}
		}
	}
	return out
}

// journeyWeatherQuery 意圖分類的 weather_query 回答；place 或 from 為空就不放該鍵.
func journeyWeatherQuery(t *testing.T, place, from, to string) string {
	t.Helper()
	args := map[string]string{}
	if place != "" {
		args["place"] = place
	}
	if from != "" {
		args[intent.ArgFrom], args[intent.ArgTo] = from, to
	}
	raw, err := json.Marshal(map[string]any{
		"intent": intent.WeatherQuery, "confidence": intent.ConfidenceHigh, "alt": "", "also_ask": false, "args": args,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newWeatherJourney(t *testing.T) *weatherJourney {
	t.Helper()
	db := getTestDB(t)
	rdb := setupTestRedis(t)
	ctx := context.Background()

	repo := weatherstore.NewWeatherRepository(db)
	cst := time.FixedZone("CST", 8*3600)
	today := time.Now().In(cst)
	day := func(n int) string {
		return today.AddDate(0, 0, n).Format("2006-01-02") + "T06:00:00+08:00"
	}
	// 大安區今天 80%、明天 10%（其餘今天 30%、明天 70%）：建議依今天算，問明天 NEVER 拿到今天的建議（F1215-77）.
	for _, p := range [][4]string{
		{"台北市", "士林區", "30", "70"},
		{"台北市", "內湖區", "30", "70"},
		{"台北市", "中正區", "30", "70"},
		{"基隆市", "中正區", "30", "70"},
		{"台北市", "大安區", "80", "10"},
	} {
		f := &weatherstore.WeatherForecast{
			ID: p[0] + "_" + p[1], City: p[0], District: p[1],
			Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: p[2]}},
			// 明天、後天兩段同值：測試剛好跨過台灣午夜時，顯示端改挑後天那段，斷言照樣成立.
			NextDays: []weatherstore.ForecastElement{
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: p[3], StartTime: day(1)},
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: p[3], StartTime: day(2)},
			},
			Week:       journeyWeek(today, p[2], p[3]),
			CreateTime: today.Format("2006-01-02 15:04:05"),
		}
		if err := repo.Upsert(ctx, f); err != nil {
			t.Fatalf("seed %v: %v", p, err)
		}
	}

	j := &weatherJourney{
		line:    &editLine{},
		intent:  &journeyAI{answer: `{"intent":"none","confidence":"low","alt":"","also_ask":false,"args":{}}`},
		qa:      &journeyAI{answer: journeyAnswer},
		geocode: &countingGeocoder{},
		today:   today,
	}
	tomorrow, dayAfter := j.date(1), j.date(2)
	j.intent.byText = map[string]string{
		"士林":       journeyWeatherQuery(t, "士林", "", ""),
		"內湖":       journeyWeatherQuery(t, "內湖", "", ""),
		"士林區":      journeyWeatherQuery(t, "士林區", "", ""),
		"大安":       journeyWeatherQuery(t, "大安", "", ""),
		"那明天呢":     journeyWeatherQuery(t, "", tomorrow, tomorrow),
		"那士林明天呢":   journeyWeatherQuery(t, "士林", tomorrow, tomorrow),
		"那大安明天呢":   journeyWeatherQuery(t, "大安", tomorrow, tomorrow),
		"明天後天會下雨嗎": journeyWeatherQuery(t, "", tomorrow, dayAfter),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/reply" {
			data, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))
			j.line.mu.Lock()
			j.line.replies = append(j.line.replies, string(data))
			j.line.mu.Unlock()
		}
		_ = json.NewEncoder(w).Encode(map[string]string{})
	}))
	t.Cleanup(srv.Close)
	lc := line.NewClient(&line.Config{Token: "t", ReplyURL: srv.URL + "/reply", LoadingURL: srv.URL + "/loading", ContentURL: srv.URL + "/content"}, nil)

	lookup := weather.NewLookup(repo, rdb, 60)
	locations := weather.NewUserLocations(rdb, lookup)
	helper := assistant.New(&assistant.Config{Completer: j.qa, Weather: locations, History: assistant.NewRedisHistory(rdb)})
	j.h = webhook.NewWebhookHandlerWithOptions(
		lc, userstore.NewUserRepository(db), lookup, alertsub.NewAlertSubRepository(db), conversation.NewManager(rdb), j.geocode, repo,
	).WithAdvisor(weather.NewAdvisor()).
		WithAssistant(helper, locations).WithIntent(intent.New(j.intent))
	return j
}

// say 送一則文字訊息並等它的回覆（事件是背景處理的；一則一則等，標記與記憶的先後才跟真人一樣）；回傳回覆的文字，
// 快速回覆按鈕記在 j.lastQuick. 一則訊息只能有一則回覆（LINE 的 reply token 只能用一次）：收到後再等 extraReplyWait，多一則就失敗.
func (j *weatherJourney) say(t *testing.T, text string) string {
	t.Helper()
	before := len(j.line.snapshot())
	body, err := json.Marshal(models.EventWrapper{Destination: "x", Events: []models.Event{{
		Type: "message", ReplyToken: "tok", Timestamp: time.Now().UnixMilli(),
		Source:  models.Source{Type: "user", UserID: "Ujourney"},
		Message: models.Message{ID: "1", Type: "text", Text: text},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/webhooks", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if err := j.h.HandleWebhook(echo.New().NewContext(req, rec)); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("HandleWebhook: code=%d err=%v", rec.Code, err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if got := j.line.snapshot(); len(got) > before {
			var msg struct {
				Messages []struct {
					Text       string `json:"text"`
					QuickReply struct {
						Items []struct {
							Action struct {
								Label string `json:"label"`
							} `json:"action"`
						} `json:"items"`
					} `json:"quickReply"`
				} `json:"messages"`
			}
			if err := json.Unmarshal([]byte(got[before]), &msg); err != nil {
				t.Fatalf("reply to %q is not JSON: %v", text, err)
			}
			var parts []string
			j.lastQuick = nil
			for _, m := range msg.Messages {
				parts = append(parts, m.Text)
				for _, it := range m.QuickReply.Items {
					j.lastQuick = append(j.lastQuick, it.Action.Label)
				}
			}
			time.Sleep(extraReplyWait)
			if n := len(j.line.snapshot()) - before; n != 1 {
				t.Errorf("%q got %d replies; one message gets exactly one reply", text, n)
			}
			return strings.Join(parts, "\n")
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("no reply to %q", text)
	return ""
}

// extraReplyWait 收到一句的回覆後再等多久，確認沒有第二則.
const extraReplyWait = 150 * time.Millisecond

// weatherButtons 天氣卡下方固定的三顆快速回覆按鈕（webhook weatherQuickReplies）.
var weatherButtons = []string{"傳送我的位置", "開啟天氣特報", "使用說明"}

// mustHaveWeatherButtons 上一句的回覆是天氣卡：三顆快速回覆按鈕都在.
func (j *weatherJourney) mustHaveWeatherButtons(t *testing.T, text string) {
	t.Helper()
	for _, b := range weatherButtons {
		if !slices.Contains(j.lastQuick, b) {
			t.Errorf("%q: weather reply misses the %q button, got %v", text, b, j.lastQuick)
		}
	}
}

// step 說一句，回傳回覆與這句有沒有送意圖 AI.
func (j *weatherJourney) step(t *testing.T, text string) (reply string, toAI bool) {
	t.Helper()
	before := j.intent.calls()
	reply = j.say(t, text)
	return reply, j.intent.calls() != before
}

func mustHave(t *testing.T, text, reply string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(reply, w) {
			t.Errorf("%q: reply misses %q:\n%s", text, w, reply)
		}
	}
}

func mustNotHave(t *testing.T, text, reply string, bans ...string) {
	t.Helper()
	for _, b := range bans {
		if strings.Contains(reply, b) {
			t.Errorf("%q: reply must not contain %q:\n%s", text, b, reply)
		}
	}
}

// [F1215-60][F1215-66][F1215-70][F1215-75][F1215-77] 正式環境天氣事故的整條使用者路徑：真 MongoDB + 真 Redis + 正式接線的路由，
// 一個使用者照順序打字. 事故原句：單打「士林」「內湖」「士林區」收不到天氣；查過內湖後說「結果沒雨捏 天氣又好」，
// 問答回內湖的預報. 每一步斷言回覆內容與有沒有送意圖 AI；官方地名 NEVER 送外部地名服務.
// [F1221-24] 今天卡只講今天；明天以後一律經分類器帶日期範圍走一週分析（沒接 AI 摘要，回覆是程式摘要）.
func TestWeatherIncidentJourneyEndToEnd(t *testing.T) {
	j := newWeatherJourney(t)

	// tomorrowOf 某地點「只問明天」的一週回覆開頭：地點、範圍標題、明天那一行.
	tomorrowOf := func(district, pop string) string {
		return "台北市 " + district + "\n" + j.label(1) + "天氣:\n" + j.label(1) + " 17-22°C 降雨" + pop + "%"
	}

	if reply, toAI := j.step(t, "那明天呢"); !toAI || strings.Contains(reply, "天氣預報") || strings.Contains(reply, "天氣:") {
		t.Errorf("「那明天呢」 before any weather reply must go to the intent AI, got toAI=%v:\n%s", toAI, reply)
	}
	cancelled, _ := j.step(t, "取消") // [F1232-04] 不回答「想看哪裡」
	mustHave(t, "取消", cancelled, "已取消")

	for _, s := range []struct{ text, district string }{{"士林", "士林區"}, {"內湖", "內湖區"}, {"士林區", "士林區"}} {
		reply, toAI := j.step(t, s.text)
		mustHave(t, s.text, reply, "台北市 "+s.district, "12小時降雨機率 : 30%")
		mustNotHave(t, s.text, reply, "明天天氣預報", "70%")
		j.mustHaveWeatherButtons(t, s.text)
		if toAI {
			t.Errorf("bare place %q must be answered without the intent AI", s.text)
		}
	}

	reply, toAI := j.step(t, "那明天呢")
	mustHave(t, "那明天呢", reply, tomorrowOf("士林區", "70"))
	mustNotHave(t, "那明天呢", reply, "30%", "明天天氣預報:")
	j.mustHaveWeatherButtons(t, "那明天呢")
	if !toAI {
		t.Error("「那明天呢」 asks about another day; must go to the intent AI")
	}

	reply, toAI = j.step(t, "那內湖呢")
	mustHave(t, "那內湖呢", reply, "台北市 內湖區")
	j.mustHaveWeatherButtons(t, "那內湖呢")
	if toAI {
		t.Error("「那內湖呢」 right after a weather reply must not go to the intent AI")
	}

	// [F1215-77] 換地點又問明天 = 那個地點的明天分析（與「那明天呢」同一套）.
	reply, toAI = j.step(t, "那士林明天呢")
	mustHave(t, "那士林明天呢", reply, tomorrowOf("士林區", "70"))
	mustNotHave(t, "那士林明天呢", reply, "30%", "明天天氣預報:")
	j.mustHaveWeatherButtons(t, "那士林明天呢")
	if !toAI {
		t.Error("「那士林明天呢」 asks about another day; must go to the intent AI")
	}
	// 換地點問明天也記住新地點：接著「那明天呢」是士林，不是前一個內湖.
	reply, toAI = j.step(t, "那明天呢")
	mustHave(t, "那明天呢 (after 那士林明天呢)", reply, tomorrowOf("士林區", "70"))
	mustNotHave(t, "那明天呢 (after 那士林明天呢)", reply, "內湖", "明天天氣預報:")
	if !toAI {
		t.Error("「那明天呢」 right after 「那士林明天呢」 must go to the intent AI")
	}

	qaBefore := j.qa.calls()
	reply, toAI = j.step(t, "結果沒雨捏 天氣又好")
	if !toAI || j.qa.calls() == qaBefore || !strings.Contains(reply, journeyAnswer) {
		t.Fatalf("「結果沒雨捏 天氣又好」 must be answered by Q&A, toAI=%v:\n%s", toAI, reply)
	}
	mustNotHave(t, "結果沒雨捏 天氣又好 (Q&A prompt)", j.qa.last(), "內湖", "士林", "降雨機率")

	reply, _ = j.step(t, "內湖")
	mustHave(t, "內湖", reply, "台北市 內湖區")
	reply, toAI = j.step(t, "明天後天會下雨嗎")
	if !toAI {
		t.Error("「明天後天會下雨嗎」 asks about two days; must go to the intent AI")
	}
	mustHave(t, "明天後天會下雨嗎", reply, "台北市 內湖區\n"+j.label(1)+"~"+j.label(2)+"天氣:\n"+
		j.label(1)+" 17-22°C 降雨70%\n"+j.label(2)+" 17-22°C 降雨40%")
	mustNotHave(t, "明天後天會下雨嗎", reply, "明天天氣預報")

	j.step(t, "內湖")
	reply, _ = j.step(t, "中正區")
	mustHave(t, "中正區", reply, "台北市 中正區", "基隆市 中正區")
	reply, toAI = j.step(t, "那明天呢")
	if !toAI {
		t.Error("after a reply with several places there is no single last place; 「那明天呢」 must go to the intent AI")
	}
	mustNotHave(t, "那明天呢 (after 中正區)", reply, "內湖", "明天天氣預報")
	cancelled, _ = j.step(t, "取消") // [F1232-04]
	mustHave(t, "取消", cancelled, "已取消")

	// [F1215-77] 大安今天 80%、明天 10%：單打「大安」的帶傘建議依今天算、卡上沒有明天段；
	// 接著問明天（兩種問法）都是明天那一行 10%、沒有帶傘建議.
	reply, _ = j.step(t, "大安")
	mustHave(t, "大安", reply, "建議：降雨機率偏高")
	mustNotHave(t, "大安", reply, "明天天氣預報")
	for _, text := range []string{"那大安明天呢", "那明天呢"} {
		reply, toAI = j.step(t, text)
		mustHave(t, text, reply, tomorrowOf("大安區", "10"))
		mustNotHave(t, text, reply, "帶傘", "80%", "明天天氣預報:")
		if !toAI {
			t.Errorf("%q asks about another day; must go to the intent AI", text)
		}
	}

	if n := j.geocode.n.Load(); n != 0 {
		t.Errorf("official place names must never reach the external geocoder, got %d calls", n)
	}
}
