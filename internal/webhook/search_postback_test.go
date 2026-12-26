package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/line"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/storagetest"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

const (
	searchAnswer      = "流感疫苗通常十月開打，可能不是最新的。\n[[SEARCH]]"
	searchFound       = "今年十月一日開打。"
	searchNoteHead    = "上網查只會把你這一句問題送給 AI 供應商"
	searchUserCount   = "search:count:U1:20261224"
	searchTotalCount  = "search:total:all:20261224"
	searchPendingKey  = "ws:pending:U1"
	searchToldKey     = "ws:told:U1"
	searchTestMaxUses = 3
)

// searchCompleter 假模型：問答回帶標記的答案，上網查回 found.
type searchCompleter struct {
	answer, found      string
	failSearch         bool
	calls              int
	maxUses            int
	remaining          time.Duration
	onAnswer, onSearch func()
}

func (c *searchCompleter) Complete(ctx context.Context, req *ai.Request) ai.Result {
	if req.Search != nil {
		c.calls++
		c.maxUses = req.Search.MaxUses
		if deadline, ok := ctx.Deadline(); ok {
			c.remaining = time.Until(deadline)
		}
		if c.onSearch != nil {
			c.onSearch()
		}
		if c.failSearch {
			return ai.Result{Errors: []string{"529 overloaded"}}
		}
		req.Search.Out = ai.SearchOutcome{Sources: []ai.Source{{Title: "公告", URL: "https://example.com/a"}}, Searches: 1}
		return ai.Result{Text: c.found, Provider: ai.ProviderClaudeSearch}
	}
	if !strings.Contains(req.System, "[[SEARCH]]") { // 記餐估算
		return ai.Result{Text: lunchJSON}
	}
	if c.onAnswer != nil {
		c.onAnswer()
	}
	return ai.Result{Text: c.answer, Provider: "claude"}
}

// searchLine 假 LINE API 的控制與紀錄.
type searchLine struct {
	loading    []float64
	slow       time.Duration // 「輸入中」多久才回
	failReply  bool
	beforeFail func()
}

// newSearchLineAPI 同 newLineAPI，另記下輸入中秒數，並可讓回覆失敗.
func newSearchLineAPI(t *testing.T) (*lineAPI, *searchLine) {
	t.Helper()
	api, ctl := &lineAPI{}, &searchLine{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		payload := map[string]any{}
		_ = json.Unmarshal(data, &payload)
		switch r.URL.Path {
		case "/reply":
			api.replies = append(api.replies, payload)
			if ctl.failReply {
				if ctl.beforeFail != nil {
					ctl.beforeFail()
				}
				w.WriteHeader(http.StatusInternalServerError)
			}
		case "/loading":
			seconds, _ := payload["loadingSeconds"].(float64)
			ctl.loading = append(ctl.loading, seconds)
			time.Sleep(ctl.slow)
		}
	}))
	t.Cleanup(srv.Close)
	api.client = line.NewClient(&line.Config{Token: "t", ReplyURL: srv.URL + "/reply", LoadingURL: srv.URL + "/loading"}, nil)
	return api, ctl
}

type searchFixture struct {
	h        *WebhookHandler
	api      *lineAPI
	line     *searchLine
	ai       *searchCompleter
	hist     *memHistory
	mr       *miniredis.Miniredis
	rdb      *redis.Client
	meals    *storagetest.Meals
	workouts *storagetest.Workouts
	profiles *storagetest.Profiles
	now      time.Time
}

func newSearchRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

// newSearchFixture 開啟上網查的 handler；edit 可改接線設定.
func newSearchFixture(t *testing.T, edit ...func(*SearchConfig)) *searchFixture {
	t.Helper()
	f := &searchFixture{
		ai:       &searchCompleter{answer: searchAnswer, found: searchFound},
		hist:     &memHistory{},
		meals:    &storagetest.Meals{},
		workouts: &storagetest.Workouts{},
		profiles: storagetest.NewProfiles(),
		now:      searchNow,
	}
	f.api, f.line = newSearchLineAPI(t)
	f.mr, f.rdb = newSearchRedis(t)
	cfg := SearchConfig{Enabled: true, MaxUses: searchTestMaxUses, Redis: f.rdb}
	for _, e := range edit {
		e(&cfg)
	}
	f.h = NewWebhookHandler(f.api.client, nil, weather.NewLookup(&emptyWeatherRepo{}, nil, 60), nil, conversation.NewMemoryManager()).
		WithNutrition(nutrition.NewAnalyzer(f.ai), f.meals, f.rdb).
		WithFitness(f.workouts, f.profiles).
		WithAssistant(assistant.New(&assistant.Config{Completer: f.ai, History: f.hist, SearchOffer: true}), nil).
		WithSearch(cfg)
	f.h.clock = func() time.Time { return f.now }
	return f
}

// message 最後一次回覆；必須恰好一則訊息.
func (f *searchFixture) message(t *testing.T) (text string, items []map[string]any) {
	t.Helper()
	if len(f.api.replies) == 0 {
		t.Fatal("no reply sent")
	}
	msgs, _ := f.api.replies[len(f.api.replies)-1]["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	msg, _ := msgs[0].(map[string]any)
	text, _ = msg["text"].(string)
	if qr, ok := msg["quickReply"].(map[string]any); ok {
		raw, _ := qr["items"].([]any)
		for _, it := range raw {
			item, _ := it.(map[string]any)
			action, _ := item["action"].(map[string]any)
			items = append(items, action)
		}
	}
	return text, items
}

func (f *searchFixture) text(t *testing.T) string {
	t.Helper()
	text, _ := f.message(t)
	return text
}

// buttonData 最後一次回覆裡上網查按鈕的 data；沒有按鈕回空字串.
func (f *searchFixture) buttonData(t *testing.T) string {
	t.Helper()
	_, items := f.message(t)
	for _, a := range items {
		if data, _ := a["data"].(string); strings.HasPrefix(data, "ws1:") {
			return data
		}
	}
	return ""
}

func (f *searchFixture) ask(question string) {
	f.h.answer(context.Background(), "U1", question, "tok", false)
}

// offer 問一題並回傳按鈕的 data.
func (f *searchFixture) offer(t *testing.T) string {
	t.Helper()
	f.ask(searchQ)
	data := f.buttonData(t)
	if data == "" {
		t.Fatalf("no search button: %s", f.api.lastReply(t))
	}
	return data
}

func (f *searchFixture) press(ctx context.Context, data string) {
	f.h.handleEventSafely(ctx, &models.Event{
		Type: "postback", ReplyToken: "tok", Timestamp: time.Now().Add(-time.Minute).UnixMilli(),
		Source: models.Source{Type: "user", UserID: "U1"}, Postback: models.Postback{Data: data},
	})
}

// wantCount 比對 Redis 上的計數；空字串 = key 不存在.
func (f *searchFixture) wantCount(t *testing.T, key, want string) {
	t.Helper()
	got, _ := f.mr.Get(key)
	if got != want {
		t.Errorf("%s = %q, want %q", key, got, want)
	}
}

func (f *searchFixture) wantNoSearchKeys(t *testing.T) {
	t.Helper()
	for _, key := range []string{searchPendingKey, searchToldKey} {
		if f.mr.Exists(key) {
			t.Errorf("%s still exists", key)
		}
	}
}

// [F1227-33] 一般問題且模型要查：第一顆是上網查按鈕.
func TestSearchButtonOffered(t *testing.T) {
	f := newSearchFixture(t)
	f.h.handleTextMessage(context.Background(), "U1", searchQ, "tok")
	text, items := f.message(t)
	if len(items) < 2 {
		t.Fatalf("quick replies = %v", items)
	}
	first := items[0]
	data, _ := first["data"].(string)
	if first["type"] != "postback" || first["label"] != "上網查這題" || first["displayText"] != "上網查這題" ||
		!regexp.MustCompile(`^ws1:[A-Za-z0-9_-]{22}$`).MatchString(data) {
		t.Errorf("first button = %v", first)
	}
	if f.ai.calls != 0 {
		t.Errorf("searches before the press = %d, want 0", f.ai.calls)
	}
	if strings.Contains(text, "[[SEARCH]]") || !f.mr.Exists(searchPendingKey) {
		t.Errorf("text = %q, pending = %v", text, f.mr.Exists(searchPendingKey))
	}
}

// [F1227-33] 問天氣不出按鈕、不附首次說明、不寫暫存.
func TestSearchNotOfferedForWeather(t *testing.T) {
	f := newSearchFixture(t)
	f.ask("明天會下雨嗎")
	text := f.text(t)
	if !strings.Contains(text, "十月開打") {
		t.Fatalf("not answered by the model: %s", text)
	}
	if data := f.buttonData(t); data != "" || strings.Contains(text, searchNoteHead) {
		t.Errorf("weather question offered search: data=%q text=%q", data, text)
	}
	f.wantNoSearchKeys(t)
}

// [F1227-34] 問題存不進 Redis：答案照送，不出按鈕、不附說明.
func TestSearchNotOfferedWhenRedisIsDown(t *testing.T) {
	f := newSearchFixture(t)
	f.mr.SetError("SENTINEL-broken")
	f.ask(searchQ)
	text := f.text(t)
	if !strings.Contains(text, "十月開打") || strings.Contains(text, searchNoteHead) || f.buttonData(t) != "" {
		t.Errorf("reply = %q, button = %q; want the answer alone", text, f.buttonData(t))
	}
}

// [F1227-33] 記錄又問的合併回覆不出按鈕、不附首次說明、不寫暫存.
func TestSearchNotOfferedWhenCaptured(t *testing.T) {
	f := newSearchFixture(t)
	m := &textMessage{userID: "U1", text: searchQ, replyToken: "tok"}
	f.h.composeAlsoAsk(context.Background(), m, func(c context.Context) bool {
		_ = f.h.line.ReplyText(c, "tok", "記好了")
		return true
	})
	raw := f.api.lastReply(t)
	if !strings.Contains(raw, "十月開打") {
		t.Fatalf("no merged answer: %s", raw)
	}
	if strings.Contains(raw, "ws1:") || strings.Contains(raw, searchNoteHead) {
		t.Errorf("merged reply offered search: %s", raw)
	}
	f.wantNoSearchKeys(t)
}

// [F1227-35] 沒有修改紀錄功能時按鈕照樣能用.
func TestSearchPostbackWithoutEditStore(t *testing.T) {
	f := newSearchFixture(t)
	if f.h.editStore != nil {
		t.Fatal("fixture must not enable record edit")
	}
	data := f.offer(t)
	f.press(context.Background(), data)
	if text := f.text(t); f.ai.calls != 1 || !strings.Contains(text, searchFound) {
		t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
	}
}

// [F1227-35] 同一顆按兩次只查一次.
func TestSearchButtonSingleUse(t *testing.T) {
	f := newSearchFixture(t)
	data := f.offer(t)
	f.press(context.Background(), data)
	f.press(context.Background(), data)
	const want = "這個按鈕已經用過或過期了；剛按過的話請等一下結果，否則請再問一次。"
	if text := f.text(t); f.ai.calls != 1 || text != want {
		t.Errorf("calls = %d, second reply = %q", f.ai.calls, text)
	}
}

// [F1227-35] 功能關閉時舊按鈕回「目前沒有開放」；格式錯靜默.
func TestSearchPostbackDisabled(t *testing.T) {
	f := newSearchFixture(t, func(c *SearchConfig) { c.Enabled = false })
	newSearchStore(f.rdb).put(context.Background(), "U1", searchNonceA, searchQ, f.now)

	f.press(context.Background(), "ws1:"+searchNonceA)
	if text := f.text(t); f.ai.calls != 0 || text != "上網查目前沒有開放。" {
		t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
	}
	before := len(f.api.replies)
	f.press(context.Background(), "ws1:short")
	if len(f.api.replies) != before || f.ai.calls != 0 {
		t.Errorf("malformed data must be ignored: %s", f.api.lastReply(t))
	}
}

// [F1227-36] 個人超限不加全站.
func TestSearchUserLimitBeforeTotal(t *testing.T) {
	f := newSearchFixture(t)
	data := f.offer(t)
	_ = f.mr.Set(searchUserCount, "20")
	f.press(context.Background(), data)
	if text := f.text(t); f.ai.calls != 0 || text != "今天的上網查已達 20 次上限，明天再來喔！" {
		t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
	}
	f.wantCount(t, searchTotalCount, "")
}

// [F1227-36] 站主用自己的上限.
func TestSearchOwnerLimit(t *testing.T) {
	tests := []struct {
		name, used, want string
		wantCalls        int
	}{
		{"21st is allowed", "20", searchFound, 1},
		{"51st is refused", "50", "今天的上網查已達 50 次上限，明天再來喔！", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFixture(t, func(c *SearchConfig) { c.OwnerUserIDs = []string{"U1"} })
			data := f.offer(t)
			_ = f.mr.Set(searchUserCount, tt.used)
			f.press(context.Background(), data)
			if text := f.text(t); f.ai.calls != tt.wantCalls || !strings.Contains(text, tt.want) {
				t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
			}
		})
	}
}

// [F1227-36] 全站上限；次數計不出來就不查，沒設定 Redis 用行程內計數.
func TestSearchTotalLimit(t *testing.T) {
	const failed = "上網查暫時失敗了，請晚一點把問題再問一次。"
	tests := []struct {
		name      string
		arrange   func(t *testing.T, f *searchFixture)
		want      string
		wantCalls int
	}{
		{"100th is allowed", func(_ *testing.T, f *searchFixture) { _ = f.mr.Set(searchTotalCount, "99") }, searchFound, 1},
		{
			"101st is refused", func(_ *testing.T, f *searchFixture) { _ = f.mr.Set(searchTotalCount, "100") },
			"今天大家的上網查次數用完了，明天再試。", 0,
		},
		{"counter fails after the pending item is taken", func(t *testing.T, f *searchFixture) {
			mr, rdb := newSearchRedis(t)
			mr.SetError("SENTINEL-broken")
			f.h.limiter = rdb
		}, failed, 0},
		{"no redis counts in process", func(_ *testing.T, f *searchFixture) { f.h.limiter = nil }, searchFound, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFixture(t)
			data := f.offer(t)
			tt.arrange(t, f)
			f.press(context.Background(), data)
			if text := f.text(t); f.ai.calls != tt.wantCalls || !strings.Contains(text, tt.want) {
				t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
			}
			if f.mr.Exists(searchPendingKey) {
				t.Error("pending item was not taken")
			}
		})
	}
}

// [F1227-36] 過期按鈕不計數；查詢失敗照計；查詢次數上限照設定.
func TestSearchCounting(t *testing.T) {
	tests := []struct {
		name      string
		wait      time.Duration
		fail      bool
		wantCalls int
		wantCount string
		want      string
	}{
		{"expired button is free", 6 * time.Minute, false, 0, "", "用過或過期"},
		{"failed search is counted", 0, true, 1, "1", "上網查暫時失敗了"},
		{"success is counted", 0, false, 1, "1", searchFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFixture(t)
			data := f.offer(t)
			f.now = f.now.Add(tt.wait)
			f.ai.failSearch = tt.fail
			f.press(context.Background(), data)
			if text := f.text(t); f.ai.calls != tt.wantCalls || !strings.Contains(text, tt.want) {
				t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
			}
			f.wantCount(t, searchUserCount, tt.wantCount)
			f.wantCount(t, searchTotalCount, tt.wantCount)
			if tt.wantCalls > 0 && f.ai.maxUses != searchTestMaxUses {
				t.Errorf("MaxUses = %d, want %d", f.ai.maxUses, searchTestMaxUses)
			}
		})
	}
}

// [F1227-36] 次數記在按下那天（台灣日）.
func TestSearchCountsByPressDay(t *testing.T) {
	f := newSearchFixture(t)
	f.now = time.Date(2026, 12, 24, 15, 59, 0, 0, time.UTC) // 台灣 23:59
	data := f.offer(t)
	f.now = f.now.Add(2 * time.Minute) // 台灣 00:01
	f.press(context.Background(), data)
	f.wantCount(t, "search:count:U1:20261225", "1")
	f.wantCount(t, "search:total:all:20261225", "1")
	f.wantCount(t, searchUserCount, "")
	f.wantCount(t, searchTotalCount, "")
}

// [F1227-37] 事件剩下的時間不夠就不查、不計數.
func TestSearchNoTimeNotCharged(t *testing.T) {
	tests := []struct {
		name      string
		remaining time.Duration
		wantCalls int
		wantCount string
		want      string
	}{
		{"18 seconds left", 18 * time.Second, 0, "", "上網查暫時失敗了，請晚一點把問題再問一次。"},
		{"55 seconds left", 55 * time.Second, 1, "1", searchFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFixture(t)
			data := f.offer(t)
			f.line.loading = nil
			ctx, cancel := context.WithTimeout(context.Background(), tt.remaining)
			defer cancel()
			f.press(ctx, data)
			if text := f.text(t); f.ai.calls != tt.wantCalls || !strings.Contains(text, tt.want) {
				t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
			}
			f.wantCount(t, searchUserCount, tt.wantCount)
			f.wantCount(t, searchTotalCount, tt.wantCount)
			if tt.wantCalls == 0 {
				return
			}
			if len(f.line.loading) != 1 || f.line.loading[0] != 50 {
				t.Errorf("loading seconds = %v, want [50]", f.line.loading)
			}
			if f.ai.remaining <= 0 || f.ai.remaining > 45*time.Second {
				t.Errorf("search deadline = %v, want within (0, 45s]", f.ai.remaining)
			}
		})
	}
}

// 「輸入中」很慢時，查詢的時限跟著縮短：查完還留得下回覆的時間.
func TestSearchLeavesTimeToReply(t *testing.T) {
	f := newSearchFixture(t)
	data := f.offer(t)
	f.line.slow = 600 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var left time.Duration
	f.ai.onSearch = func() {
		deadline, _ := ctx.Deadline()
		left = time.Until(deadline) - f.ai.remaining
	}
	f.press(ctx, data)
	if f.ai.calls != 1 || left < 3700*time.Millisecond {
		t.Errorf("calls = %d, time left after the search = %v, want about 4s", f.ai.calls, left)
	}
}

// [F1227-38] 第一次出按鈕附說明，第二次不附；沒出按鈕或沒送達不花掉第一次.
func TestSearchFirstNotice(t *testing.T) {
	notice := func(n string) string { return searchNoteHead + "，每天最多 " + n + " 次。" }
	hasNotice := func(t *testing.T, f *searchFixture, n string) {
		t.Helper()
		f.offer(t)
		if text := f.text(t); !strings.HasSuffix(text, "\n\n"+notice(n)) {
			t.Errorf("reply has no notice for %s: %q", n, text)
		}
	}
	t.Run("only the first button", func(t *testing.T) {
		f := newSearchFixture(t)
		hasNotice(t, f, "20")
		f.offer(t)
		if text := f.text(t); strings.Contains(text, searchNoteHead) {
			t.Errorf("second reply repeats the notice: %q", text)
		}
	})
	t.Run("owner sees own limit", func(t *testing.T) {
		f := newSearchFixture(t, func(c *SearchConfig) { c.OwnerUserIDs = []string{"U1"} })
		hasNotice(t, f, "50")
	})
	t.Run("no button keeps the first time", func(t *testing.T) {
		f := newSearchFixture(t)
		f.ask("明天會下雨嗎")
		if text := f.text(t); strings.Contains(text, searchNoteHead) || f.mr.Exists(searchToldKey) {
			t.Errorf("notice without a button: %q", text)
		}
		hasNotice(t, f, "20")
	})
	t.Run("failed delivery shows it again", func(t *testing.T) {
		f := newSearchFixture(t)
		f.line.failReply = true
		f.ask(searchQ)
		f.wantNoSearchKeys(t)
		f.line.failReply = false
		hasNotice(t, f, "20")
	})
	t.Run("delivery fails because the event is canceled", func(t *testing.T) {
		f := newSearchFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.line.failReply, f.line.beforeFail = true, cancel
		f.h.answer(ctx, "U1", searchQ, "tok", false)
		if ctx.Err() == nil {
			t.Fatal("reply was never sent")
		}
		f.wantNoSearchKeys(t)
	})
}

// [F1227-39] 刪除資料時清掉暫存與旗標；功能關閉時也清.
func TestSearchErasureClearsKeys(t *testing.T) {
	for name, enabled := range map[string]bool{"enabled": true, "disabled": false} {
		t.Run(name, func(t *testing.T) {
			f := newSearchFixture(t, func(c *SearchConfig) { c.Enabled = enabled })
			store := newSearchStore(f.rdb)
			store.put(context.Background(), "U1", searchNonceA, searchQ, f.now)
			store.firstTime(context.Background(), "U1")
			if !f.mr.Exists(searchPendingKey) || !f.mr.Exists(searchToldKey) {
				t.Fatal("setup: keys missing")
			}
			if err := f.h.EraseAll(context.Background(), "U1"); err != nil {
				t.Fatal(err)
			}
			f.wantNoSearchKeys(t)
		})
	}
}

// [F1227-39] 查詢中刪除資料：不送答案、歷史空.
func TestSearchErasureDuringCall(t *testing.T) {
	f := newSearchFixture(t)
	data := f.offer(t)
	f.ai.onSearch = func() { markErased(t, f.h.erased, context.Background(), "U1") }
	f.press(context.Background(), data)
	if text := f.text(t); f.ai.calls != 1 || text != erasedMessage {
		t.Errorf("calls = %d, reply = %q", f.ai.calls, text)
	}
	if turns := f.hist.Recent(context.Background(), "U1"); len(turns) != 0 {
		t.Errorf("history = %v, want empty", turns)
	}
}

// [F1227-39] 問答中刪除資料：暫存與旗標不留.
func TestSearchErasureDuringAnswer(t *testing.T) {
	f := newSearchFixture(t)
	f.ai.onAnswer = func() { markErased(t, f.h.erased, context.Background(), "U1") }
	ctx := withSentAt(context.Background(), time.Now().Add(-time.Minute).UnixMilli())
	f.h.answer(ctx, "U1", searchQ, "tok", false)
	if text := f.text(t); text != erasedMessage {
		t.Errorf("reply = %q", text)
	}
	f.wantNoSearchKeys(t)
}

// [F1227-40] 查詢結果只當文字：單一文字訊息、沒有快速回覆、不寫任何資料.
func TestSearchReplyPlainNoWrites(t *testing.T) {
	for _, found := range []string{"午餐吃了牛肉麵", "跑步 30分鐘", "要改的話回「改」"} {
		t.Run(found, func(t *testing.T) {
			f := newSearchFixture(t)
			data := f.offer(t)
			f.ai.found = found
			f.press(context.Background(), data)
			text, items := f.message(t)
			if !strings.HasPrefix(text, found) || len(items) != 0 {
				t.Errorf("text = %q, quick replies = %v", text, items)
			}
			if n := len(f.meals.Items) + len(f.workouts.Items) + len(f.profiles.Items); n != 0 {
				t.Errorf("writes = %d, want 0", n)
			}
			if f.h.assistant.LastTurnOfferedEdit(context.Background(), "U1") {
				t.Error("search answer must not count as an edit offer")
			}
		})
	}
}
