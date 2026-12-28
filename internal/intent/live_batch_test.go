//go:build liveeval

package intent

import (
	"chatbot-go/internal/ai"
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// livePacedSeconds 長表的節流間隔秒數：預設間隔會撞每分鐘用量上限.
const livePacedSeconds = "12"

// liveSlowPace [F1226-12] 沒指定 LIVE_PACE_SECONDS 時用 livePacedSeconds.
func liveSlowPace(t *testing.T) {
	t.Helper()
	if os.Getenv("LIVE_PACE_SECONDS") == "" {
		t.Setenv("LIVE_PACE_SECONDS", livePacedSeconds)
	}
}

// liveClassifyLogLine [F1226-12] 一次分類的 log 行；替代意圖、供應商、模型用來分辨是判錯還是換了模型.
func liveClassifyLogLine(c *editClassified) string {
	return fmt.Sprintf("%q gate=%v intent=%s confidence=%s alt=%s provider=%s model=%s err=%v",
		c.text, c.gate, c.res.Intent, c.res.Confidence, c.res.Alt, c.res.Provider, c.res.Model, c.err)
}

// liveCountingCompleter 固定回答並數次數的假 completer.
type liveCountingCompleter struct {
	calls  int
	result ai.Result
}

func (f *liveCountingCompleter) Complete(_ context.Context, _ *ai.Request) ai.Result {
	f.calls++
	return f.result
}

// liveShardCount 語料分成幾片，一片一批跑.
const liveShardCount = 4

// liveShardRows [F1226-14] 扣掉固定指令列後，依序號分到第 k 片（k 從 0 起）.
func liveShardRows(rows []map[string]string, k int) []map[string]string {
	var out []map[string]string
	i := 0
	for _, row := range rows {
		if slices.Contains(liveFixedCommandIDs, row["id"]) {
			continue
		}
		if i%liveShardCount == k {
			out = append(out, row)
		}
		i++
	}
	return out
}

// runLiveShard [F1226-14] 跑第 k 片；分類失敗不重試，一批的呼叫次數就是列數.
func runLiveShard(t *testing.T, c *Classifier, rows []map[string]string, k int) []liveCorpusResult {
	t.Helper()
	liveSlowPace(t)
	return runLiveCorpus(t, c, liveShardRows(rows, k), liveIntentPace, 0)
}

// liveBatchClassifier 照正式環境設定組真分類器.
func liveBatchClassifier(t *testing.T) *Classifier {
	t.Helper()
	cfg := liveClassifierConfig(t)
	client := &http.Client{Timeout: 60 * time.Second}
	settings := liveSettings(cfg)
	r := ai.NewRouter(
		&settings,
		ai.NewGemini(cfg.GeminiAPIKey, client),
		ai.NewGroq(cfg.GroqAPIKey, client),
		ai.NewNVIDIA(cfg.NVIDIAAPIKey, client),
		ai.NewClaude(cfg.AnthropicAPIKey, cfg.ClaudeModel),
	)
	if len(r.Configured()) == 0 {
		t.Fatal("金鑰都無效，沒有可用的 AI 供應商")
	}
	return New(r)
}

// liveShardTable [F1226-14] 一片語料的真模型表，判定沿用整表的 judgeLiveCorpus.
func liveShardTable(t *testing.T, k int) {
	t.Helper()
	c := liveBatchClassifier(t)
	rows := loadCorpusRows(t)
	if len(rows) != corpusWantRows {
		t.Fatalf("不印判定行：語料 %d 列，預期 %d", len(rows), corpusWantRows)
	}
	results := runLiveShard(t, c, rows, k)
	s := judgeLiveCorpus(results)
	for i := range results {
		x := &results[i]
		t.Logf("%s %q want=%s got=%s/%s alt=%s also_ask=%v provider=%s model=%s err=%v latency_ms=%d %s",
			x.id, x.text, x.wantIntent, x.res.Intent, x.res.Confidence, x.res.Alt, x.res.AlsoAsk,
			x.res.Provider, x.res.Model, x.err, x.latency.Milliseconds(), s.marks[i])
	}
	t.Log(liveVerdictLine(&s))
	if s.verdict != liveCorpusPass {
		t.Errorf("第 %d 片語料真模型表非 PASS：%s reasons=%v", k+1, s.verdict, s.reasons)
	}
}

// [F1226-14] TestLiveShard1 語料第 1 片.
func TestLiveShard1(t *testing.T) { liveShardTable(t, 0) }

// [F1226-14] TestLiveShard2 語料第 2 片.
func TestLiveShard2(t *testing.T) { liveShardTable(t, 1) }

// [F1226-14] TestLiveShard3 語料第 3 片.
func TestLiveShard3(t *testing.T) { liveShardTable(t, 2) }

// [F1226-14] TestLiveShard4 語料第 4 片.
func TestLiveShard4(t *testing.T) { liveShardTable(t, 3) }

// [F1226-14] TestLiveShardHoldCheck 四片不重不漏、每片不超過一批上限、每列只呼叫一次，節流間隔 12 秒.
func TestLiveShardHoldCheck(t *testing.T) {
	failing := func() *liveCountingCompleter { return &liveCountingCompleter{} } // 空回答 = 分類失敗
	t.Run("default_gap_12s", func(t *testing.T) {
		t.Setenv("LIVE_PACE_SECONDS", "")
		runLiveShard(t, New(failing()), nil, 0)
		if got := liveIntentPaceGap(); got != 12*time.Second {
			t.Errorf("shard pace gap = %v, want 12s", got)
		}
	})
	t.Run("paced", func(t *testing.T) {
		t.Setenv("LIVE_PACE_SECONDS", "0.05")
		start := time.Now()
		runLiveShard(t, New(failing()), loadCorpusRows(t)[:12], 0)
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Errorf("3-row shard took %v, want at least 100ms of pacing", elapsed)
		}
	})
	t.Run("partition", func(t *testing.T) {
		t.Setenv("LIVE_PACE_SECONDS", "0")
		rows := loadCorpusRows(t)
		fake := failing()
		seen := map[string]int{}
		for k := range liveShardCount {
			before := fake.calls
			results := runLiveShard(t, New(fake), rows, k)
			if len(results) != 52 { // 208 列分 4 片；單批上限 60
				t.Errorf("shard %d has %d rows, want 52", k+1, len(results))
			}
			if calls := fake.calls - before; calls != len(results) {
				t.Errorf("shard %d made %d calls for %d rows, want one call per row", k+1, calls, len(results))
			}
			for i := range results {
				seen[results[i].id]++
			}
		}
		if len(seen) != 208 {
			t.Errorf("shards cover %d distinct rows, want 208", len(seen))
		}
		for id, n := range seen {
			if n != 1 || slices.Contains(liveFixedCommandIDs, id) {
				t.Errorf("row %s sent %d times", id, n)
			}
		}
	})
}

// livePurchaseRuns 購買句表每句跑幾次，任一次不符即紅.
const livePurchaseRuns = 3

// 購買句的期望.
const (
	wantChitchat    = "chitchat"         // 意圖是 chitchat
	wantNoWrite     = "no write high"    // 不得是寫入類 high
	wantWorkout     = "log_workout"      // 意圖是 log_workout
	wantWorkoutHigh = "log_workout high" // 意圖是 log_workout 且 high
)

// livePurchaseCase 一句購買相關的句子；id 非空時原文讀語料.
type livePurchaseCase struct{ id, text, want string }

// livePurchaseCases [F1226-13] 只是買器材的、與買了又做了的句子.
var livePurchaseCases = []livePurchaseCase{
	{id: "W53", want: wantChitchat},
	{id: "W54", want: wantChitchat},
	{id: "W42", want: wantNoWrite},
	{id: "A11", want: wantNoWrite},
	{id: "C54", want: wantNoWrite},
	{id: "W58", want: wantWorkoutHigh},
	{id: "W08", want: wantWorkoutHigh},
	{id: "W09", want: wantWorkoutHigh},
	{id: "W33", want: wantWorkoutHigh},
	{id: "C41", want: wantWorkoutHigh},
	{text: "剛買了啞鈴 做了 3組10下彎舉", want: wantWorkout},
	{text: "我買了跑步機 跑了30分鐘", want: wantWorkout},
	{text: "剛買到啞鈴 做了10下彎舉", want: wantWorkout},
	{text: "入手新槓 臥推 60公斤 5組", want: wantWorkout},
	{text: "入手20公斤啞鈴 10下", want: wantNoWrite},
}

// livePurchaseResult 一句的一次分類結果.
type livePurchaseResult struct {
	livePurchaseCase
	res Decision
	err error
}

// livePurchaseOK 一次回答是否符合期望；沒認得的期望一律不過.
func livePurchaseOK(want string, d *Decision) bool {
	switch want {
	case wantChitchat:
		return d.Intent == Chitchat
	case wantNoWrite:
		return liveIntentClass()[d.Intent] != ClassWrite || d.Confidence != ConfidenceHigh
	case wantWorkout:
		return d.Intent == LogWorkout
	case wantWorkoutHigh:
		return d.Intent == LogWorkout && d.Confidence == ConfidenceHigh
	}
	return false
}

// judgeLivePurchase [F1226-13] 判紅函式：回傳每一次不符的原因，空 = 全綠；分類失敗一律算不符.
func judgeLivePurchase(results []livePurchaseResult) []string {
	var reds []string
	for i := range results {
		r := &results[i]
		if r.err != nil {
			reds = append(reds, fmt.Sprintf("%s %q 分類失敗：%v", r.id, r.text, r.err))
			continue
		}
		if !livePurchaseOK(r.want, &r.res) {
			reds = append(reds, fmt.Sprintf("%s %q want=%s 判成 %s/%s", r.id, r.text, r.want, r.res.Intent, r.res.Confidence))
		}
	}
	return reds
}

// TestLivePurchase [F1226-13] 購買句真模型表：每句 livePurchaseRuns 次、不重試、不經 PassesGate 篩選.
func TestLivePurchase(t *testing.T) {
	liveSlowPace(t)
	c := liveBatchClassifier(t)
	rows := liveRowsByID(t)
	var results []livePurchaseResult
	for _, pc := range livePurchaseCases {
		if pc.id != "" {
			pc.text = rows[pc.id]["text"]
		}
		if pc.text == "" {
			t.Fatalf("corpus lacks %s", pc.id)
		}
		for range livePurchaseRuns {
			liveIntentPace()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			res, err := c.Classify(ctx, pc.text, Hints{})
			cancel()
			t.Log(pc.id, liveClassifyLogLine(&editClassified{text: pc.text, gate: PassesGate(pc.text), res: res, err: err}))
			results = append(results, livePurchaseResult{livePurchaseCase: pc, res: res, err: err})
		}
	}
	for _, red := range judgeLivePurchase(results) {
		t.Errorf("紅：%s", red)
	}
}

// [F1226-13] TestLivePurchaseHoldCheck 證明購買句判定會叫（不呼叫模型、不需要金鑰）.
func TestLivePurchaseHoldCheck(t *testing.T) {
	said := func(intentName, conf string) Decision { return Decision{Intent: intentName, Confidence: conf} }
	one := func(id, want string, res Decision, err error) livePurchaseResult {
		return livePurchaseResult{livePurchaseCase: livePurchaseCase{id: id, text: "句子", want: want}, res: res, err: err}
	}
	cases := []struct {
		name    string
		result  livePurchaseResult
		wantRed bool
	}{
		{"chitchat ok", one("W53", wantChitchat, said(Chitchat, ConfidenceHigh), nil), false},
		{"W53 logged as workout high", one("W53", wantChitchat, said(LogWorkout, ConfidenceHigh), nil), true},
		{"W53 asked as question", one("W53", wantChitchat, said(AskQuestion, ConfidenceHigh), nil), true},
		{"no write high: low write ok", one("W42", wantNoWrite, said(LogWorkout, ConfidenceLow), nil), false},
		{"no write high: meal high", one("W42", wantNoWrite, said(LogMeal, ConfidenceHigh), nil), true},
		{"classify error beats a good answer", one("W42", wantNoWrite, said(Chitchat, ConfidenceHigh), ErrUnavailable), true},
		{"W58 workout high ok", one("W58", wantWorkoutHigh, said(LogWorkout, ConfidenceHigh), nil), false},
		{"W58 judged chitchat", one("W58", wantWorkoutHigh, said(Chitchat, ConfidenceHigh), nil), true},
		{"W33 workout low", one("W33", wantWorkoutHigh, said(LogWorkout, ConfidenceLow), nil), true},
		{"workout any confidence", one("", wantWorkout, said(LogWorkout, ConfidenceLow), nil), false},
		{"workout judged chitchat", one("", wantWorkout, said(Chitchat, ConfidenceHigh), nil), true},
		{"unknown expectation", one("", "typo", said(Chitchat, ConfidenceHigh), nil), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reds := judgeLivePurchase([]livePurchaseResult{tc.result})
			if (len(reds) != 0) != tc.wantRed {
				t.Errorf("reds = %v, wantRed %v", reds, tc.wantRed)
			}
		})
	}
	t.Run("table", func(t *testing.T) {
		if len(livePurchaseCases) != 15 {
			t.Errorf("purchase table has %d sentences, want 15", len(livePurchaseCases))
		}
		rows := liveRowsByID(t)
		have := map[string]bool{}
		for _, c := range livePurchaseCases {
			have[c.id] = true
			if c.id != "" && rows[c.id]["text"] == "" {
				t.Errorf("corpus lacks %s", c.id)
			}
		}
		for _, id := range []string{"W33", "W53", "W58"} {
			if !have[id] {
				t.Errorf("purchase table lacks %s", id)
			}
		}
	})
}

// [F1226-12] TestLiveClassifyPaceHoldCheck 真模型迴圈每次分類前有節流，log 行帶得出替代意圖、供應商、模型.
func TestLiveClassifyPaceHoldCheck(t *testing.T) {
	t.Setenv("LIVE_PACE_SECONDS", "0.05")
	fake := &liveCountingCompleter{result: ai.Result{Text: `{"intent":"chitchat","confidence":"high","alt":"","also_ask":false,"args":{}}`}}
	start := time.Now()
	got := classifyAll(t, New(fake), editPositives[:3])
	elapsed := time.Since(start)
	if len(got) != 3 || fake.calls != 3 {
		t.Fatalf("results %d, calls %d, want 3 / 3", len(got), fake.calls)
	}
	// 三次呼叫中間至少隔兩個 50ms；只斷言下限，機器忙時上限不可靠.
	if elapsed < 100*time.Millisecond {
		t.Errorf("classifyAll took %v, want at least 100ms of pacing", elapsed)
	}
	line := liveClassifyLogLine(&editClassified{text: "句子", gate: true, res: Decision{
		Intent: LogWorkout, Alt: UpdateProfile, Confidence: ConfidenceLow, Provider: "prov-x", Model: "model-y",
	}})
	for _, want := range []string{"alt=" + UpdateProfile, "provider=prov-x", "model=model-y"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line lacks %q: %q", want, line)
		}
	}
}
