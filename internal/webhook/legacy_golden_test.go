package webhook

// [F1204-01] 退路黃金檔：AI 停用（意圖分類器不可用）時，現行管線對語料表每一句的實際行為快照.
//
// 黃金檔取自 b083edf（#48/#49 上線版本）：每句（多輪情境為每個情境）用全新夾具跑 processEvents，記下回覆、寫入筆數、
// 身體資料、地名服務呼叫、問答/重訓 AI/記餐估算呼叫次數. 之後改版的退路必須逐句重現它；唯一例外是 override 列（GTD 7334212e：
// 游/走單字別名問句不再送第三方地名服務），observed 照 b083edf 實測、expected 由固定規則產生.
//
// 重錄：`go test ./internal/webhook/ -run 'TestLegacyGolden$' -count=1 -update`（只准在 b083edf 上用；不帶旗標時不寫檔）.
// 設了環境變數 AI_INTENT_T2 時 override 列改比對 expected（T2 完成前必紅，證明例外真的被測到）；T2 完成時拿掉這個分支.

import (
	"bytes"
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/alertsub"
	"chatbot-go/internal/storage/storagetest"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var legacyGoldenUpdate = flag.Bool("update", false, "rewrite testdata/legacy_golden.json from the current pipeline (only on b083edf)")

const (
	legacyGoldenCorpusFile = "../intent/testdata/corpus.json"
	legacyGoldenFile       = "testdata/legacy_golden.json"
	// legacyGoldenOverrideTicket override 列的標記（GTD 7334212e）.
	legacyGoldenOverrideTicket = "7334212e"
	// legacyGoldenQAAnswer 問答 fake 的固定回答.
	legacyGoldenQAAnswer = "助理的回答"
	// legacyGoldenEstimateJSON 記餐估算 fake 的固定成功回答（每句都回同一份）.
	legacyGoldenEstimateJSON = `{"is_food":true,"meal_type":"lunch","foods":[{"name":"紅燒牛肉麵","portion":"1碗","calories":650,"protein_g":32,"carbs_g":80,"fat_g":20}],` +
		`"store":null,"advice":"湯頭偏鹹，記得多喝水"}`
	legacySkipNeedsAIOn = "needs_ai_on"
	legacySkipM19       = "m19_split_unreachable_via_processEvents"
	legacyAskSetsText   = "我今天深蹲60公斤"
)

// legacyGoldenSkips 在 AI 停用下不成立、不比對的列（M02、M16、M20 前提是 AI 成功或意圖 fake；M19 見 legacySkipM19）.
var legacyGoldenSkips = map[string]string{
	"M02": legacySkipNeedsAIOn,
	"M16": legacySkipNeedsAIOn,
	"M20": legacySkipNeedsAIOn,
	"M19": legacySkipM19,
}

// legacyGoldenOverrideIDs override 集合恰為這四列（7334212e 擴大為「legacy 單打短句原文外送」整類，GTD ca1567e6）：
// A12、A13（游/走 + 數字 + 問句字）與 A3、C03（「我是要你分析」）；判準 = observed 經 stepWeather 的 geocodeBareText 送了地名服務.
var legacyGoldenOverrideIDs = []string{"A3", "A12", "A13", "C03"}

// legacyGoldenOverrideRefText 取「問答 fake 固定回答」的標準回覆形狀（含快速回覆）用的參考句；不在 override 集合內.
const legacyGoldenOverrideRefText = "看來運動不夠多"

// legacyGoldenDateMark 回覆裡不走 h.dailyNow() 的日期標記（週統計等用 time.Now()）：錄製端與比對端都正規化成 MM/DD.
var legacyGoldenDateMark = regexp.MustCompile(`\d\d/\d\d`)

func legacyGoldenNormalize(s string) string { return legacyGoldenDateMark.ReplaceAllString(s, "MM/DD") }

// legacyGoldenFollowUps 多輪情境第 1 輪之後的步驟（第 1 輪一律送 corpus 的 text）.
type legacyGoldenStep struct {
	send       string
	clearState bool
}

var legacyGoldenFollowUps = map[string][]legacyGoldenStep{
	"M01": {{send: "5組5下"}},
	"M03": {{send: "3組"}},
	"M04": {{send: "5下"}},
	"M05": {{send: "不用了"}},
	"M06": {{send: "今天天氣如何"}},
	"M07": {{send: "體重 70"}},
	"M08": {{send: "5組5下"}},
	"M09": {{send: "五組五下"}},
	"M10": {{clearState: true}, {send: "5組5下"}},
	"M12": {{send: "5組5下"}},
	"M13": {{send: legacyAskSetsText}},
	"M15": {{send: "3組"}},
	"M17": {{send: "跑步 30分鐘"}},
	"M18": {{send: "體重 70"}},
}

// ---------- 夾具 ----------

// legacyGoldenCompleter 固定回答的假模型並計次；answer 為空 = 一律失敗.
type legacyGoldenCompleter struct {
	mu     sync.Mutex
	answer string
	calls  int
}

func (c *legacyGoldenCompleter) Complete(_ context.Context, req *ai.Request) ai.Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.answer == "" {
		return ai.Result{Errors: []string{"legacy golden fake: unavailable"}}
	}
	if req.Accept != nil && !req.Accept(c.answer) {
		return ai.Result{Errors: []string{"legacy golden fake: answer rejected"}}
	}
	return ai.Result{Text: c.answer, Provider: "fake", Attempts: 1}
}

func (c *legacyGoldenCompleter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// legacyGoldenGeocoder 記下每次送出的查詢字、一律查無結果.
type legacyGoldenGeocoder struct {
	mu    sync.Mutex
	calls []string
}

func (g *legacyGoldenGeocoder) Geocode(_ context.Context, query string) ([]geocoding.GeocodeResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, query)
	return nil, nil
}

func (g *legacyGoldenGeocoder) queries() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string{}, g.calls...)
}

// legacyGoldenSubs 通知訂閱的空實作（不記錄；訂閱類語句在 AI 停用下不會走到它）.
type legacyGoldenSubs struct{}

func (legacyGoldenSubs) Upsert(context.Context, *alertsub.AlertSubscription) error { return nil }
func (legacyGoldenSubs) Delete(context.Context, string) error                      { return nil }
func (legacyGoldenSubs) DeleteByUser(context.Context, string) error                { return nil }

// legacyGoldenFixture 接齊全部步驟的夾具：運動 repo、餐點 repo 加估算器、profile repo、地名服務、問答、重訓 AI；不接 WithIntent、WithRecordEdit.
type legacyGoldenFixture struct {
	h        *WebhookHandler
	api      *lineAPI
	workouts *storagetest.Workouts
	profiles *storagetest.Profiles
	meals    *storagetest.Meals
	geo      *legacyGoldenGeocoder
	qa       *legacyGoldenCompleter
	estimate *legacyGoldenCompleter
	strength *legacyGoldenCompleter
	now      time.Time
}

func newLegacyGoldenFixture(t *testing.T) *legacyGoldenFixture {
	t.Helper()
	f := &legacyGoldenFixture{
		api:      newLineAPI(t, jpegHeader),
		workouts: &storagetest.Workouts{},
		profiles: storagetest.NewProfiles(),
		meals:    &storagetest.Meals{},
		geo:      &legacyGoldenGeocoder{},
		qa:       &legacyGoldenCompleter{answer: legacyGoldenQAAnswer},
		estimate: &legacyGoldenCompleter{answer: legacyGoldenEstimateJSON},
		strength: &legacyGoldenCompleter{}, // 沒有答案 = 重訓 AI 一律失敗
		now:      time.Date(2026, 12, 3, 10, 0, 0, 0, nutrition.Taipei),
	}
	repo := &emptyWeatherRepo{}
	f.h = NewWebhookHandlerWithOptions(f.api.client, newFakeUserRepo(), weather.NewLookup(repo, nil, 60), legacyGoldenSubs{},
		conversation.NewMemoryManager(), f.geo, repo).
		WithNutrition(nutrition.NewAnalyzer(f.estimate), f.meals, nil).
		WithFitness(f.workouts, f.profiles).
		WithAssistant(assistant.New(&assistant.Config{Completer: f.qa}), nil).
		WithStrength(fitness.NewStrengthParser(f.strength))
	f.h.clock = func() time.Time { return f.now }
	return f
}

// ---------- 快照型別 ----------

type legacyGoldenMsg struct {
	Kind         string   `json:"kind"`
	Text         string   `json:"text"`
	Detail       string   `json:"detail,omitempty"`
	QuickReplies []string `json:"quick_replies"`
}

type legacyGoldenTurn struct {
	// Replies 這一輪（一次 processEvents）的 Reply API 呼叫，每次呼叫是一組訊息.
	Replies [][]legacyGoldenMsg `json:"replies"`
}

type legacyGoldenObserved struct {
	Turns           []legacyGoldenTurn `json:"turns"`
	WorkoutWrites   int                `json:"workout_writes"`
	MealWrites      int                `json:"meal_writes"`
	ProfileChanged  bool               `json:"profile_changed"`
	ProfileAfter    string             `json:"profile_after"`
	GeocoderCalls   []string           `json:"geocoder_calls"`
	QACalls         int                `json:"qa_calls"`
	StrengthAICalls int                `json:"strength_ai_calls"`
	EstimateCalls   int                `json:"estimate_calls"`
	Workouts        []string           `json:"workouts"`
	Meals           []string           `json:"meals"`
	PendingState    string             `json:"pending_state"`
}

type legacyGoldenRow struct {
	ID         string                `json:"id"`
	Text       string                `json:"text"`
	SkipReason string                `json:"skip_reason,omitempty"`
	Observed   *legacyGoldenObserved `json:"observed"`
	Expected   *legacyGoldenObserved `json:"expected"`
	Override   string                `json:"override"`
}

type legacyGoldenCorpusRow struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

func legacyGoldenMarshal(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	return buf.Bytes()
}

func legacyGoldenClone(t *testing.T, o *legacyGoldenObserved) *legacyGoldenObserved {
	t.Helper()
	var out legacyGoldenObserved
	if err := json.Unmarshal(legacyGoldenMarshal(t, o), &out); err != nil {
		t.Fatalf("clone observed: %v", err)
	}
	return &out
}

// legacyGoldenDiff 兩份快照逐行比對（以固定格式的 JSON）；相同回空字串，不同回第一個差異處.
func legacyGoldenDiff(t *testing.T, want, got *legacyGoldenObserved) string {
	t.Helper()
	w := strings.Split(string(legacyGoldenMarshal(t, want)), "\n")
	g := strings.Split(string(legacyGoldenMarshal(t, got)), "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("first difference at line %d:\n  golden: %s\n  actual: %s", i+1, wl, gl)
		}
	}
	return ""
}

// ---------- 錄製 ----------

func legacyGoldenQuickItem(item any) string {
	m, _ := item.(map[string]any)
	action, _ := m["action"].(map[string]any)
	parts := make([]string, 0, 5)
	for _, k := range []string{"type", "label", "text", "uri", "data"} {
		if v, ok := action[k]; ok {
			parts = append(parts, legacyGoldenNormalize(fmt.Sprint(v)))
		}
	}
	return strings.Join(parts, "|")
}

func legacyGoldenMessages(t *testing.T, reply map[string]any) []legacyGoldenMsg {
	t.Helper()
	raw, _ := reply["messages"].([]any)
	out := make([]legacyGoldenMsg, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		msg := legacyGoldenMsg{Kind: fmt.Sprint(m["type"]), QuickReplies: []string{}}
		if s, ok := m["text"].(string); ok {
			msg.Text = legacyGoldenNormalize(s)
		} else if s, ok := m["altText"].(string); ok {
			msg.Text = legacyGoldenNormalize(s)
		}
		if qr, ok := m["quickReply"].(map[string]any); ok {
			items, _ := qr["items"].([]any)
			for _, it := range items {
				msg.QuickReplies = append(msg.QuickReplies, legacyGoldenQuickItem(it))
			}
		}
		if msg.Kind != "text" {
			rest := map[string]any{}
			for k, v := range m {
				if k != "quickReply" {
					rest[k] = v
				}
			}
			b, err := json.Marshal(rest)
			if err != nil {
				t.Fatalf("marshal message detail: %v", err)
			}
			msg.Detail = legacyGoldenNormalize(string(b))
		}
		out = append(out, msg)
	}
	return out
}

// send 以 LINE webhook 事件送一則文字（走 processEvents），回傳這一輪的回覆.
func (f *legacyGoldenFixture) send(t *testing.T, text string) legacyGoldenTurn {
	t.Helper()
	before := len(f.api.replies)
	f.h.processEvents(context.Background(), webhookBody(t, textEvent(fromUser, text)))
	turn := legacyGoldenTurn{Replies: [][]legacyGoldenMsg{}}
	for _, r := range f.api.replies[before:] {
		turn.Replies = append(turn.Replies, legacyGoldenMessages(t, r))
	}
	return turn
}

func (f *legacyGoldenFixture) observe(t *testing.T, turns []legacyGoldenTurn) *legacyGoldenObserved {
	t.Helper()
	o := &legacyGoldenObserved{
		Turns:           turns,
		WorkoutWrites:   len(f.workouts.Items),
		MealWrites:      len(f.meals.Items),
		GeocoderCalls:   f.geo.queries(),
		QACalls:         f.qa.count(),
		StrengthAICalls: f.strength.count(),
		EstimateCalls:   f.estimate.count(),
		Workouts:        []string{},
		Meals:           []string{},
	}
	taipeiDay := func(ts time.Time) time.Time {
		y, m, d := ts.In(nutrition.Taipei).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	for i := range f.workouts.Items {
		w := &f.workouts.Items[i]
		days := int(taipeiDay(f.now).Sub(taipeiDay(w.DoneAt)).Hours() / 24)
		o.Workouts = append(o.Workouts, fmt.Sprintf("%s|%.1f min|%.1f kcal|%s|day-%d", w.Activity, w.DurationMin, w.Calories, w.Source, days))
	}
	for i := range f.meals.Items {
		m := &f.meals.Items[i]
		o.Meals = append(o.Meals, fmt.Sprintf("%s|%.0f kcal|%s", m.MealType, m.Total.Calories, m.Source))
	}
	if p, ok := f.profiles.Items[fromUser["userId"]]; ok {
		o.ProfileChanged = true
		o.ProfileAfter = fmt.Sprintf("weight=%v height=%v age=%d sex=%s", p.WeightKG, p.HeightCM, p.Age, p.Sex)
	}
	if f.h.convManager != nil {
		st, err := f.h.convManager.Get(context.Background(), fromUser["userId"])
		if err != nil {
			t.Fatalf("read conversation state: %v", err)
		}
		if st != nil {
			o.PendingState = string(st.Type)
		}
	}
	return o
}

// legacyGoldenRun 對一句語料（M 列為一個多輪情境）建全新夾具、跑完整個情境、回傳快照.
func legacyGoldenRun(t *testing.T, id, text string) *legacyGoldenObserved {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	if id == "M11" {
		// 沒有對話狀態後端（做法同 strength_sets_handler_test.go 的 M11）：同 package 的測試碼直接設欄位，不改產品碼.
		f.h.convManager = nil
	}
	turns := []legacyGoldenTurn{f.send(t, text)}
	for _, step := range legacyGoldenFollowUps[id] {
		if step.clearState {
			if err := f.h.convManager.Delete(context.Background(), fromUser["userId"]); err != nil {
				t.Fatalf("%s: delete conversation state: %v", id, err)
			}
			continue
		}
		turns = append(turns, f.send(t, step.send))
	}
	return f.observe(t, turns)
}

// legacyGoldenOverrideExpected override 列的 expected 依固定規則產生（不手寫）：
// 地名服務 0 次、問答 1 次、運動/餐點寫入 0、身體資料不變、重訓 AI 0 次、估算 0 次、回覆 = 問答 fake 的固定回答.
func legacyGoldenOverrideExpected(t *testing.T, id string, obs *legacyGoldenObserved) *legacyGoldenObserved {
	t.Helper()
	// 標準 QA 回覆形狀取自參考句（先斷言它確實是單一則固定回答），override 列的回覆一律換成它.
	ref := legacyGoldenRun(t, "ref", legacyGoldenOverrideRefText)
	if len(ref.Turns) != 1 || len(ref.Turns[0].Replies) != 1 || len(ref.Turns[0].Replies[0]) != 1 || ref.Turns[0].Replies[0][0].Text != legacyGoldenQAAnswer {
		t.Fatalf("%s: reference sentence did not get the single fixed QA answer: %+v", id, ref.Turns)
	}
	if len(obs.Turns) != 1 {
		t.Fatalf("%s: override rows must be single-turn, got %d turns", id, len(obs.Turns))
	}
	exp := legacyGoldenClone(t, obs)
	exp.Turns = legacyGoldenClone(t, ref).Turns
	exp.GeocoderCalls = []string{}
	exp.QACalls = 1
	exp.WorkoutWrites, exp.MealWrites = 0, 0
	exp.Workouts, exp.Meals = []string{}, []string{}
	exp.ProfileChanged, exp.ProfileAfter = false, ""
	exp.StrengthAICalls, exp.EstimateCalls = 0, 0
	exp.PendingState = ""
	return exp
}

// ---------- 讀檔與結構檢查 ----------

func legacyGoldenLoadCorpus(t *testing.T) []legacyGoldenCorpusRow {
	t.Helper()
	raw, err := os.ReadFile(legacyGoldenCorpusFile)
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var rows []legacyGoldenCorpusRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	return rows
}

func legacyGoldenLoad(t *testing.T) []legacyGoldenRow {
	t.Helper()
	raw, err := os.ReadFile(legacyGoldenFile)
	if err != nil {
		t.Fatalf("golden file missing or unreadable (record it on b083edf with -update): %v", err)
	}
	var arr []legacyGoldenRow
	if err := json.Unmarshal(raw, &arr); err != nil {
		t.Fatalf("golden file must be a JSON array of rows: %v", err)
	}
	return arr
}

// legacyGoldenCheckStructure 黃金檔的列完整性、skip 範圍、override 例外與非 override 列 expected == observed.
func legacyGoldenCheckStructure(t *testing.T, corpus []legacyGoldenCorpusRow, golden []legacyGoldenRow) {
	t.Helper()
	if len(golden) != len(corpus) {
		t.Fatalf("golden has %d rows, corpus has %d", len(golden), len(corpus))
	}
	for i := range corpus {
		if golden[i].ID != corpus[i].ID {
			t.Fatalf("golden row %d id = %q, corpus row %d id = %q (missing, extra or reordered row)", i, golden[i].ID, i, corpus[i].ID)
		}
		if golden[i].Text != corpus[i].Text {
			t.Errorf("golden row %d (%s) text differs from corpus", i, golden[i].ID)
		}
	}
	var overrides []string
	for i := range golden {
		row := &golden[i]
		legacyGoldenCheckRow(t, row)
		if row.Override != "" {
			overrides = append(overrides, row.ID)
		}
	}
	if !slices.Equal(overrides, legacyGoldenOverrideIDs) {
		t.Errorf("override ids = %v, want exactly %v", overrides, legacyGoldenOverrideIDs)
	}
}

func legacyGoldenCheckRow(t *testing.T, row *legacyGoldenRow) {
	t.Helper()
	wantSkip := legacyGoldenSkips[row.ID]
	if row.SkipReason != wantSkip {
		t.Errorf("%s: skip_reason = %q, want %q (only M02/M16/M20 need_ai_on and M19 may be skipped)", row.ID, row.SkipReason, wantSkip)
	}
	if row.SkipReason != "" {
		if row.Observed != nil || row.Expected != nil || row.Override != "" {
			t.Errorf("%s: a skipped row must carry no observed/expected/override", row.ID)
		}
		return
	}
	if row.Observed == nil || row.Expected == nil {
		t.Errorf("%s: observed and expected are both required", row.ID)
		return
	}
	if row.Override == "" {
		if diff := legacyGoldenDiff(t, row.Observed, row.Expected); diff != "" {
			t.Errorf("%s: expected must equal observed outside the override rows (hand-edited expected would swallow drift): %s", row.ID, diff)
		}
		return
	}
	if row.Override != legacyGoldenOverrideTicket {
		t.Errorf("%s: override = %q, want %q", row.ID, row.Override, legacyGoldenOverrideTicket)
	}
	if len(row.Observed.GeocoderCalls) < 1 || len(row.Expected.GeocoderCalls) != 0 || row.Expected.QACalls < 1 {
		t.Errorf("%s: override must pin observed geocoder>=1, expected geocoder=0, expected qa>=1; got %d/%d/%d",
			row.ID, len(row.Observed.GeocoderCalls), len(row.Expected.GeocoderCalls), row.Expected.QACalls)
	}
}

// ---------- 測試 ----------

// legacyGoldenRecord 在目前的樹上重錄整份黃金檔（-update）.
func legacyGoldenRecord(t *testing.T, corpus []legacyGoldenCorpusRow) {
	t.Helper()
	rows := make([]legacyGoldenRow, 0, len(corpus))
	for _, c := range corpus {
		row := legacyGoldenRow{ID: c.ID, Text: c.Text, SkipReason: legacyGoldenSkips[c.ID]}
		if c.ID == "M19" {
			// 探針：不比對，但把實測回覆印出來供收工單記錄.
			obs := legacyGoldenRun(t, c.ID, c.Text)
			t.Logf("M19 probe (skipped row) observed: %s", legacyGoldenMarshal(t, obs))
		}
		if row.SkipReason == "" {
			obs := legacyGoldenRun(t, c.ID, c.Text)
			row.Observed = obs
			if slices.Contains(legacyGoldenOverrideIDs, c.ID) {
				row.Override = legacyGoldenOverrideTicket
				row.Expected = legacyGoldenOverrideExpected(t, c.ID, obs)
			} else {
				row.Expected = legacyGoldenClone(t, obs)
			}
		}
		rows = append(rows, row)
	}
	if err := os.WriteFile(legacyGoldenFile, legacyGoldenMarshal(t, rows), 0o600); err != nil {
		t.Fatalf("write golden: %v", err)
	}
}

// [F1204-01] 每句語料在 AI 停用下的行為與 b083edf 黃金檔逐欄相同；override 列（7334212e）預設比 observed，AI_INTENT_T2 模式比 expected.
func TestLegacyGolden(t *testing.T) {
	corpus := legacyGoldenLoadCorpus(t)
	if *legacyGoldenUpdate {
		legacyGoldenRecord(t, corpus)
		return
	}
	golden := legacyGoldenLoad(t)
	legacyGoldenCheckStructure(t, corpus, golden)
	raw, err := os.ReadFile(legacyGoldenFile)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if loc := legacyGoldenDateMark.FindIndex(raw); loc != nil {
		t.Errorf("golden file contains a real date-like mark %q: it would drift tomorrow", raw[loc[0]:loc[1]])
	}

	t2 := os.Getenv("AI_INTENT_T2") != ""
	for i := range golden {
		row := &golden[i]
		if row.SkipReason != "" {
			continue
		}
		name := row.ID
		if row.Override != "" {
			name += "_override_" + row.Override
		}
		t.Run(name, func(t *testing.T) {
			want := row.Observed
			if t2 && row.Override != "" {
				want = row.Expected
			}
			got := legacyGoldenRun(t, row.ID, row.Text)
			if diff := legacyGoldenDiff(t, want, got); diff != "" {
				t.Errorf("%s: legacy behavior differs from the golden file: %s", row.ID, diff)
			}
		})
	}
}

// [F1204-01] 接線正對照：黃金檔 observed 的六個計數都 ≥1，否則代表夾具沒接齊某一步（該步的行為根本沒被錄到）；沒有任何一句會 panic.
func TestLegacyGoldenStepsWired(t *testing.T) {
	golden := legacyGoldenLoad(t)
	var workoutRows, mealRows, profileRows, geoRows, qaRows, strengthRows, estimateRows, panicRows int
	for i := range golden {
		o := golden[i].Observed
		if o == nil {
			continue
		}
		if o.WorkoutWrites >= 1 {
			workoutRows++
		}
		if o.MealWrites >= 1 {
			mealRows++
		}
		if o.ProfileChanged {
			profileRows++
		}
		if len(o.GeocoderCalls) >= 1 {
			geoRows++
		}
		if o.QACalls >= 1 {
			qaRows++
		}
		if o.StrengthAICalls >= 1 {
			strengthRows++
		}
		if o.EstimateCalls >= 1 {
			estimateRows++
		}
		for _, turn := range o.Turns {
			for _, reply := range turn.Replies {
				for _, msg := range reply {
					if strings.Contains(msg.Text, panicReplyMessage) {
						panicRows++
						t.Errorf("%s: the sentence panics on this tree (reply is panicReplyMessage)", golden[i].ID)
					}
				}
			}
		}
	}
	t.Logf("wired rows: workout_writes>=1 %d, meal_writes>=1 %d, profile_changed %d, geocoder_calls>=1 %d, qa_calls>=1 %d, strength_ai_calls>=1 %d (estimate_calls>=1 %d); panic replies %d",
		workoutRows, mealRows, profileRows, geoRows, qaRows, strengthRows, estimateRows, panicRows)
	for name, n := range map[string]int{
		"workout writes": workoutRows, "meal writes": mealRows, "profile changes": profileRows,
		"geocoder calls": geoRows, "qa calls": qaRows, "strength AI calls": strengthRows, "estimate calls": estimateRows,
	} {
		if n < 1 {
			t.Errorf("no golden row records %s: the fixture does not wire that step", name)
		}
	}
}
