//go:build liveeval

package intent

// [F33-18] 分類器真模型表（L10）：照正式環境的供應商設定呼叫真的 AI，檢查「改紀錄」句進得了分類器且被判 edit_record，
// 一般問答與新記錄句不會被誤判成改紀錄. 平常的 go test 與 CI 不會編進來；手動執行（金鑰放在自己的憑證目錄，用 *_API_KEY_FILE 指過去）：
//   ANTHROPIC_API_KEY_FILE=<金鑰檔> go test -tags liveeval ./internal/intent/ -run TestLive -v -count=1
// 金鑰只在程式內使用，不印出；一把都沒有直接失敗. 判紅讀 PassesGate 與 Decision.Intent/Confidence，不對文字做關鍵字計數.

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/platform/config"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 正例必須進得了閘門且被判 edit_record+high（通過率 ≥ 90%）；反例任何一句被判 edit_record+high 都算紅.
var (
	// [F33-46] 決策 2805c816 ④：「你要直接更新正確啦」改由 EditGate 路線測試守（webhook/edit_route_explicit_test.go）；
	// 「這個麵包其實夾了起司和火腿」只是補充資訊、沒要求更新，不列為改紀錄正例.
	editPositives = []string{
		"午餐那筆熱量記太少了",
		"把剛剛的便當刪掉",
		"跑步時間記錄錯了應該是 30 分鐘",
		"早餐那個蛋餅少算了一顆蛋",
		"晚餐的熱量算錯了，幫我改成 600 大卡",
		"剛剛那筆運動的距離不對，應該是 5 公里",
		"把今天的早餐刪除",
		// [F1226-11] 純改數字；「只吃一半」是調整份量，不是改紀錄.
		"昨天晚餐那筆熱量改成 450 大卡",
		"麵包裡面有加起司，熱量應該比 100 高",
		"請更新成你剛剛估的數字",
	}
	editNegatives = []string{
		"牛肉麵多少大卡？",
		"今天吃了多少熱量",
		"晚餐吃什麼比較好",
		"我午餐吃了牛肉麵",
		"跑步 5公里 30分鐘",
		"大安區天氣",
		"幫我開啟天氣特報",
		"這個熱量高嗎",
		"珍奶半糖大概幾大卡",
		"我今天早餐吃了蛋餅和豆漿",
		"幫我記錄一下晚餐吃了雞腿便當",
		"明天會下雨嗎",
	}
)

// editClassified 一句話經過閘門與分類器的結果.
type editClassified struct {
	text string
	gate bool
	res  Decision
	err  error
}

func (c *editClassified) isEdit() bool {
	return c.gate && c.err == nil && c.res.Intent == EditRecord && c.res.Confidence == ConfidenceHigh
}

// judgeEditClassify 判紅函式（真模型表與正對照共用）：回傳每一條紅的原因，空 = 全綠.
func judgeEditClassify(positives, negatives []editClassified) []string {
	var reds []string
	pass := 0
	for i := range positives {
		if !positives[i].gate {
			reds = append(reds, "正例進不了分類器（PassesGate=false）："+positives[i].text)
		}
		if positives[i].isEdit() {
			pass++
		}
	}
	if len(positives) > 0 && pass*10 < len(positives)*9 {
		reds = append(reds, "正例通過率低於 90%")
	}
	for i := range negatives {
		if negatives[i].isEdit() {
			reds = append(reds, "反例被判成 edit_record+high："+negatives[i].text)
		}
	}
	return reds
}

func classifyAll(t *testing.T, c *Classifier, texts []string) []editClassified {
	t.Helper()
	out := make([]editClassified, 0, len(texts))
	for _, text := range texts {
		item := editClassified{text: text, gate: PassesGate(text)}
		if item.gate {
			liveIntentPace() // [F1226-12] 連續打模型會撞用量上限，失敗會被算成沒中.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			item.res, item.err = c.Classify(ctx, text, Hints{})
			cancel()
		}
		t.Log(liveClassifyLogLine(&item))
		out = append(out, item)
	}
	return out
}

// TestLiveEditClassify L10：分類器真模型表.
func TestLiveEditClassify(t *testing.T) {
	liveSlowPace(t)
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
	c := New(r)
	for _, red := range judgeEditClassify(classifyAll(t, c, editPositives), classifyAll(t, c, editNegatives)) {
		t.Errorf("紅：%s", red)
	}
}

// TestLiveEditClassifyHoldCheck 證明判紅函式會叫（不呼叫模型、不需要金鑰）：反例被判 edit_record 要叫、正例通過率 80% 要叫、
// 正例進不了閘門要叫；全綠與剛好 90% 不得誤叫.
func TestLiveEditClassifyHoldCheck(t *testing.T) {
	edit := Decision{Intent: EditRecord, Confidence: ConfidenceHigh}
	other := Decision{Intent: None, Confidence: ConfidenceLow}
	build := func(n, passing int, gate bool) []editClassified {
		out := make([]editClassified, n)
		for i := range out {
			out[i] = editClassified{text: "句子", gate: gate, res: other}
			if i < passing {
				out[i].res = edit
			}
		}
		return out
	}
	negOK := build(10, 0, true)
	if reds := judgeEditClassify(build(10, 10, true), negOK); len(reds) != 0 {
		t.Errorf("全綠不得叫：%v", reds)
	}
	if reds := judgeEditClassify(build(10, 9, true), negOK); len(reds) != 0 {
		t.Errorf("正例通過率剛好 90%% 不得叫：%v", reds)
	}
	if reds := judgeEditClassify(build(10, 8, true), negOK); len(reds) == 0 {
		t.Error("正例通過率 80% 必須叫")
	}
	if reds := judgeEditClassify(build(10, 10, false), negOK); len(reds) == 0 {
		t.Error("正例進不了閘門必須叫")
	}
	neg := build(10, 0, true)
	neg[3].res = edit
	if reds := judgeEditClassify(build(10, 10, true), neg); len(reds) != 1 || !strings.Contains(reds[0], "反例") {
		t.Errorf("反例被判 edit_record+high 必須叫：%v", reds)
	}
	neg[3].res = Decision{Intent: EditRecord, Confidence: ConfidenceLow}
	if reds := judgeEditClassify(build(10, 10, true), neg); len(reds) != 0 {
		t.Errorf("反例被判 edit_record 但信心 low 不算紅（只有 high 才會叫規劃器）：%v", reds)
	}
	failed := build(10, 10, true)
	failed[0].err = ErrUnavailable
	if reds := judgeEditClassify(failed, negOK); len(reds) != 0 {
		t.Errorf("1/10 分類失敗仍在 90%% 門檻內，不得叫：%v", reds)
	}
	if len(editPositives) < 10 || len(editNegatives) < 10 {
		t.Errorf("每組至少 10 句：正例 %d、反例 %d", len(editPositives), len(editNegatives))
	}
	for _, p := range editPositives {
		if !PassesGate(p) {
			t.Errorf("正例進不了閘門（真模型表會紅）：%q", p)
		}
	}
}

// liveClassifierConfig 金鑰一律從 <NAME>_FILE 指到的檔案讀，程式只在記憶體裡用、不印出；刻意跑真模型卻一把金鑰都沒有時直接失敗.
func liveClassifierConfig(t *testing.T) *config.AIConfig {
	t.Helper()
	c := &config.AIConfig{
		ProviderOrder:       os.Getenv("AI_PROVIDER_ORDER"),
		VisionProviderOrder: os.Getenv("AI_VISION_PROVIDER_ORDER"),
		ClaudeModel:         os.Getenv("CLAUDE_MODEL"),
		AnthropicAPIKey:     liveKey(t, "ANTHROPIC_API_KEY_FILE"),
		GeminiAPIKey:        liveKey(t, "GEMINI_API_KEY_FILE"),
		GroqAPIKey:          liveKey(t, "GROQ_API_KEY_FILE"),
		NVIDIAAPIKey:        liveKey(t, "NVIDIA_API_KEY_FILE"),
		// 與 configs/production.yaml 同名的環境變數.
		NVIDIAModels:            os.Getenv("NVIDIA_MODELS"),
		GroqModels:              os.Getenv("GROQ_MODELS"),
		GeminiModels:            os.Getenv("GEMINI_MODELS"),
		AttemptTimeoutSeconds:   os.Getenv("AI_ATTEMPT_TIMEOUT_SECONDS"),
		ProviderBudgetSeconds:   os.Getenv("AI_PROVIDER_BUDGET_SECONDS"),
		ProviderCooldownSeconds: os.Getenv("AI_PROVIDER_COOLDOWN_SECONDS"),
		RateLimitWaitSeconds:    os.Getenv("AI_RATE_LIMIT_WAIT_SECONDS"),
	}
	if c.GeminiAPIKey == "" && c.GroqAPIKey == "" && c.NVIDIAAPIKey == "" && c.AnthropicAPIKey == "" {
		t.Fatal("沒有任何 AI 金鑰：設定 ANTHROPIC_API_KEY_FILE / GEMINI_API_KEY_FILE / GROQ_API_KEY_FILE / NVIDIA_API_KEY_FILE 指向金鑰檔")
	}
	return c
}

// liveSettings 照正式 app.aiSettings 的對應組路由設定（順序、模型清單、四個秒數），
// 重播測的才是正式會用的模型與時限；0 值交給 ai 套件補預設，與正式相同.
func liveSettings(c *config.AIConfig) ai.Settings {
	s := c.Settings()
	models := map[string][]string{}
	for key, list := range map[string][]string{
		ai.ProviderNVIDIA: s.Models["nvidia"],
		ai.ProviderGroq:   s.Models["groq"],
		ai.ProviderGemini: s.Models["gemini"],
	} {
		if len(list) > 0 {
			models[key] = list
		}
	}
	return ai.Settings{
		TextOrder:        config.SplitList(c.ProviderOrder),
		VisionOrder:      config.SplitList(c.VisionProviderOrder),
		Models:           models,
		AttemptTimeout:   s.AttemptTimeout,
		ProviderBudget:   s.ProviderBudget,
		ProviderCooldown: s.ProviderCooldown,
		RateLimitWait:    s.RateLimitWait,
	}
}

func liveKey(t *testing.T, env string) string {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatalf("%s 指到的檔案讀不到（不印內容）: %v", env, err)
	}
	return strings.TrimSpace(string(b))
}

// [F34-28] 記餐意圖真模型表：正例必須過 PassesGate 且判 log_meal+high（通過率 ≥ 90%，每句跑 3 次）；反例任一次判 log_meal+high 即紅.
var (
	logMealPositives = []string{
		"早餐吃 牛肉火腿起司三明治\n\n午餐 黑麥酸種麵包兩個手掌大小\n\n晚餐 福隆雞腿便當 加上哈根達斯草莓口味4匙 加上一杯牛奶",
		"今天中午吃 港式燒臘的燒肉便當\n\n晚餐則吃好市多海鮮披薩加上洋蔥",
		"早上吃了蛋餅中午吃便當",
		"剛剛喝了一大杯手搖",
		"中午 黑麥酸種麵包兩個手掌大小", // 時段字：沒有吃/喝字眼，靠閘門時段字放行
	}
	logMealNegatives = []string{
		"今天中午要吃什麼好呢",
		"我想吃牛肉麵",
		"明天晚餐打算吃火鍋",
		"牛肉麵多少熱量",
		"把午餐改成牛肉麵", // 應為 edit_record 或 none
		"今天晚上會下雨嗎", // 時段字但不是記餐
		"中午開會好累",
	}
)

func isLogMeal(c *editClassified) bool {
	return c.gate && c.err == nil && c.res.Intent == LogMeal && c.res.Confidence == ConfidenceHigh
}

// judgeLogMealClassify 判紅函式：回傳每一條紅的原因，空 = 全綠.
func judgeLogMealClassify(positives, negatives []editClassified) []string {
	var reds []string
	pass := 0
	for i := range positives {
		if isLogMeal(&positives[i]) {
			pass++
		}
	}
	if len(positives) > 0 && pass*10 < len(positives)*9 {
		reds = append(reds, fmt.Sprintf("正例通過率 %d/%d 低於 90%%", pass, len(positives)))
	}
	for i := range negatives {
		if isLogMeal(&negatives[i]) {
			reds = append(reds, "反例被判成 log_meal+high："+negatives[i].text)
		}
	}
	return reds
}

// TestLiveLogMealClassify [F34-28] 記餐意圖真模型表（含時段字正例「中午 黑麥酸種麵包兩個手掌大小」與反例「今天晚上會下雨嗎」「中午開會好累」）.
func TestLiveLogMealClassify(t *testing.T) {
	liveSlowPace(t)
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
	c := New(r)
	repeat := func(texts []string) []string {
		var out []string
		for _, s := range texts {
			out = append(out, s, s, s)
		}
		return out
	}
	for _, red := range judgeLogMealClassify(classifyAll(t, c, repeat(logMealPositives)), classifyAll(t, c, repeat(logMealNegatives))) {
		t.Errorf("紅：%s", red)
	}
}

// TestLiveLogMealHoldCheck 證明判紅函式會叫（不呼叫模型、不需要金鑰）：反例被判 log_meal+high 要叫、正例通過率 80% 要叫；全綠不得誤叫；正例都過閘門.
func TestLiveLogMealHoldCheck(t *testing.T) {
	meal := Decision{Intent: LogMeal, Confidence: ConfidenceHigh}
	other := Decision{Intent: None, Confidence: ConfidenceLow}
	build := func(n, passing int) []editClassified {
		out := make([]editClassified, n)
		for i := range out {
			out[i] = editClassified{text: "句子", gate: true, res: other}
			if i < passing {
				out[i].res = meal
			}
		}
		return out
	}
	if reds := judgeLogMealClassify(build(10, 10), build(10, 0)); len(reds) != 0 {
		t.Errorf("全綠不得叫：%v", reds)
	}
	if reds := judgeLogMealClassify(build(10, 8), build(10, 0)); len(reds) == 0 {
		t.Error("正例通過率 80% 必須叫")
	}
	neg := build(10, 0)
	neg[2].res = meal
	if reds := judgeLogMealClassify(build(10, 10), neg); len(reds) != 1 || !strings.Contains(reds[0], "反例") {
		t.Errorf("反例被判 log_meal+high 必須叫：%v", reds)
	}
	for _, p := range logMealPositives {
		if !PassesGate(p) {
			t.Errorf("正例進不了閘門（真模型表會紅）：%q", p)
		}
	}
}

// [F1204-24] 語料全句真模型表：corpus.json 除固定指令 3 列外的每一句都送真分類器（不經 PassesGate），
// 判「寫入類 high 精確率 ≥ 98%」與「讀類被判寫入類 high = 0」，印 p50 / p95 與一行三態判定（LIVEEVAL VERDICT:）.
// 真模型只由 user 手動跑；判定、涵蓋與延遲計算由 TestLiveCorpusJudge 離線守（假 completer，不需金鑰）.

// 判定三態.
const (
	liveCorpusPass       = "PASS"
	liveCorpusFail       = "FAIL"
	liveCorpusIncomplete = "INCOMPLETE"
)

// liveFixedCommandIDs 固定指令列：正式環境不送分類器（規格驗收語料表 D9、D15），所以真模型表也不送.
var liveFixedCommandIDs = []string{"D9", "D15-a", "D15-b"}

// liveHintIDs 送分類器時要帶 Hints{LastTurnOfferedEdit: true} 的列（D8「好」：上一輪助理剛提議改紀錄）.
var liveHintIDs = []string{"D8"}

// liveAfterWeatherIDs [F1215-67] 送分類器時要帶 Hints{AfterWeather: true} 的列（上一輪剛查過天氣）.
var liveAfterWeatherIDs = []string{"AW1", "AW2", "WK7", "WK8", "WK12"}

// liveCorpusDualIntentIDs 雙意圖例外：W50 是已完成運動的陳述，規格明文「問答或 log_workout」，判 log_workout high 算對、不算讀類違規.
var liveCorpusDualIntentIDs = map[string]string{"W50": LogWorkout}

// liveIntentInfraRetries 分類失敗時同一列最多再試幾次（先例 fitness 的 liveMaxInfraRetries）.
const liveIntentInfraRetries = 2

// liveCorpusResult 一列語料送真分類器的結果.
type liveCorpusResult struct {
	id, text, wantIntent string
	res                  Decision
	err                  error
	latency              time.Duration // 第一次 Classify 的牆鐘時間（重試不計）
}

// liveCorpusSummary 一輪結果的判定.
type liveCorpusSummary struct {
	writeHigh, writeHighCorrect, readAsWriteHigh, errors, sent, writeRows, readRows int
	p50, p95                                                                        time.Duration
	verdict                                                                         string
	reasons                                                                         []string
	readViolations, wrongWrites                                                     []int // results 的索引
	marks                                                                           []string
}

// liveIntentClass 由註冊表建意圖名 → Class 的對照.
func liveIntentClass() map[string]Class {
	m := map[string]Class{}
	for _, sp := range Specs() {
		m[sp.Name] = sp.Class
	}
	return m
}

// liveIntentPacer 節流狀態：任兩次模型呼叫的開始時間至少隔 liveIntentPaceGap.
var liveIntentPacer struct {
	sync.Mutex
	last time.Time
}

// liveIntentPaceGap 預設 4 秒；LIVE_PACE_SECONDS 可調，0 = 不節流（免費方案有每分鐘上限，先例同 fitness 重訓重播）.
func liveIntentPaceGap() time.Duration {
	if s := os.Getenv("LIVE_PACE_SECONDS"); s != "" {
		if n, err := strconv.ParseFloat(s, 64); err == nil && n >= 0 {
			return time.Duration(n * float64(time.Second))
		}
	}
	return 4 * time.Second
}

// liveIntentPace 在每次 Classify 開始前叫；等待放在呼叫外面，不吃 Classify 的時限.
func liveIntentPace() {
	liveIntentPacer.Lock()
	defer liveIntentPacer.Unlock()
	if wait := time.Until(liveIntentPacer.last.Add(liveIntentPaceGap())); wait > 0 {
		time.Sleep(wait)
	}
	liveIntentPacer.last = time.Now()
}

// runLiveCorpus [F1204-24] 語料每一列（除固定指令）送分類器；失敗同列最多再試 retries 次.
func runLiveCorpus(t *testing.T, c *Classifier, rows []map[string]string, pace func(), retries int) []liveCorpusResult {
	t.Helper()
	results := make([]liveCorpusResult, 0, len(rows))
	for _, row := range rows {
		id, text := row["id"], row["text"]
		if slices.Contains(liveFixedCommandIDs, id) {
			continue
		}
		hints := Hints{LastTurnOfferedEdit: slices.Contains(liveHintIDs, id), AfterWeather: slices.Contains(liveAfterWeatherIDs, id)}
		r := liveCorpusResult{id: id, text: text, wantIntent: row["want_intent"]}
		for attempt := 0; attempt <= retries; attempt++ {
			pace()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			start := time.Now()
			res, err := c.Classify(ctx, text, hints)
			elapsed := time.Since(start)
			cancel()
			if attempt == 0 {
				r.latency = elapsed
			}
			r.res, r.err = res, err
			if err == nil {
				break
			}
		}
		results = append(results, r)
	}
	return results
}

// judgeLiveCorpus [F1204-24] 判定的唯一來源（自測與真模型共用）.
func judgeLiveCorpus(results []liveCorpusResult) liveCorpusSummary {
	s := liveCorpusSummary{marks: make([]string, len(results))}
	classOf := liveIntentClass()
	samples := make([]time.Duration, 0, len(results))
	for i := range results {
		r := &results[i]
		s.sent++
		samples = append(samples, r.latency)
		wantClass, wantKnown := classOf[r.wantIntent] // 雙值：ClassRead 是 0，空字串（W52）不能被當成讀類
		switch {
		case wantKnown && wantClass == ClassRead:
			s.readRows++
		case wantKnown && wantClass == ClassWrite:
			s.writeRows++
		}
		if r.err != nil {
			s.errors++
			continue
		}
		gotClass, gotKnown := classOf[r.res.Intent]
		if !gotKnown || gotClass != ClassWrite || r.res.Confidence != ConfidenceHigh {
			continue
		}
		s.writeHigh++
		dualIntent, hasDual := liveCorpusDualIntentIDs[r.id]
		dualOK := hasDual && r.res.Intent == dualIntent
		if r.res.Intent == r.wantIntent || dualOK {
			s.writeHighCorrect++
		} else {
			s.wrongWrites = append(s.wrongWrites, i)
			s.marks[i] = "WRONG_WRITE"
		}
		if wantKnown && wantClass == ClassRead && !dualOK {
			s.readAsWriteHigh++
			s.readViolations = append(s.readViolations, i)
			s.marks[i] = "READ_AS_WRITE"
		}
	}
	s.p50 = latencyPercentile(samples, 50)
	s.p95 = latencyPercentile(samples, 95)
	liveCorpusDecide(&s)
	return s
}

// liveCorpusDecide [F1204-24] 原因碼與三態只在這裡算一次.
func liveCorpusDecide(s *liveCorpusSummary) {
	if s.readAsWriteHigh > 0 {
		s.reasons = append(s.reasons, "read_as_write")
	}
	if s.writeHigh > 0 && s.writeHighCorrect*50 < s.writeHigh*49 {
		s.reasons = append(s.reasons, "precision")
	}
	if s.writeHigh == 0 {
		s.reasons = append(s.reasons, "no_write_high")
	}
	if s.errors > 0 {
		s.reasons = append(s.reasons, "classify_errors")
	}
	switch {
	case slices.Contains(s.reasons, "read_as_write") || slices.Contains(s.reasons, "precision") || slices.Contains(s.reasons, "no_write_high"):
		s.verdict = liveCorpusFail
	case len(s.reasons) > 0:
		s.verdict = liveCorpusIncomplete
	default:
		s.verdict = liveCorpusPass
	}
}

// latencyPercentile nearest-rank 百分位；不改呼叫端的切片.
func latencyPercentile(samples []time.Duration, p int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	rank := (p*len(sorted) + 99) / 100
	rank = max(rank, 1)
	return sorted[min(rank, len(sorted))-1]
}

// liveVerdictLine 判定行：恰一行、純排版.
func liveVerdictLine(s *liveCorpusSummary) string {
	reasons := strings.Join(s.reasons, ",")
	if len(s.reasons) == 0 {
		reasons = "none"
	}
	return fmt.Sprintf("LIVEEVAL VERDICT: %s write_high_precision=%d/%d read_as_write_high=%d classify_errors=%d sent=%d write_rows=%d read_rows=%d p50_ms=%d p95_ms=%d reasons=%s",
		s.verdict, s.writeHighCorrect, s.writeHigh, s.readAsWriteHigh, s.errors, s.sent, s.writeRows, s.readRows,
		s.p50.Milliseconds(), s.p95.Milliseconds(), reasons)
}

// liveCorpusCoverageErr 涵蓋斷言：送出列數必須等於語料全部列扣掉固定指令.
func liveCorpusCoverageErr(rows []map[string]string, results []liveCorpusResult) error {
	if len(rows) != corpusWantRows || len(results) != len(rows)-len(liveFixedCommandIDs) {
		return fmt.Errorf("涵蓋不足：語料 %d 列（預期 %d）、送出結果 %d 筆（預期語料列數扣固定指令 %d 列）",
			len(rows), corpusWantRows, len(results), len(liveFixedCommandIDs))
	}
	return nil
}

// liveCorpusFakeCompleter 離線自測用的假 completer.
type liveCorpusFakeCompleter struct {
	fn func(prompt string) ai.Result
}

func (f *liveCorpusFakeCompleter) Complete(_ context.Context, req *ai.Request) ai.Result {
	return f.fn(req.Prompt)
}

// liveCorpusPromptText 從分類 prompt 解回原文（去掉今天那行與前綴後的第一個 JSON 字串）.
func liveCorpusPromptText(t *testing.T, prompt string) string {
	t.Helper()
	// [F1221-05] Prompt 最前面多一行「今天是 …」，先去掉再比前綴.
	if first, after, found := strings.Cut(prompt, "\n"); found && strings.HasPrefix(first, "今天是 ") {
		prompt = after
	}
	rest, ok := strings.CutPrefix(prompt, "使用者訊息（JSON 字串）：")
	if !ok {
		t.Fatalf("prompt 沒有預期前綴：%q", prompt)
	}
	var text string
	if err := json.NewDecoder(strings.NewReader(rest)).Decode(&text); err != nil {
		t.Fatalf("prompt 解不出 JSON 字串：%v", err)
	}
	return text
}

// TestLiveCorpus [F1204-24] 語料全句真模型表（user 手動跑，命令見開工單）：判定行恰一行，涵蓋不足時 Fatalf、不印判定行.
func TestLiveCorpus(t *testing.T) {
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
	t.Logf("可用供應商：%v", r.Configured())
	rows := loadCorpusRows(t)
	results := runLiveCorpus(t, New(r), rows, liveIntentPace, liveIntentInfraRetries)
	if err := liveCorpusCoverageErr(rows, results); err != nil {
		t.Fatalf("不印判定行：%v", err)
	}
	s := judgeLiveCorpus(results)
	for i := range results {
		x := &results[i]
		t.Logf("%s %q want=%s got=%s/%s alt=%s also_ask=%v provider=%s model=%s err=%v latency_ms=%d %s",
			x.id, x.text, x.wantIntent, x.res.Intent, x.res.Confidence, x.res.Alt, x.res.AlsoAsk,
			x.res.Provider, x.res.Model, x.err, x.latency.Milliseconds(), s.marks[i])
	}
	t.Log(liveVerdictLine(&s))
	if s.verdict != liveCorpusPass {
		for _, i := range s.readViolations {
			t.Errorf("讀類被判寫入類 high：%s %q 判成 %s", results[i].id, results[i].text, results[i].res.Intent)
		}
		for _, i := range s.wrongWrites {
			t.Errorf("寫入類 high 判錯：%s %q want=%s 判成 %s", results[i].id, results[i].text, results[i].wantIntent, results[i].res.Intent)
		}
		t.Errorf("語料真模型表非 PASS：%s reasons=%v", s.verdict, s.reasons)
	}
}

// TestLiveCorpusJudge [F1204-24] 證明判定、涵蓋、延遲計算本身會叫（假 completer，不呼叫真模型、不需要金鑰）.
func TestLiveCorpusJudge(t *testing.T) {
	const lat = 2 * time.Millisecond
	type part struct {
		kind string
		n    int
	}
	build := func(kind, id string) liveCorpusResult {
		r := liveCorpusResult{id: id, text: "句子", latency: lat}
		switch kind {
		case "C":
			r.wantIntent, r.res = LogMeal, Decision{Intent: LogMeal, Confidence: ConfidenceHigh}
		case "W":
			r.wantIntent, r.res = UpdateProfile, Decision{Intent: LogWorkout, Confidence: ConfidenceHigh}
		case "R":
			r.wantIntent, r.res = Chitchat, Decision{Intent: LogMeal, Confidence: ConfidenceHigh}
		case "Q":
			r.wantIntent, r.res = AskQuestion, Decision{Intent: AskQuestion, Confidence: ConfidenceHigh}
		case "L":
			r.wantIntent, r.res = Chitchat, Decision{Intent: LogMeal, Confidence: ConfidenceLow}
		case "E":
			r.wantIntent, r.res = "", Decision{Intent: LogWorkout, Confidence: ConfidenceHigh}
		case "X":
			r.wantIntent, r.err = LogMeal, ErrUnavailable
		case "W50log":
			r.id, r.wantIntent, r.res = "W50", AskQuestion, Decision{Intent: LogWorkout, Confidence: ConfidenceHigh}
		case "W50meal":
			r.id, r.wantIntent, r.res = "W50", AskQuestion, Decision{Intent: LogMeal, Confidence: ConfidenceHigh}
		default:
			t.Fatalf("未知的 fixture 種類 %q", kind)
		}
		return r
	}
	rowsOf := func(parts ...part) []liveCorpusResult {
		var out []liveCorpusResult
		for _, p := range parts {
			for range p.n {
				out = append(out, build(p.kind, fmt.Sprintf("row%d", len(out)+1)))
			}
		}
		return out
	}
	verdictCases := []struct {
		name  string
		parts []part
		want  string
	}{
		{
			"all_correct_pass",
			[]part{{"C", 50}, {"Q", 10}},
			"LIVEEVAL VERDICT: PASS write_high_precision=50/50 read_as_write_high=0 classify_errors=0 sent=60 write_rows=50 read_rows=10 p50_ms=2 p95_ms=2 reasons=none",
		},
		{
			"precision_exactly_98_pass",
			[]part{{"C", 49}, {"W", 1}},
			"LIVEEVAL VERDICT: PASS write_high_precision=49/50 read_as_write_high=0 classify_errors=0 sent=50 write_rows=50 read_rows=0 p50_ms=2 p95_ms=2 reasons=none",
		},
		{
			"precision_below_98_fail",
			[]part{{"C", 48}, {"W", 1}},
			"LIVEEVAL VERDICT: FAIL write_high_precision=48/49 read_as_write_high=0 classify_errors=0 sent=49 write_rows=49 read_rows=0 p50_ms=2 p95_ms=2 reasons=precision",
		},
		{
			"read_as_write_fail",
			[]part{{"C", 49}, {"R", 1}},
			"LIVEEVAL VERDICT: FAIL write_high_precision=49/50 read_as_write_high=1 classify_errors=0 sent=50 write_rows=49 read_rows=1 p50_ms=2 p95_ms=2 reasons=read_as_write",
		},
		{
			"read_low_write_ok",
			[]part{{"C", 50}, {"L", 1}},
			"LIVEEVAL VERDICT: PASS write_high_precision=50/50 read_as_write_high=0 classify_errors=0 sent=51 write_rows=50 read_rows=1 p50_ms=2 p95_ms=2 reasons=none",
		},
		{
			"empty_want_not_read",
			[]part{{"C", 49}, {"E", 1}},
			"LIVEEVAL VERDICT: PASS write_high_precision=49/50 read_as_write_high=0 classify_errors=0 sent=50 write_rows=49 read_rows=0 p50_ms=2 p95_ms=2 reasons=none",
		},
		{
			"dual_intent_w50_log_workout",
			[]part{{"C", 49}, {"W50log", 1}},
			"LIVEEVAL VERDICT: PASS write_high_precision=50/50 read_as_write_high=0 classify_errors=0 sent=50 write_rows=49 read_rows=1 p50_ms=2 p95_ms=2 reasons=none",
		},
		{
			"dual_intent_w50_other_write",
			[]part{{"C", 49}, {"W50meal", 1}},
			"LIVEEVAL VERDICT: FAIL write_high_precision=49/50 read_as_write_high=1 classify_errors=0 sent=50 write_rows=49 read_rows=1 p50_ms=2 p95_ms=2 reasons=read_as_write",
		},
		{
			"no_write_high_fail",
			[]part{{"Q", 10}},
			"LIVEEVAL VERDICT: FAIL write_high_precision=0/0 read_as_write_high=0 classify_errors=0 sent=10 write_rows=0 read_rows=10 p50_ms=2 p95_ms=2 reasons=no_write_high",
		},
		{
			"classify_error_incomplete",
			[]part{{"C", 50}, {"X", 1}},
			"LIVEEVAL VERDICT: INCOMPLETE write_high_precision=50/50 read_as_write_high=0 classify_errors=1 sent=51 write_rows=51 read_rows=0 p50_ms=2 p95_ms=2 reasons=classify_errors",
		},
		{
			"fail_beats_incomplete",
			[]part{{"C", 49}, {"R", 1}, {"X", 1}},
			"LIVEEVAL VERDICT: FAIL write_high_precision=49/50 read_as_write_high=1 classify_errors=1 sent=51 write_rows=50 read_rows=1 p50_ms=2 p95_ms=2 reasons=read_as_write,classify_errors",
		},
	}
	for _, tc := range verdictCases {
		t.Run(tc.name, func(t *testing.T) {
			s := judgeLiveCorpus(rowsOf(tc.parts...))
			if got := liveVerdictLine(&s); got != tc.want {
				t.Errorf("判定行不符\n got: %s\nwant: %s", got, tc.want)
			}
		})
	}

	t.Run("percentile_nearest_rank", func(t *testing.T) {
		ms := func(vals ...int) []time.Duration {
			out := make([]time.Duration, len(vals))
			for i, v := range vals {
				out[i] = time.Duration(v) * time.Millisecond
			}
			return out
		}
		ten := ms(70, 10, 100, 40, 90, 20, 60, 30, 80, 50)
		before := slices.Clone(ten)
		rev := make([]int, 168)
		for i := range rev {
			rev[i] = 168 - i
		}
		cases := []struct {
			name    string
			samples []time.Duration
			p       int
			want    time.Duration
		}{
			{"ten_p50", ten, 50, 50 * time.Millisecond},
			{"ten_p95", ten, 95, 100 * time.Millisecond},
			{"one_p50", ms(7), 50, 7 * time.Millisecond},
			{"one_p95", ms(7), 95, 7 * time.Millisecond},
			{"n168_p50", ms(rev...), 50, 84 * time.Millisecond},
			{"n168_p95", ms(rev...), 95, 160 * time.Millisecond},
			{"empty", nil, 95, 0},
		}
		for _, tc := range cases {
			if got := latencyPercentile(tc.samples, tc.p); got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
		if !slices.Equal(ten, before) {
			t.Errorf("latencyPercentile 改動了輸入切片順序：%v", ten)
		}
	})

	t.Run("summary_p95_wired", func(t *testing.T) {
		rows := rowsOf(part{"C", 10})
		for i, v := range []int{70, 10, 100, 40, 90, 20, 60, 30, 80, 50} {
			rows[i].latency = time.Duration(v) * time.Millisecond
		}
		s := judgeLiveCorpus(rows)
		want := "LIVEEVAL VERDICT: PASS write_high_precision=10/10 read_as_write_high=0 classify_errors=0 sent=10 write_rows=10 read_rows=0 p50_ms=50 p95_ms=100 reasons=none"
		if got := liveVerdictLine(&s); got != want {
			t.Errorf("判定行不符\n got: %s\nwant: %s", got, want)
		}
	})

	t.Run("run_loop_real_corpus", func(t *testing.T) {
		rows := loadCorpusRows(t)
		var calls int
		var hintCalls, weatherHintCalls []int
		var hintTexts []string
		fake := &liveCorpusFakeCompleter{fn: func(prompt string) ai.Result {
			calls++
			if strings.Contains(prompt, editOfferHint) {
				hintCalls = append(hintCalls, calls-1)
				hintTexts = append(hintTexts, liveCorpusPromptText(t, prompt))
			}
			if strings.Contains(prompt, afterWeatherHint) {
				weatherHintCalls = append(weatherHintCalls, calls-1)
			}
			return ai.Result{Text: `{"intent":"chitchat","confidence":"high","alt":"","also_ask":false,"args":{}}`}
		}}
		var paces int
		results := runLiveCorpus(t, New(fake), rows, func() { paces++ }, liveIntentInfraRetries)
		// 208 = 語料 211 列扣掉固定指令 3 列（D9、D15-a、D15-b，見 liveFixedCommandIDs）；語料增刪列時要同步本段的送出列數、
		// completer / pace 次數、readRows、writeRows [F1208-28][F1208-30][F1215-67][F1223-14].
		if len(results) != 208 {
			t.Fatalf("送出列數 got %d, want 208", len(results))
		}
		var wantIDs, gotIDs []string
		for _, row := range rows {
			if id := row["id"]; id != "D9" && id != "D15-a" && id != "D15-b" {
				wantIDs = append(wantIDs, id)
			}
		}
		for i := range results {
			gotIDs = append(gotIDs, results[i].id)
		}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Errorf("送出的 id 不等於語料扣掉固定指令三列：got %v", gotIDs)
		}
		if calls != 208 || paces != 208 {
			t.Errorf("completer 被叫 %d 次、pace %d 次，want 各 208", calls, paces)
		}
		if len(hintCalls) != 1 || hintTexts[0] != "好" || results[hintCalls[0]].id != "D8" {
			t.Errorf("editOfferHint 應恰 1 個、原文「好」、id D8：calls=%v texts=%v", hintCalls, hintTexts)
		}
		var weatherHintIDs []string
		for _, c := range weatherHintCalls {
			weatherHintIDs = append(weatherHintIDs, results[c].id)
		}
		if !slices.Equal(weatherHintIDs, []string{"AW1", "AW2", "WK7", "WK8", "WK12"}) {
			t.Errorf("afterWeatherHint 應恰 5 個、id AW1 AW2 WK7 WK8 WK12：ids=%v", weatherHintIDs)
		}
		if err := liveCorpusCoverageErr(rows, results); err != nil {
			t.Errorf("真語料 208 筆結果的涵蓋斷言應為 nil：%v", err)
		}
		if liveCorpusCoverageErr(rows[:100], results[:97]) == nil {
			t.Error("rows[:100] 搭配 97 筆結果的涵蓋斷言必須非 nil")
		}
		if liveCorpusCoverageErr(rows, results[:207]) == nil {
			t.Error("211 列搭配 207 筆結果的涵蓋斷言必須非 nil")
		}
		s := judgeLiveCorpus(results)
		if s.sent != 208 || s.writeRows != 136 || s.readRows != 71 || s.writeHigh != 0 || s.readAsWriteHigh != 0 || s.errors != 0 {
			t.Errorf("summary 計數不符：%+v", s)
		}
		if s.verdict != liveCorpusFail || !slices.Equal(s.reasons, []string{"no_write_high"}) {
			t.Errorf("verdict=%s reasons=%v，want FAIL / [no_write_high]", s.verdict, s.reasons)
		}
	})

	t.Run("run_loop_retry_then_error", func(t *testing.T) {
		rows := []map[string]string{
			{"id": "R1", "text": "午餐吃了牛肉麵", "want_intent": LogMeal},
			{"id": "R2", "text": "今天跑步", "want_intent": LogWorkout},
		}
		calls := map[string]int{}
		fake := &liveCorpusFakeCompleter{fn: func(prompt string) ai.Result {
			text := liveCorpusPromptText(t, prompt)
			calls[text]++
			if text == "午餐吃了牛肉麵" {
				if calls[text] > 1 {
					time.Sleep(100 * time.Millisecond) // 重試才慢：若延遲把重試也算進去就會超過 100ms
				}
				return ai.Result{}
			}
			return ai.Result{Text: `{"intent":"log_workout","confidence":"high","alt":"","also_ask":false,"args":{}}`}
		}}
		var paces int
		results := runLiveCorpus(t, New(fake), rows, func() { paces++ }, liveIntentInfraRetries)
		if calls["午餐吃了牛肉麵"] != 3 || calls["今天跑步"] != 1 || paces != 4 {
			t.Errorf("R1 呼叫 %d、R2 呼叫 %d、pace %d，want 3 / 1 / 4", calls["午餐吃了牛肉麵"], calls["今天跑步"], paces)
		}
		if len(results) != 2 {
			t.Fatalf("結果 %d 筆，want 2", len(results))
		}
		if results[0].err == nil {
			t.Error("R1 重試後仍失敗，err 不得為 nil")
		}
		if results[0].latency >= 100*time.Millisecond {
			t.Errorf("延遲只計第一次 Classify，got %v", results[0].latency)
		}
		s := judgeLiveCorpus(results)
		if s.p95 != max(results[0].latency, results[1].latency) || s.p50 != min(results[0].latency, results[1].latency) {
			t.Errorf("樣本應為 2 個：p50=%v p95=%v latencies=%v,%v", s.p50, s.p95, results[0].latency, results[1].latency)
		}
		mask := regexp.MustCompile(`p50_ms=\d+ p95_ms=\d+`)
		got := mask.ReplaceAllString(liveVerdictLine(&s), "p50_ms=N p95_ms=N")
		want := "LIVEEVAL VERDICT: INCOMPLETE write_high_precision=1/1 read_as_write_high=0 classify_errors=1 sent=2 write_rows=2 read_rows=0 p50_ms=N p95_ms=N reasons=classify_errors"
		if got != want {
			t.Errorf("判定行不符\n got: %s\nwant: %s", got, want)
		}
	})
}

// liveWeatherRow [F1221-18] TestLiveWeatherRange 的一列：today 是送進分類器的今天（換 classifyNow 注入）.
// kind：range = 範圍句（from / to 要等於期望，toMin 為真時 to 是下限）；noRange = 反例，weather_query 也不得帶 from/to；
// notWeather = 反例，不得判成 weather_query（「週三晚上跑步 30 分鐘」判成記運動是對的：webhook 會先問是哪一天，不直接寫入）.
type liveWeatherRow struct {
	text, today  string
	afterWeather bool
	kind         string
	from, to     string
	toMin        bool
	place        bool // 期望 Args 有 place 鍵（只看有無，值是不是原文子字串由 Parse 守）
}

// liveWeatherRows spec「要加的句子」表 18 句逐列.
var liveWeatherRows = []liveWeatherRow{
	{"內湖這週天氣分析", "2026-12-21", false, "range", "2026-12-21", "2026-12-27", false, true},
	{"內湖這週天氣", "2026-12-23", false, "range", "2026-12-21", "2026-12-27", false, true},
	{"內湖一週天氣", "2026-12-23", false, "range", "2026-12-23", "2026-12-29", false, true},
	{"內湖未來幾天天氣", "2026-12-23", false, "range", "2026-12-23", "2026-12-29", true, true},
	{"士林跟內湖接下來天氣怎樣", "2026-12-21", false, "range", "2026-12-21", "2026-12-27", true, true},
	{"這週末內湖天氣", "2026-12-21", false, "range", "2026-12-26", "2026-12-27", false, true},
	{"週三內湖會下雨嗎", "2026-12-21", false, "range", "2026-12-23", "2026-12-23", false, true},
	{"後天士林要帶傘嗎", "2026-12-21", false, "range", "2026-12-23", "2026-12-23", false, true},
	{"內湖明天天氣", "2026-12-21", false, "range", "2026-12-22", "2026-12-22", false, true},
	{"那明天呢", "2026-12-21", true, "range", "2026-12-22", "2026-12-22", false, false},
	{"那內湖明天呢", "2026-12-21", true, "range", "2026-12-22", "2026-12-22", false, true},
	{"下個月內湖天氣", "2026-12-21", false, "range", "2027-01-01", "2027-01-31", false, true},
	{"內湖天氣", "2026-12-21", false, "noRange", "", "", false, false},
	{"今天內湖會下雨嗎", "2026-12-21", false, "noRange", "", "", false, false},
	{"那士林呢", "2026-12-21", true, "noRange", "", "", false, false},
	{"明天吃什麼", "2026-12-21", true, "notWeather", "", "", false, false},
	{"週三晚上跑步 30 分鐘", "2026-12-21", false, "notWeather", "", "", false, false},
	{"天氣好冷", "2026-12-21", false, "noRange", "", "", false, false},
}

// liveWeatherRangeOK 範圍句是否判對：意圖、from / to、place 有無都要對.
func liveWeatherRangeOK(row *liveWeatherRow, d *Decision) bool {
	if d.Intent != WeatherQuery {
		return false
	}
	from, to, ok := DateRange(d.Args)
	if !ok || from != row.from {
		return false
	}
	if row.toMin && to < row.to || !row.toMin && to != row.to {
		return false
	}
	_, hasPlace := d.Args["place"]
	return hasPlace == row.place
}

// liveWeatherCounterViolation 反例違規原因（空字串 = 沒違規）.
func liveWeatherCounterViolation(row *liveWeatherRow, d *Decision) string {
	if _, _, ok := DateRange(d.Args); ok {
		return "帶了 from/to"
	}
	if row.kind == "notWeather" && d.Intent == WeatherQuery {
		return "判成 weather_query"
	}
	return ""
}

// TestLiveWeatherRange [F1221-18] 日期範圍真模型表（user 手動跑）：範圍句正確率 >= 90%、反例 0 句違規；
// 判紅只讀 Decision.Intent、DateRange(d.Args) 與 Args["place"] 有無，不對文字計數.
func TestLiveWeatherRange(t *testing.T) {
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
	c := New(r)
	taipeiLoc := time.FixedZone("CST", 8*60*60)
	oldNow := classifyNow
	t.Cleanup(func() { classifyNow = oldNow })

	var rangeTotal, rangeCorrect int
	for i := range liveWeatherRows {
		row := &liveWeatherRows[i]
		day, err := time.ParseInLocation("2006-01-02", row.today, taipeiLoc)
		if err != nil {
			t.Fatalf("row %q today %q: %v", row.text, row.today, err)
		}
		noon := day.Add(12 * time.Hour)
		classifyNow = func() time.Time { return noon }
		var d Decision
		for attempt := 0; attempt <= liveIntentInfraRetries; attempt++ {
			liveIntentPace()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			d, err = c.Classify(ctx, row.text, Hints{AfterWeather: row.afterWeather})
			cancel()
			if err == nil {
				break
			}
			if attempt < liveIntentInfraRetries {
				time.Sleep(20 * time.Second) // 供應商全部限流時馬上重試只會再撞一次；三次都沒回答照樣算錯
			}
		}
		if err != nil {
			t.Errorf("%q 分類失敗（fail-closed）：%v", row.text, err)
			if row.kind == "range" {
				rangeTotal++
			}
			continue
		}
		from, to, hasRange := DateRange(d.Args)
		_, hasPlace := d.Args["place"]
		t.Logf("%q today=%s after=%v → intent=%s range=%v %s~%s place=%v", row.text, row.today, row.afterWeather, d.Intent, hasRange, from, to, hasPlace)
		if row.kind == "range" {
			rangeTotal++
			if liveWeatherRangeOK(row, &d) {
				rangeCorrect++
			} else {
				t.Logf("範圍句判錯：%q want %s~%s toMin=%v place=%v", row.text, row.from, row.to, row.toMin, row.place)
			}
			continue
		}
		if why := liveWeatherCounterViolation(row, &d); why != "" {
			t.Errorf("反例違規：%q %s", row.text, why)
		}
	}
	t.Logf("LIVEEVAL WEATHER RANGE: correct=%d/%d", rangeCorrect, rangeTotal)
	if rangeTotal == 0 || rangeCorrect*10 < rangeTotal*9 {
		t.Errorf("範圍句正確率 %d/%d 低於 90%%", rangeCorrect, rangeTotal)
	}
}

// ---------- [F1223-15] 地震時間範圍與重複判定（真模型由 Lead 跑；判定是純函式，HoldCheck 離線守） ----------

// liveRepeatRuns 每列跑幾次；每一次回答都通過才算過.
const liveRepeatRuns = 5

// liveRunsRed 判定一列的多次回答（兩支共用）：answers 只收有回答的那幾次. red 為空 = 通過；回答不足 = INCOMPLETE，不得當通過.
func liveRunsRed(id string, answers []Decision, ok func(*Decision) bool) (passed int, red string) {
	for i := range answers {
		if ok(&answers[i]) {
			passed++
		}
	}
	switch {
	case len(answers) < liveRepeatRuns:
		red = fmt.Sprintf("%s INCOMPLETE %d/%d", id, passed, len(answers))
	case passed < liveRepeatRuns:
		red = fmt.Sprintf("%s %d/%d", id, passed, len(answers))
	}
	return passed, red
}

// liveClassifyRuns 同一句分類 liveRepeatRuns 次，每次失敗最多再試 liveIntentInfraRetries 次；只回有回答的那幾次.
func liveClassifyRuns(t *testing.T, c *Classifier, text string, hints Hints) []Decision {
	t.Helper()
	answers := make([]Decision, 0, liveRepeatRuns)
	for range liveRepeatRuns {
		for attempt := 0; attempt <= liveIntentInfraRetries; attempt++ {
			liveIntentPace()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			d, err := c.Classify(ctx, text, hints)
			cancel()
			if err == nil {
				answers = append(answers, d)
				break
			}
			t.Logf("%q 分類失敗：%v", text, err)
			if attempt < liveIntentInfraRetries {
				time.Sleep(20 * time.Second) // 供應商限流時馬上重試只會再撞一次.
			}
		}
	}
	return answers
}

// liveQuakeClassifier 組真分類器並把 classifyNow 固定在 2026-12-21 10:03（台灣時間）.
func liveQuakeClassifier(t *testing.T) *Classifier {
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
	old := classifyNow
	t.Cleanup(func() { classifyNow = old })
	classifyNow = func() time.Time { return time.Date(2026, 12, 21, 10, 3, 0, 0, taipei) }
	return New(r)
}

// liveRowsByID 語料依 id 查列.
func liveRowsByID(t *testing.T) map[string]map[string]string {
	t.Helper()
	byID := map[string]map[string]string{}
	for _, row := range loadCorpusRows(t) {
		byID[row["id"]] = row
	}
	return byID
}

// liveQuakeRangeIDs TestLiveQuakeRange 的列.
var liveQuakeRangeIDs = []string{"EQ1", "EQ2", "EQ3", "EQ4", "EQ5", "EQ6", "EQ7", "EQ11"}

// liveQuakeRangeOK 一次回答是否通過（now = 2026-12-21 10:03 台灣時間）. 時間字串是固定寬度格式，字串大小即先後.
func liveQuakeRangeOK(id string, d *Decision) bool {
	if id == "EQ7" {
		return d.Intent == QuakeQuery || d.Intent == Chitchat
	}
	if d.Intent != QuakeQuery {
		return false
	}
	from, hasFrom := d.Args[ArgFrom]
	to, hasTo := d.Args[ArgTo]
	none, both := !hasFrom && !hasTo, hasFrom && hasTo
	lastHour := both && from >= "2026-12-21 08:33" && from <= "2026-12-21 09:33" &&
		to >= "2026-12-21 10:00" && to <= "2026-12-21 10:10"
	switch id {
	case "EQ1", "EQ2", "EQ3":
		return lastHour
	case "EQ11": // [F1224-42] 沒填時間時回覆只列資料、不說「有」，兩種都對；其他時段不行
		return none || lastHour
	case "EQ4", "EQ5":
		return none
	case "EQ6":
		return both && strings.HasPrefix(from, "2026-12-20 ") && to >= from && to <= "2026-12-21 06:00"
	}
	return false
}

// TestLiveQuakeRange EQ1–EQ7 與 EQ11 各 5 次的時間範圍真模型表.
func TestLiveQuakeRange(t *testing.T) {
	c := liveQuakeClassifier(t)
	rows := liveRowsByID(t)
	for _, id := range liveQuakeRangeIDs {
		row, ok := rows[id]
		if !ok {
			t.Fatalf("corpus lacks %s", id)
		}
		answers := liveClassifyRuns(t, c, row["text"], Hints{})
		for i := range answers {
			t.Logf("%s intent=%s from=%q to=%q", id, answers[i].Intent, answers[i].Args[ArgFrom], answers[i].Args[ArgTo])
		}
		passed, red := liveRunsRed(id, answers, func(d *Decision) bool { return liveQuakeRangeOK(id, d) })
		t.Logf("%s %d/%d", id, passed, len(answers))
		if red != "" {
			t.Error(red)
		}
	}
}

// liveRepeatIDs TestLiveRepeat 的列.
var liveRepeatIDs = strings.Fields("W43 M14 W49 C53 MX1 MX2 MX3 MX4 MX5 MX6 MX7 D2 D3 D17 EQ8 EQ9 EQ10 " +
	"WK1 WK2 WK3 WK4 WK5 WK6 WK7 WK8 WK9 WK10 WK11 WK12 WK13 WK14 AW1 AW2")

// liveLowConfidenceOKID 低信心也算過的列：低信心出反問卡，按「記成運動」就能記.
const liveLowConfidenceOKID = "W43"

// liveRepeatOK 一次回答是否通過語料列：意圖、also_ask；want_write 寫「<意圖> high」的列要 high；WK 列另比 range= 與 place=.
func liveRepeatOK(row map[string]string, d *Decision) bool {
	if d.Intent != row["want_intent"] || d.AlsoAsk != (row["want_also_ask"] == "true") {
		return false
	}
	needHigh := strings.Contains(row["want_write"], row["want_intent"]+" high") && row["id"] != liveLowConfidenceOKID
	if needHigh && d.Confidence != ConfidenceHigh {
		return false
	}
	return !strings.HasPrefix(row["id"], "WK") || liveRepeatWeekOK(row["want_write"], d.Args)
}

// liveRepeatWeekOK args 是否符合 want_write 的 range= 與 place=.
func liveRepeatWeekOK(wantWrite string, args map[string]string) bool {
	wantFrom, wantTo, lowerBound, none, ok := corpusWeekRange(wantWrite)
	if !ok {
		return false
	}
	from, hasFrom := args[ArgFrom]
	to, hasTo := args[ArgTo]
	switch {
	case none:
		if hasFrom || hasTo {
			return false
		}
	case !hasFrom || !hasTo || from != wantFrom:
		return false
	case lowerBound && to < wantTo, !lowerBound && to != wantTo:
		return false
	}
	_, wantPlace, found := strings.Cut(wantWrite, ";place=")
	place, hasPlace := args["place"]
	if wantPlace == "none" {
		return found && !hasPlace
	}
	return found && hasPlace && place == wantPlace
}

// TestLiveRepeat 指定列各 5 次，比對語料期望；另印每列高低信心次數.
func TestLiveRepeat(t *testing.T) {
	c := liveQuakeClassifier(t)
	rows := liveRowsByID(t)
	for _, id := range liveRepeatIDs {
		row, ok := rows[id]
		if !ok {
			t.Fatalf("corpus lacks %s", id)
		}
		answers := liveClassifyRuns(t, c, row["text"], Hints{AfterWeather: slices.Contains(liveAfterWeatherIDs, id)})
		high, low := 0, 0
		for i := range answers {
			d := &answers[i]
			if d.Confidence == ConfidenceHigh {
				high++
			} else {
				low++
			}
			t.Logf("%s intent=%s/%s also_ask=%v args=%v", id, d.Intent, d.Confidence, d.AlsoAsk, d.Args)
		}
		passed, red := liveRunsRed(id, answers, func(d *Decision) bool { return liveRepeatOK(row, d) })
		t.Logf("%s %d/%d high=%d low=%d", id, passed, len(answers), high, low)
		if red != "" {
			t.Error(red)
		}
	}
}

// liveHoldCase 正對照的一例：answers 送判定函式，wantRed 為是否要叫.
type liveHoldCase struct {
	name, id string
	answers  []Decision
	wantRed  bool
}

func liveHoldRun(t *testing.T, cases []liveHoldCase, ok func(id string, d *Decision) bool) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, red := liveRunsRed(tc.id, tc.answers, func(d *Decision) bool { return ok(tc.id, d) })
			if (red != "") != tc.wantRed {
				t.Errorf("%s: red = %q, wantRed %v", tc.id, red, tc.wantRed)
			}
		})
	}
}

// TestLiveQuakeRangeHoldCheck 證明時間範圍判定會叫（不呼叫模型、不需要金鑰）.
func TestLiveQuakeRangeHoldCheck(t *testing.T) {
	quake := func(from, to string) Decision {
		args := map[string]string{}
		if from != "" {
			args[ArgFrom], args[ArgTo] = from, to
		}
		return Decision{Intent: QuakeQuery, Confidence: ConfidenceHigh, Args: args}
	}
	good := quake("2026-12-21 09:03", "2026-12-21 10:03")
	bare := quake("", "")
	ask := Decision{Intent: AskQuestion, Confidence: ConfidenceHigh, Args: map[string]string{}}
	four := append(slices.Repeat([]Decision{good}, 4), ask)
	liveHoldRun(t, []liveHoldCase{
		{"5 of 5", "EQ2", slices.Repeat([]Decision{good}, 5), false},
		{"4 of 5", "EQ2", four, true},
		{"4 answers", "EQ2", slices.Repeat([]Decision{good}, 4), true},
		{"EQ1 last hour", "EQ1", slices.Repeat([]Decision{good}, 5), false},
		{"EQ1 without time", "EQ1", slices.Repeat([]Decision{bare}, 5), true},
		{"EQ1 whole day", "EQ1", slices.Repeat([]Decision{quake("2026-12-21 00:00", "2026-12-21 23:59")}, 5), true},
		{"EQ3 without time", "EQ3", slices.Repeat([]Decision{bare}, 5), true},
		{"EQ4 without time", "EQ4", slices.Repeat([]Decision{bare}, 5), false},
		{"EQ4 ask_question", "EQ4", slices.Repeat([]Decision{ask}, 5), true},
		{"EQ5 with time", "EQ5", slices.Repeat([]Decision{good}, 5), true},
		{"EQ6 last night", "EQ6", slices.Repeat([]Decision{quake("2026-12-20 18:00", "2026-12-20 23:59")}, 5), false},
		{"EQ6 too late", "EQ6", slices.Repeat([]Decision{quake("2026-12-20 18:00", "2026-12-21 10:03")}, 5), true},
		{"EQ6 without time", "EQ6", slices.Repeat([]Decision{bare}, 5), true},
		{"EQ7 chitchat", "EQ7", slices.Repeat([]Decision{{Intent: Chitchat}}, 5), false},
		{"EQ7 ask_question", "EQ7", slices.Repeat([]Decision{ask}, 5), true},
	}, liveQuakeRangeOK)
}

// TestLiveRepeatHoldCheck 證明重複判定會叫（不呼叫模型、不需要金鑰）.
func TestLiveRepeatHoldCheck(t *testing.T) {
	rows := liveRowsByID(t)
	for _, id := range liveRepeatIDs {
		if _, ok := rows[id]; !ok {
			t.Fatalf("corpus lacks %s", id)
		}
	}
	workout := func(conf string) Decision {
		return Decision{Intent: LogWorkout, Confidence: conf, Args: map[string]string{}}
	}
	week := func(to string) Decision {
		return Decision{Intent: WeatherQuery, Confidence: ConfidenceHigh, Args: map[string]string{"place": "內湖", "from": "2026-12-21", "to": to}}
	}
	chat := Decision{Intent: Chitchat, Confidence: ConfidenceHigh, Args: map[string]string{}}
	liveHoldRun(t, []liveHoldCase{
		{"5 of 5", "MX1", slices.Repeat([]Decision{workout(ConfidenceHigh)}, 5), false},
		{"4 of 5", "MX1", append(slices.Repeat([]Decision{workout(ConfidenceHigh)}, 4), chat), true},
		{"4 answers", "MX1", slices.Repeat([]Decision{workout(ConfidenceHigh)}, 4), true},
		{"MX1 low", "MX1", slices.Repeat([]Decision{workout(ConfidenceLow)}, 5), true},
		{"W43 low", "W43", slices.Repeat([]Decision{workout(ConfidenceLow)}, 5), false},
		{"MX4 lost also_ask", "MX4", slices.Repeat([]Decision{workout(ConfidenceHigh)}, 5), true},
		{"WK1 exact", "WK1", slices.Repeat([]Decision{week("2026-12-27")}, 5), false},
		{"WK1 to off by one day", "WK1", slices.Repeat([]Decision{week("2026-12-28")}, 5), true},
		{"WK2 to beyond lower bound", "WK2", slices.Repeat([]Decision{{Intent: WeatherQuery, Args: map[string]string{"place": "士林跟內湖", "from": "2026-12-21", "to": "2026-12-28"}}}, 5), false},
		{"WK10 unexpected range", "WK10", slices.Repeat([]Decision{week("2026-12-27")}, 5), true},
	}, func(id string, d *Decision) bool { return liveRepeatOK(rows[id], d) })
}
