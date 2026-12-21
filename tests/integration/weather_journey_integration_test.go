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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
)

// journeyAI 假模型：意圖分類一律判不出來（none / low），問答固定回 journeyAnswer；記下每次收到的 Prompt.
type journeyAI struct {
	mu      sync.Mutex
	answer  string
	prompts []string
}

const journeyAnswer = "（問答的回答）"

func (a *journeyAI) Complete(_ context.Context, req *ai.Request) ai.Result {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prompts = append(a.prompts, req.Prompt)
	if req.Accept != nil && !req.Accept(a.answer) {
		return ai.Result{Errors: []string{"invalid"}}
	}
	return ai.Result{Text: a.answer, Provider: "groq", Model: "m1"}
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
}

func newWeatherJourney(t *testing.T) *weatherJourney {
	t.Helper()
	db := getTestDB(t)
	rdb := setupTestRedis(t)
	ctx := context.Background()

	repo := weatherstore.NewWeatherRepository(db)
	cst := time.FixedZone("CST", 8*3600)
	day := func(n int) string {
		return time.Now().In(cst).AddDate(0, 0, n).Format("2006-01-02") + "T06:00:00+08:00"
	}
	for _, p := range [][2]string{{"台北市", "士林區"}, {"台北市", "內湖區"}, {"台北市", "中正區"}, {"基隆市", "中正區"}} {
		f := &weatherstore.WeatherForecast{
			ID: p[0] + "_" + p[1], City: p[0], District: p[1],
			Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "30"}},
			// 明天、後天兩段同值：測試剛好跨過台灣午夜時，顯示端改挑後天那段，斷言照樣成立.
			NextDays: []weatherstore.ForecastElement{
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "70", StartTime: day(1)},
				{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "70", StartTime: day(2)},
			},
			CreateTime: time.Now().In(cst).Format("2006-01-02 15:04:05"),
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

// say 送一則文字訊息並等它的回覆（事件是背景處理的；一則一則等，標記與記憶的先後才跟真人一樣）；回傳回覆的文字.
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
					Text string `json:"text"`
				} `json:"messages"`
			}
			if err := json.Unmarshal([]byte(got[before]), &msg); err != nil {
				t.Fatalf("reply to %q is not JSON: %v", text, err)
			}
			var parts []string
			for _, m := range msg.Messages {
				parts = append(parts, m.Text)
			}
			return strings.Join(parts, "\n")
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("no reply to %q", text)
	return ""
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

// [F1215-60][F1215-66][F1215-70][F1215-75] 正式環境天氣事故的整條使用者路徑：真 MongoDB + 真 Redis + 正式接線的路由，
// 一個使用者照順序打字. 事故原句：單打「士林」「內湖」「士林區」收不到天氣；查過內湖後說「結果沒雨捏 天氣又好」，
// 問答回內湖的預報. 每一步斷言回覆內容與有沒有送意圖 AI；官方地名 NEVER 送外部地名服務.
func TestWeatherIncidentJourneyEndToEnd(t *testing.T) {
	j := newWeatherJourney(t)

	if reply, toAI := j.step(t, "那明天呢"); !toAI || strings.Contains(reply, "天氣預報") {
		t.Errorf("「那明天呢」 before any weather reply must go to the intent AI, got toAI=%v:\n%s", toAI, reply)
	}

	for _, s := range []struct{ text, district string }{{"士林", "士林區"}, {"內湖", "內湖區"}, {"士林區", "士林區"}} {
		reply, toAI := j.step(t, s.text)
		mustHave(t, s.text, reply, "台北市 "+s.district, "12小時降雨機率 : 30%", "明天天氣預報:\n12小時降雨機率 : 70%")
		if toAI {
			t.Errorf("bare place %q must be answered without the intent AI", s.text)
		}
	}

	reply, toAI := j.step(t, "那明天呢")
	mustHave(t, "那明天呢", reply, "台北市 士林區\n明天天氣預報:\n12小時降雨機率 : 70%", "帶傘")
	mustNotHave(t, "那明天呢", reply, "30%")
	if toAI {
		t.Error("「那明天呢」 right after a weather reply must not go to the intent AI")
	}

	reply, toAI = j.step(t, "那內湖呢")
	mustHave(t, "那內湖呢", reply, "台北市 內湖區")
	if toAI {
		t.Error("「那內湖呢」 right after a weather reply must not go to the intent AI")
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
		t.Error("「明天後天會下雨嗎」 asks about two days; must go to the intent AI, not the tomorrow card")
	}
	mustNotHave(t, "明天後天會下雨嗎", reply, "明天天氣預報")

	j.step(t, "內湖")
	reply, _ = j.step(t, "中正區")
	mustHave(t, "中正區", reply, "台北市 中正區", "基隆市 中正區")
	reply, toAI = j.step(t, "那明天呢")
	if !toAI {
		t.Error("after a reply with several places there is no single last place; 「那明天呢」 must go to the intent AI")
	}
	mustNotHave(t, "那明天呢 (after 中正區)", reply, "內湖", "明天天氣預報")

	if n := j.geocode.n.Load(); n != 0 {
		t.Errorf("official place names must never reach the external geocoder, got %d calls", n)
	}
}
