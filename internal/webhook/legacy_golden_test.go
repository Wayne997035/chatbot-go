package webhook

// [F1204-01] 退路黃金檔：AI 停用（意圖分類器不可用）時，現行管線對語料表每一句的實際行為快照.
//
// 黃金檔取自 b083edf（#48/#49 上線版本）：每句（多輪情境為每個情境）用全新夾具跑 processEvents，記下回覆、寫入筆數、
// 身體資料、地名服務呼叫、問答/重訓 AI/記餐估算呼叫次數. 之後改版的退路必須逐句重現它；例外是 override 列：
// GTD 7334212e（游/走單字別名問句不再送第三方地名服務）與決策 506208d7（超限重訓句 C30、C32 改回 implausibleWorkoutMessage、0 筆、不落問答），
// observed 照 b083edf 實測、expected 由固定規則產生.
//
// 重錄：`go test ./internal/webhook/ -run 'TestLegacyGolden$' -count=1 -update`（只准在 b083edf 上用；不帶旗標時不寫檔）.
// [F1204-09] override 列預設就比對 expected（T0 的 AI_INTENT_T2 切換已移除）；其他列照舊比對 observed（與 expected 相同）.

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
	// legacyGoldenRowCount 黃金檔與語料恰有的列數；增刪列等於改了 b083edf 快照範圍，要在 b083edf 重錄並經決策.
	// W53–W58 六列是依決策 eb301597 只追加（前 171 列不動），沒有在 b083edf 重錄 [F1208-27][F1208-30].
	// [F1215-67] AW1、AW2 兩列照同一先例只追加（前 177 列不動），observed 取目前 AI 停用管線的實測回覆.
	// [F1221-18] WK1–WK14 十四列同樣只追加，SkipReason 填 legacySkipNoAIOffExit（AI 關閉的行為由 TestWeekCorpusAIOff 逐列比對）.
	// MX1–MX3 三列同樣只追加，AI 關閉的行為由 workout_day_test.go 逐字比對同一句；MX4 的 observed 取目前 AI 停用管線的實測回覆.
	// [F1223-14] EQ1–EQ10、MX5–MX7 十三列同樣只追加，observed 取目前 AI 停用管線的實測回覆.
	legacyGoldenRowCount = 210
	// legacyGoldenOverrideTicket override 列的標記（GTD 7334212e）.
	legacyGoldenOverrideTicket = "7334212e"
	// legacyGoldenQAAnswer 問答 fake 的固定回答.
	legacyGoldenQAAnswer = "助理的回答"
	// legacyGoldenEstimateJSON 記餐估算 fake 的固定成功回答（每句都回同一份）.
	legacyGoldenEstimateJSON = `{"is_food":true,"meal_type":"lunch","foods":[{"name":"紅燒牛肉麵","portion":"1碗","calories":650,"protein_g":32,"carbs_g":80,"fat_g":20}],` +
		`"store":null,"advice":"湯頭偏鹹，記得多喝水"}`
	legacySkipNeedsAIOn = "needs_ai_on"
	legacySkipM19       = "m19_split_unreachable_via_processEvents"
	// legacySkipNoAIOffExit [F1221-18] WK1–WK14 的略過原因.
	legacySkipNoAIOffExit = "AI 關閉的行為由 TestWeekCorpusAIOff 比對"
	legacyAskSetsText     = "我今天深蹲60公斤"
)

// legacySkipDayTests MX1–MX3 的略過原因.
const legacySkipDayTests = "AI 關閉的行為由 TestMidSentenceFutureNoteStillRecords、TestOnlyDonePartRecorded 比對"

// legacyGoldenSkips 在 AI 停用下不成立、不比對的列（M02、M16、M20 前提是 AI 成功或意圖 fake；M19 見 legacySkipM19）.
var legacyGoldenSkips = map[string]string{
	"M02": legacySkipNeedsAIOn,
	"M16": legacySkipNeedsAIOn,
	"M20": legacySkipNeedsAIOn,
	"M19": legacySkipM19,
	"WK1": legacySkipNoAIOffExit, "WK2": legacySkipNoAIOffExit, "WK3": legacySkipNoAIOffExit, "WK4": legacySkipNoAIOffExit,
	"WK5": legacySkipNoAIOffExit, "WK6": legacySkipNoAIOffExit, "WK7": legacySkipNoAIOffExit, "WK8": legacySkipNoAIOffExit,
	"WK9": legacySkipNoAIOffExit, "WK10": legacySkipNoAIOffExit, "WK11": legacySkipNoAIOffExit, "WK12": legacySkipNoAIOffExit,
	"WK13": legacySkipNoAIOffExit, "WK14": legacySkipNoAIOffExit,
	"MX1": legacySkipDayTests, "MX2": legacySkipDayTests, "MX3": legacySkipDayTests,
}

// legacyGoldenOverrideIDs override 集合恰為這四列（7334212e 擴大為「legacy 單打短句原文外送」整類，GTD ca1567e6）：
// A12、A13（游/走 + 數字 + 問句字）與 A3、C03（「我是要你分析」）；判準 = observed 經 stepWeather 的 geocodeBareText 送了地名服務.
var legacyGoldenOverrideIDs = []string{"A3", "A12", "A13", "C03"}

// legacyGoldenStrengthLimitTicket [F1204-26] 超限重訓句 override 列的標記（決策 506208d7）.
const legacyGoldenStrengthLimitTicket = "506208d7"

// legacyGoldenStrengthLimitIDs [F1204-26] 506208d7 的 override 列：C30（1000 公斤）與 C32（單一計時組 2 小時）；b083edf 實測是記 1 分鐘與落問答.
var legacyGoldenStrengthLimitIDs = []string{"C30", "C32"}

// legacyGoldenThirdPersonTicket [F1208-91] AI 停用退路套第三人否決後行為改變的 override 列標記（GTD:d65e7a92、決策 463a596b）；W41 另見 F1208-97（GTD:8eb36315、決策 6756ddbd）.
const legacyGoldenThirdPersonTicket = "d65e7a92"

// legacyGoldenThirdPersonIDs [F1208-91] d65e7a92 的 override 列：W41（體重 70 我男友 30歲，F1208-97 右側歸屬，GTD:8eb36315、決策 6756ddbd）、W55（朋友體重80公斤）與 W57（媽媽身高160）；b083edf 實測是寫進傳訊者資料.
var legacyGoldenThirdPersonIDs = []string{"W41", "W55", "W57"}

// legacyGoldenDayLabelTicket [F1214-17] 回覆標籤改寫成日期後行為改變的 override 列標記（決策 59f65aa5：不是今天的紀錄一律寫日期）.
const legacyGoldenDayLabelTicket = "59f65aa5"

// legacyGoldenDayLabelIDs [F1214-17] 59f65aa5 的 override 列：C01（昨天運動）與 M08（昨天深蹲，多輪）；b083edf 實測回覆寫「昨天的重訓」.
var legacyGoldenDayLabelIDs = []string{"C01", "M08"}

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
	// parent send 用的父 ctx；nil = context.Background()（[F1204-04] 退路測試用它模擬剩餘時間不足）.
	parent context.Context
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
	parent := f.parent
	if parent == nil {
		parent = context.Background()
	}
	f.h.processEvents(parent, webhookBody(t, textEvent(fromUser, text)))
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
	return legacyGoldenRunWith(t, id, text, nil)
}

// legacyGoldenRunWith 同 legacyGoldenRun，但送第一句之前讓 configure 改夾具（[F1204-04] 退路各種觸發用）.
func legacyGoldenRunWith(t *testing.T, id, text string, configure func(*legacyGoldenFixture)) *legacyGoldenObserved {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	if configure != nil {
		configure(f)
	}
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

// legacyGoldenOverrideExpected override 列的 expected 依固定規則產生（不手寫）：observed 的複本，只把地名服務呼叫清單清空.
// 理由（決策 ca1567e6）：只拿掉外送，下游落點（回覆、寫入、問答/AI 次數）不變；夾具的地名 fake 本來就回查不到再往下走.
func legacyGoldenOverrideExpected(t *testing.T, obs *legacyGoldenObserved) *legacyGoldenObserved {
	t.Helper()
	exp := legacyGoldenClone(t, obs)
	exp.GeocoderCalls = []string{}
	return exp
}

// legacyGoldenDayLabelExpected [F1214-17] 59f65aa5 列的 expected 依固定規則產生（不手寫）：observed 的複本，
// 只把回覆裡 nutrition.DayPrefix 產生的「已記錄：昨天的」「已記錄：前天的」換成夾具時鐘（12/3）下的「已記錄：12/2 的」「已記錄：12/1 的」.
func legacyGoldenDayLabelExpected(t *testing.T, obs *legacyGoldenObserved) *legacyGoldenObserved {
	t.Helper()
	exp := legacyGoldenClone(t, obs)
	relabel := strings.NewReplacer("已記錄：昨天的", "已記錄：12/2 的", "已記錄：前天的", "已記錄：12/1 的")
	for i := range exp.Turns {
		for j := range exp.Turns[i].Replies {
			for k := range exp.Turns[i].Replies[j] {
				exp.Turns[i].Replies[j][k].Text = relabel.Replace(exp.Turns[i].Replies[j][k].Text)
			}
		}
	}
	return exp
}

// legacyGoldenStrengthLimitExpected [F1204-26] 506208d7 列的 expected 依固定規則產生（不手寫）：observed 的複本，改成 implausibleWorkoutMessage
// 加 activityQuickReplies 的一則回覆、0 筆、不落問答；重訓 AI 呼叫次數沿用 observed（拒收在 parseStrength 之後）.
func legacyGoldenStrengthLimitExpected(t *testing.T, obs *legacyGoldenObserved) *legacyGoldenObserved {
	t.Helper()
	exp := legacyGoldenClone(t, obs)
	msg := legacyGoldenMsg{Kind: "text", Text: implausibleWorkoutMessage, QuickReplies: []string{}}
	for _, item := range activityQuickReplies() {
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("marshal quick reply: %v", err)
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			t.Fatalf("unmarshal quick reply: %v", err)
		}
		msg.QuickReplies = append(msg.QuickReplies, legacyGoldenQuickItem(generic))
	}
	exp.Turns = []legacyGoldenTurn{{Replies: [][]legacyGoldenMsg{{msg}}}}
	exp.WorkoutWrites = 0
	exp.Workouts = []string{}
	exp.QACalls = 0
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
	// 集合比較（不看 corpus 順序）：A3 A12 A13 C01 C03 C30 C32 W41 M08 W55 W57.
	wantOverrides := slices.Concat(legacyGoldenOverrideIDs, legacyGoldenStrengthLimitIDs, legacyGoldenThirdPersonIDs, legacyGoldenDayLabelIDs)
	slices.Sort(overrides)
	slices.Sort(wantOverrides)
	if !slices.Equal(overrides, wantOverrides) {
		t.Errorf("override ids = %v, want exactly %v", overrides, wantOverrides)
	}
}

// legacyGoldenCheckStrengthLimitRow [F1204-26] 506208d7 列：票號、observed 釘住 b083edf 沒拒收、expected 等於規則產生值.
func legacyGoldenCheckStrengthLimitRow(t *testing.T, row *legacyGoldenRow) {
	t.Helper()
	if row.Override != legacyGoldenStrengthLimitTicket {
		t.Errorf("%s: override = %q, want %q", row.ID, row.Override, legacyGoldenStrengthLimitTicket)
	}
	if row.Observed.WorkoutWrites < 1 && row.Observed.QACalls < 1 {
		t.Errorf("%s: observed must pin that b083edf did not reject (workout_writes>=1 or qa_calls>=1); got %d/%d",
			row.ID, row.Observed.WorkoutWrites, row.Observed.QACalls)
	}
	if diff := legacyGoldenDiff(t, legacyGoldenStrengthLimitExpected(t, row.Observed), row.Expected); diff != "" {
		t.Errorf("%s: expected must equal the rule-generated value from observed: %s", row.ID, diff)
	}
}

// legacyGoldenCheckDayLabelRow [F1214-17] 59f65aa5 列：票號、observed 釘住 b083edf 寫的是「昨天的」、expected 等於規則產生值.
func legacyGoldenCheckDayLabelRow(t *testing.T, row *legacyGoldenRow) {
	t.Helper()
	if row.Override != legacyGoldenDayLabelTicket {
		t.Errorf("%s: override = %q, want %q", row.ID, row.Override, legacyGoldenDayLabelTicket)
	}
	if !strings.Contains(string(legacyGoldenMarshal(t, row.Observed)), "已記錄：昨天的") {
		t.Errorf("%s: observed must pin the b083edf label 已記錄：昨天的", row.ID)
	}
	if diff := legacyGoldenDiff(t, legacyGoldenDayLabelExpected(t, row.Observed), row.Expected); diff != "" {
		t.Errorf("%s: expected must equal the rule-generated value from observed: %s", row.ID, diff)
	}
}

// legacyGoldenCheckThirdPersonRow [F1208-91] d65e7a92 列：票號、observed 釘住 b083edf 把他人數值寫進了傳訊者資料、
// expected 的 profile_changed=false（規則產生）、沒有任何寫入；其餘欄位（回覆、問答次數）以實測為準.
func legacyGoldenCheckThirdPersonRow(t *testing.T, row *legacyGoldenRow) {
	t.Helper()
	if row.Override != legacyGoldenThirdPersonTicket {
		t.Errorf("%s: override = %q, want %q", row.ID, row.Override, legacyGoldenThirdPersonTicket)
	}
	if !row.Observed.ProfileChanged {
		t.Errorf("%s: observed must pin that b083edf wrote the profile (profile_changed=true)", row.ID)
	}
	if row.Expected.ProfileChanged || row.Expected.ProfileAfter != "" || row.Expected.WorkoutWrites != 0 || row.Expected.MealWrites != 0 {
		t.Errorf("%s: expected must carry no write (profile_changed=false, empty profile_after, 0 workout/meal writes); got %+v",
			row.ID, row.Expected)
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
	if slices.Contains(legacyGoldenStrengthLimitIDs, row.ID) {
		legacyGoldenCheckStrengthLimitRow(t, row)
		return
	}
	if slices.Contains(legacyGoldenThirdPersonIDs, row.ID) {
		legacyGoldenCheckThirdPersonRow(t, row)
		return
	}
	if slices.Contains(legacyGoldenDayLabelIDs, row.ID) {
		legacyGoldenCheckDayLabelRow(t, row)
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
	if len(row.Observed.GeocoderCalls) < 1 || len(row.Expected.GeocoderCalls) != 0 {
		t.Errorf("%s: override must pin observed geocoder>=1 and expected geocoder=0; got %d/%d",
			row.ID, len(row.Observed.GeocoderCalls), len(row.Expected.GeocoderCalls))
	}
	// 除地名服務呼叫外，expected 與 observed 逐欄相等.
	obs, exp := legacyGoldenClone(t, row.Observed), legacyGoldenClone(t, row.Expected)
	obs.GeocoderCalls, exp.GeocoderCalls = []string{}, []string{}
	if diff := legacyGoldenDiff(t, obs, exp); diff != "" {
		t.Errorf("%s: override expected must equal observed except geocoder_calls: %s", row.ID, diff)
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
			switch {
			case slices.Contains(legacyGoldenOverrideIDs, c.ID):
				row.Override = legacyGoldenOverrideTicket
				row.Expected = legacyGoldenOverrideExpected(t, obs)
			case slices.Contains(legacyGoldenStrengthLimitIDs, c.ID):
				row.Override = legacyGoldenStrengthLimitTicket
				row.Expected = legacyGoldenStrengthLimitExpected(t, obs)
			case slices.Contains(legacyGoldenDayLabelIDs, c.ID):
				// [F1214-17] 不重錄：observed 是 b083edf 快照，-update 只會把它錄成修後行為.
				t.Fatalf("%s: day-label override rows are hand-filled (never -update)", c.ID)
			case slices.Contains(legacyGoldenThirdPersonIDs, c.ID):
				// [F1208-91] 不重錄：W55、W57 的 expected 以人工取實測後填入，-update 只會把 observed 錄成修後行為.
				t.Fatalf("%s: third-person override rows are hand-filled (never -update)", c.ID)
			default:
				row.Expected = legacyGoldenClone(t, obs)
			}
		}
		rows = append(rows, row)
	}
	if err := os.WriteFile(legacyGoldenFile, legacyGoldenMarshal(t, rows), 0o600); err != nil {
		t.Fatalf("write golden: %v", err)
	}
}

// [F1204-01][F1204-09] 每句語料在 AI 停用下的行為與 b083edf 黃金檔逐欄相同；override 列（7334212e）比 expected（地名服務 0 次），其他列比 observed.
func TestLegacyGolden(t *testing.T) {
	corpus := legacyGoldenLoadCorpus(t)
	if *legacyGoldenUpdate {
		legacyGoldenRecord(t, corpus)
		return
	}
	golden := legacyGoldenLoad(t)
	legacyGoldenCheckStructure(t, corpus, golden)
	// [F1204-30] 語料與黃金檔同步增刪列時，上面兩邊相等的檢查抓不到；列數釘死.
	if len(golden) != legacyGoldenRowCount {
		t.Fatalf("golden has %d rows, want exactly legacyGoldenRowCount=%d (rows added or removed in both files)", len(golden), legacyGoldenRowCount)
	}
	raw, err := os.ReadFile(legacyGoldenFile)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if loc := legacyGoldenDateMark.FindIndex(raw); loc != nil {
		t.Errorf("golden file contains a real date-like mark %q: it would drift tomorrow", raw[loc[0]:loc[1]])
	}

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
			if row.Override != "" {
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
