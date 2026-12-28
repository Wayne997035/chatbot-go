package webhook

import (
	"chatbot-go/internal/ai"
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
)

// weekSeam [F1221-06] 換掉 weekDateRange 與 buildWeekReply 的假接縫：記下每次收到的請求、completer、ctx，回固定訊息.
// weekDateRange 只認 args 裡的 from / to（B、C 的實作不在 D 的分支）.
type weekSeam struct {
	mu         sync.Mutex
	reqs       []weather.WeekRequest
	completers []weather.WeekCompleter
	deadlines  []time.Time
	hasDead    []bool
	msgs       []string
	onBuild    func(ctx context.Context, c weather.WeekCompleter)
}

func installWeekSeam(t *testing.T, msgs ...string) *weekSeam {
	t.Helper()
	s := &weekSeam{msgs: msgs}
	prevRange, prevBuild := weekDateRange, buildWeekReply
	weekDateRange = func(args map[string]string) (from, to string, ok bool) {
		return args["from"], args["to"], args["from"] != "" && args["to"] != ""
	}
	buildWeekReply = func(ctx context.Context, c weather.WeekCompleter, req *weather.WeekRequest) []string {
		s.mu.Lock()
		s.reqs = append(s.reqs, *req)
		s.completers = append(s.completers, c)
		d, ok := ctx.Deadline()
		s.deadlines = append(s.deadlines, d)
		s.hasDead = append(s.hasDead, ok)
		hook := s.onBuild
		s.mu.Unlock()
		if hook != nil {
			hook(ctx, c)
		}
		return s.msgs
	}
	t.Cleanup(func() { weekDateRange, buildWeekReply = prevRange, prevBuild })
	return s
}

func (s *weekSeam) builds() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

func (s *weekSeam) lastReq(t *testing.T) weather.WeekRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) == 0 {
		t.Fatal("buildWeekReply was never called")
	}
	return s.reqs[len(s.reqs)-1]
}

// weekDecision 帶日期範圍的 weather_query；place 為空 = 沒有 place 鍵.
func weekDecision(place string) *intent.Decision {
	args := map[string]string{"from": "2026-12-22", "to": "2026-12-28"}
	if place != "" {
		args["place"] = place
	}
	return &intent.Decision{Intent: intent.WeatherQuery, Args: args, Confidence: intent.ConfidenceHigh}
}

// weekFixture 全台官方清單、每筆預報有明天時段、意圖分類換成假分類器（直接回 Decision，含 from/to）.
func weekFixture(t *testing.T, res *intent.Decision) (*intentFixture, *aiT2Classifier) {
	t.Helper()
	f := newFollowUpFixtureWith(t, &promptRecorder{answer: answerJSON("none", "", "low")}, true)
	c := &aiT2Classifier{res: *res}
	f.h = f.h.WithIntent(c)
	return f, c
}

func (c *aiT2Classifier) setRes(res *intent.Decision) {
	c.mu.Lock()
	c.res = *res
	c.mu.Unlock()
}

type weekReplyMsg struct {
	Text   string
	Labels []string
}

// weekReplyMsgs 最後一次 Reply 的每則訊息文字與快速按鈕（標籤=送出字）.
func weekReplyMsgs(t *testing.T, f *intentFixture) []weekReplyMsg {
	t.Helper()
	var payload struct {
		Messages []struct {
			Text       string `json:"text"`
			QuickReply struct {
				Items []struct {
					Action struct{ Label, Text string } `json:"action"`
				} `json:"items"`
			} `json:"quickReply"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(f.api.lastReply(t)), &payload); err != nil {
		t.Fatal(err)
	}
	var out []weekReplyMsg
	for _, m := range payload.Messages {
		wm := weekReplyMsg{Text: m.Text}
		for _, it := range m.QuickReply.Items {
			wm.Labels = append(wm.Labels, it.Action.Label+"="+it.Action.Text)
		}
		out = append(out, wm)
	}
	return out
}

// [F1221-06] 帶日期範圍的 weather_query 走一週分析：請求內容、回覆、按鈕、記地點；沒帶日期照舊回天氣卡；信心不足不進一週.
func TestWeekAnalysisRoute(t *testing.T) {
	t.Run("single place with range", func(t *testing.T) {
		seam := installWeekSeam(t, "第一則", "第二則")
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.say(t, "內湖這週天氣怎麼樣")
		if seam.builds() != 1 {
			t.Fatalf("buildWeekReply calls = %d, want 1", seam.builds())
		}
		req := seam.lastReq(t)
		if len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" || req.Places[0].Forecast == nil {
			t.Errorf("places = %+v, want one 台北市 內湖區 with a forecast", req.Places)
		}
		if req.From != "2026-12-22" || req.To != "2026-12-28" || req.UserText != "內湖這週天氣怎麼樣" || req.Now.IsZero() {
			t.Errorf("request = %+v", req)
		}
		msgs := weekReplyMsgs(t, f)
		if len(msgs) != 2 || msgs[0].Text != "第一則" || msgs[1].Text != "第二則" {
			t.Fatalf("messages = %+v, want the two fake texts", msgs)
		}
		if len(msgs[0].Labels) != 0 {
			t.Errorf("only the last message carries quick replies, first has %v", msgs[0].Labels)
		}
		if !hasLabel(msgs[1].Labels, "查台北市內湖區天氣") || !strings.Contains(strings.Join(msgs[1].Labels, "|"), "=台北市內湖區") {
			t.Errorf("last message buttons = %v, want 查台北市內湖區天氣 sending 台北市內湖區", msgs[1].Labels)
		}
		if f.api.loading != 1 {
			t.Errorf("loading animation calls = %d, want 1", f.api.loading)
		}
		if city, district, ok := f.h.locations.LastPlace(context.Background(), "U1"); !ok || city != "台北市" || district != "內湖區" {
			t.Errorf("last place = %s %s %v, want 台北市 內湖區", city, district, ok)
		}
	})
	t.Run("without range keeps the weather card", func(t *testing.T) {
		seam := installWeekSeam(t, "不該出現")
		f, _ := weekFixture(t, &intent.Decision{
			Intent: intent.WeatherQuery, Args: map[string]string{"place": "內湖"}, Confidence: intent.ConfidenceHigh,
		})
		reply := f.say(t, "內湖天氣怎麼樣")
		if seam.builds() != 0 {
			t.Errorf("no date range: buildWeekReply calls = %d, want 0", seam.builds())
		}
		mustContain(t, reply, "內湖區", "降雨機率")
	})
	t.Run("low confidence does not route", func(t *testing.T) {
		seam := installWeekSeam(t, "不該出現")
		res := weekDecision("內湖")
		res.Confidence = intent.ConfidenceLow
		f, _ := weekFixture(t, res)
		f.say(t, "內湖這週天氣怎麼樣")
		if seam.builds() != 0 {
			t.Errorf("low confidence: buildWeekReply calls = %d, want 0", seam.builds())
		}
	})
	t.Run("unknown place declines to the assistant", func(t *testing.T) {
		seam := installWeekSeam(t, "不該出現")
		f, _ := weekFixture(t, weekDecision("火星"))
		f.say(t, "火星這週天氣怎麼樣")
		if seam.builds() != 0 {
			t.Errorf("unknown place: buildWeekReply calls = %d, want 0", seam.builds())
		}
	})
	t.Run("empty reply declines", func(t *testing.T) {
		seam := installWeekSeam(t)
		f, _ := weekFixture(t, weekDecision("內湖"))
		reply := f.say(t, "內湖這週天氣怎麼樣")
		if seam.builds() != 1 || !strings.Contains(reply, assistantAnswer) {
			t.Errorf("empty build result must fall to the assistant: builds=%d reply=%s", seam.builds(), reply)
		}
	})
	t.Run("lookup error", func(t *testing.T) {
		seam := installWeekSeam(t, "不該出現")
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.h.weatherLookup = weather.NewLookup(&failingCityRepo{err: errors.New("mongo down")}, nil, 60)
		reply := f.say(t, "內湖這週天氣怎麼樣")
		mustContain(t, reply, "查詢天氣資料時發生錯誤")
		if seam.builds() != 0 {
			t.Errorf("lookup error: buildWeekReply calls = %d, want 0", seam.builds())
		}
	})
	t.Run("place without forecast is still passed", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.h.weatherLookup = weather.NewLookup(&failingCityRepo{}, nil, 60)
		f.say(t, "內湖這週天氣怎麼樣")
		req := seam.lastReq(t)
		if len(req.Places) != 1 || req.Places[0].Forecast != nil {
			t.Errorf("places = %+v, want one place with nil forecast", req.Places)
		}
	})
}

// [F1221-06][J9] 沒有 place 鍵：只有上一輪剛回天氣且有上次地點才用上次地點；否則交問答.
func TestWeekRouteLastPlaceOnlyAfterWeather(t *testing.T) {
	t.Run("after weather uses last place", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, c := weekFixture(t, weekDecision(""))
		mustContain(t, f.say(t, "內湖"), "內湖區") // 單打地名：不經分類
		f.say(t, "那明天呢")
		if seam.builds() != 1 {
			t.Fatalf("buildWeekReply calls = %d, want 1", seam.builds())
		}
		if req := seam.lastReq(t); len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" {
			t.Errorf("places = %+v, want the last place 台北市 內湖區", req.Places)
		}
		if len(c.hints) == 0 || !c.hints[len(c.hints)-1].AfterWeather {
			t.Errorf("classifier hints = %+v, want AfterWeather", c.hints)
		}
	})
	t.Run("a place named in the text beats the last place", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("")) // AI 漏了 place
		mustContain(t, f.say(t, "士林"), "士林區")
		f.say(t, "那內湖明天呢")
		if req := seam.lastReq(t); len(req.Places) != 1 || req.Places[0].Label != "台北市 內湖區" {
			t.Errorf("places = %+v, want 台北市 內湖區 named in the text", req.Places)
		}
	})
	t.Run("last place exists but previous turn was not weather", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, c := weekFixture(t, &intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}})
		f.say(t, "內湖")
		f.say(t, "士林夜市好吃嗎") // 聊別的：取走「上一輪是天氣」標記，上次地點還在
		c.setRes(weekDecision(""))
		reply := f.say(t, "那明天呢")
		if seam.builds() != 0 {
			t.Errorf("buildWeekReply calls = %d, want 0 (the last place is only used right after weather)", seam.builds())
		}
		if !strings.Contains(reply, assistantAnswer) {
			t.Errorf("must fall to the assistant: %s", reply)
		}
	})
	t.Run("after weather but nothing remembered", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision(""))
		f.say(t, "中正區") // 同名多處：沒有單一上次地點
		f.say(t, "那明天呢")
		if seam.builds() != 0 {
			t.Errorf("buildWeekReply calls = %d, want 0 (no single last place)", seam.builds())
		}
	})
}

// failNilDistrictRepo 指定的行政區查無預報，其餘照內嵌的 repo.
type failNilDistrictRepo struct {
	weatherstore.WeatherRepository
	district string
}

func (r *failNilDistrictRepo) FindByDistrictAndCity(ctx context.Context, district, city string) (*weatherstore.WeatherForecast, error) {
	if district == r.district {
		return nil, nil
	}
	return r.WeatherRepository.FindByDistrictAndCity(ctx, district, city)
}

// [F1221-06] 一次最多 5 個地點（含查無預報的）；超過附提示；只有最後一則掛按鈕.
func TestWeekRouteManyPlaces(t *testing.T) {
	const six = "士林 內湖 大安 信義 松山 中山"
	t.Run("six places capped to five with note", func(t *testing.T) {
		seam := installWeekSeam(t, "第一則", "第二則")
		f, _ := weekFixture(t, weekDecision(six))
		f.say(t, six+"這週天氣")
		req := seam.lastReq(t)
		if len(req.Places) != 5 {
			t.Fatalf("places = %d, want 5: %+v", len(req.Places), req.Places)
		}
		msgs := weekReplyMsgs(t, f)
		if last := msgs[len(msgs)-1]; !strings.Contains(last.Text, "一次最多查 5 個地點") || strings.Contains(msgs[0].Text, "一次最多查") {
			t.Errorf("only the last message carries the note: %+v", msgs)
		}
		for _, d := range []string{"士林區", "內湖區", "大安區", "信義區", "松山區"} {
			if !hasLabel(msgs[len(msgs)-1].Labels, "查台北市"+d+"天氣") {
				t.Errorf("last message must carry a button for %s: %v", d, msgs[len(msgs)-1].Labels)
			}
		}
	})
	t.Run("six places first without forecast", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision(six))
		named, ok := f.h.weatherRepo.(*namedWeatherRepo)
		if !ok {
			t.Fatalf("fixture repo is %T", f.h.weatherRepo)
		}
		f.h.weatherLookup = weather.NewLookup(&failNilDistrictRepo{WeatherRepository: named, district: "士林區"}, nil, 60)
		f.say(t, six+"這週天氣")
		req := seam.lastReq(t)
		if len(req.Places) != 5 || req.Places[0].Forecast != nil {
			t.Fatalf("want exactly 5 places with the first (士林) having nil forecast: %+v", req.Places)
		}
		for _, p := range req.Places[1:] {
			if p.Forecast == nil {
				t.Errorf("%s should have a forecast", p.Label)
			}
		}
		msgs := weekReplyMsgs(t, f)
		mustContain(t, msgs[len(msgs)-1].Text, "一次最多查 5 個地點")
	})
	t.Run("the AI names only one of two places", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("士林"))
		f.say(t, "士林跟內湖接下來天氣怎樣")
		req := seam.lastReq(t)
		if len(req.Places) != 2 || req.Places[0].Label != "台北市 士林區" || req.Places[1].Label != "台北市 內湖區" {
			t.Errorf("places = %+v, want both 士林區 and 內湖區", req.Places)
		}
	})
	t.Run("two places have no note and no last place", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("士林 內湖"))
		f.say(t, "士林 內湖這週天氣")
		if req := seam.lastReq(t); len(req.Places) != 2 {
			t.Fatalf("places = %+v, want 2", req.Places)
		}
		msgs := weekReplyMsgs(t, f)
		if strings.Contains(msgs[0].Text, "一次最多查") {
			t.Errorf("no truncation, no note: %s", msgs[0].Text)
		}
		if _, _, ok := f.h.locations.LastPlace(context.Background(), "U1"); ok {
			t.Error("several places leave no single last place")
		}
	})
}

// [F1221-06][F24-64] 刪除資料與寫入地點交錯：回覆照送，地點與「上一輪是查天氣」標記不留.
func TestWeekRouteErasureRace(t *testing.T) {
	setup := func(t *testing.T) (*intentFixture, *hookRedis) {
		t.Helper()
		installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("內湖"))
		fake := newHookRedis()
		f.h.locations = weather.NewUserLocations(fake.client(t), weather.NewLookup(&namedWeatherRepo{districts: allTownshipEntries()}, nil, 60))
		return f, fake
	}
	t.Run("erased before the write", func(t *testing.T) {
		f, fake := setup(t)
		markErased(t, f.h.erased, context.Background(), "U1")
		f.h.handleTextMessage(sentMinuteAgo(), "U1", "內湖這週天氣怎麼樣", "tok")
		if msgs := weekReplyMsgs(t, f); len(msgs) == 0 || msgs[0].Text != "ok" {
			t.Errorf("the analysis is public data and must still be replied: %+v", msgs)
		}
		if n := fake.setCount["loc2:"]; n != 0 {
			t.Errorf("loc2 writes = %d, want 0 after erasure", n)
		}
	})
	t.Run("erased between check and write", func(t *testing.T) {
		f, fake := setup(t)
		fake.beforeSet = func(key string) {
			if strings.HasPrefix(key, "loc2:") {
				markErased(t, f.h.erased, context.Background(), "U1")
			}
		}
		f.h.handleTextMessage(sentMinuteAgo(), "U1", "內湖這週天氣怎麼樣", "tok")
		if msgs := weekReplyMsgs(t, f); len(msgs) == 0 || msgs[0].Text != "ok" {
			t.Errorf("reply must still be sent: %+v", msgs)
		}
		if fake.has("loc2:U1") || fake.has("wturn:U1") {
			t.Error("place and weather-turn mark written during erasure must be deleted again")
		}
	})
	t.Run("no erasure keeps the place", func(t *testing.T) {
		f, fake := setup(t)
		f.h.handleTextMessage(sentMinuteAgo(), "U1", "內湖這週天氣怎麼樣", "tok")
		if !fake.has("loc2:U1") || !fake.has("wturn:U1") {
			t.Error("without erasure the place and the weather-turn mark are remembered")
		}
	})
}

// fakeWeekInner 計次的假一週 AI.
type fakeWeekInner struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeWeekInner) CompleteJSON(_ context.Context, _, _ string, _ func(string) bool) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return "{}", true
}

func (f *fakeWeekInner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// [F1221-06] 額度在 completer 被呼叫時才扣；超額不呼叫內層；沒呼叫 AI 的回覆不扣額度；AI 停用傳 nil.
func TestWeekRouteQuota(t *testing.T) {
	t.Run("budget exhausted never reaches the inner AI", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		inner := &fakeWeekInner{}
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.h.WithWeekAnalysis(inner).WithLimits(&DailyLimits{Question: 1})
		if !f.h.withinDailyLimit(context.Background(), "qa:count", "U1", 1) {
			t.Fatal("first use must be within the limit")
		}
		var okGot bool
		seam.onBuild = func(ctx context.Context, c weather.WeekCompleter) { _, okGot = c.CompleteJSON(ctx, "s", "p", nil) }
		f.say(t, "內湖這週天氣怎麼樣")
		if inner.count() != 0 || okGot {
			t.Errorf("exhausted budget: inner calls = %d ok = %v, want 0 / false", inner.count(), okGot)
		}
	})
	t.Run("call is charged once per CompleteJSON", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		inner := &fakeWeekInner{}
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.h.WithWeekAnalysis(inner).WithLimits(&DailyLimits{Question: 1})
		var oks []bool
		seam.onBuild = func(ctx context.Context, c weather.WeekCompleter) {
			for range 2 {
				_, ok := c.CompleteJSON(ctx, "s", "p", nil)
				oks = append(oks, ok)
			}
		}
		f.say(t, "內湖這週天氣怎麼樣")
		if inner.count() != 1 || len(oks) != 2 || !oks[0] || oks[1] {
			t.Errorf("limit 1: inner calls = %d oks = %v, want 1 and [true false]", inner.count(), oks)
		}
	})
	t.Run("not calling the AI does not charge", func(t *testing.T) {
		installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.h.WithWeekAnalysis(&fakeWeekInner{}).WithLimits(&DailyLimits{Question: 1})
		f.say(t, "內湖這週天氣怎麼樣")
		if !f.h.withinDailyLimit(context.Background(), "qa:count", "U1", 1) {
			t.Error("the route itself must not consume the daily question budget")
		}
	})
	t.Run("AI disabled passes a nil completer", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.say(t, "內湖這週天氣怎麼樣")
		if len(seam.completers) != 1 || seam.completers[0] != nil {
			t.Errorf("completers = %v, want a single nil", seam.completers)
		}
	})
}

// [F1221-06] 分析逾時只套在 buildWeekReply 的子 ctx；回覆與寫入仍用原 ctx.
func TestWeekRouteDeadline(t *testing.T) {
	t.Run("has a deadline within 40s", func(t *testing.T) {
		seam := installWeekSeam(t, "ok")
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.say(t, "內湖這週天氣怎麼樣")
		if len(seam.hasDead) != 1 || !seam.hasDead[0] {
			t.Fatalf("buildWeekReply ctx must carry a deadline: %v", seam.hasDead)
		}
		if d := time.Until(seam.deadlines[0]); d > 40*time.Second || d <= 0 {
			t.Errorf("deadline in %v, want within (0, 40s]", d)
		}
	})
	t.Run("reply still sent after the analysis timed out", func(t *testing.T) {
		seam := installWeekSeam(t, "逾時後的回覆")
		prev := weekAnalysisTimeout
		weekAnalysisTimeout = 50 * time.Millisecond
		t.Cleanup(func() { weekAnalysisTimeout = prev })
		var expired bool
		seam.onBuild = func(ctx context.Context, _ weather.WeekCompleter) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second): // 沒有時限的 ctx 永遠不會結束：2 秒後放行，讓斷言紅而不是卡住
			}
			expired = errors.Is(ctx.Err(), context.DeadlineExceeded)
		}
		f, _ := weekFixture(t, weekDecision("內湖"))
		f.say(t, "內湖這週天氣怎麼樣")
		if !expired {
			t.Error("the derived context must expire")
		}
		if msgs := weekReplyMsgs(t, f); len(msgs) != 1 || msgs[0].Text != "逾時後的回覆" {
			t.Errorf("the reply must still be sent with the original ctx: %+v", msgs)
		}
	})
}

// fakeWeekRouter 記下收到的 ai.Request 的假路由器.
type fakeWeekRouter struct {
	req ai.Request
	res ai.Result
}

func (r *fakeWeekRouter) Complete(_ context.Context, req *ai.Request) ai.Result {
	r.req = *req
	return r.res
}

// [F1221-06] 轉接器：要求 JSON、Final、Accept 原樣傳入、System/Prompt 原樣；空字串回答 = 不可用.
func TestRouterWeekCompleter(t *testing.T) {
	r := &fakeWeekRouter{res: ai.Result{Text: `{"places":[]}`}}
	c := NewRouterWeekCompleter(r)
	accepted := false
	text, ok := c.CompleteJSON(context.Background(), "sys", "prm", func(s string) bool { accepted = s == "x"; return accepted })
	if !ok || text != `{"places":[]}` {
		t.Fatalf("got %q %v", text, ok)
	}
	if !r.req.JSON || !r.req.Final || r.req.System != "sys" || r.req.Prompt != "prm" {
		t.Errorf("request = %+v, want JSON+Final with system/prompt passed through", r.req)
	}
	if r.req.Accept == nil || !r.req.Accept("x") || !accepted {
		t.Error("Accept must be the function passed in")
	}
	r.res = ai.Result{}
	if text, ok = c.CompleteJSON(context.Background(), "s", "p", nil); ok || text != "" {
		t.Errorf("empty answer = %q %v, want unavailable", text, ok)
	}
}

// 快取裡是部署前的舊預報（沒有一週資料），資料庫已經補抓好.
func TestWeekRouteReadsPastStaleCache(t *testing.T) {
	seam := installWeekSeam(t, "ok")
	f, _ := weekFixture(t, weekDecision("內湖"))
	named, ok := f.h.weatherRepo.(*namedWeatherRepo)
	if !ok {
		t.Fatalf("fixture repo is %T", f.h.weatherRepo)
	}
	f.say(t, "內湖這週天氣怎麼樣") // 沒有一週資料的預報進快取
	if req := seam.lastReq(t); len(req.Places) != 1 || req.Places[0].Forecast == nil || len(req.Places[0].Forecast.Week) != 0 {
		t.Fatalf("places = %+v, want one forecast without weekly data", req.Places)
	}
	named.byDistrict["內湖區"][0].Week = []weatherstore.ForecastElement{{ElementName: "MaxT", Value: "20"}}
	f.say(t, "內湖這週天氣怎麼樣")
	if req := seam.lastReq(t); req.Places[0].Forecast == nil || len(req.Places[0].Forecast.Week) != 1 {
		t.Errorf("forecast = %+v, want the weekly data now in the database", req.Places[0].Forecast)
	}
}
