//go:build liveeval

package fitness

// [F1203-11] 重訓解析真模型重播：期望值來自規格與決策（每組 1 分鐘、秒數照給、單邊 ×2），不是模型輸出的觀測值.
// 平常的 go test 與 CI 不會編進來；由使用者在場時手動跑（金鑰放在自己的憑證目錄，用 *_API_KEY_FILE 指過去）：
//   go test -tags liveeval -run TestLiveStrengthCorpus -v -count=1 -timeout 30m ./internal/fitness/
// [F1203-47] 57 句 × 3 次 × 4 秒節流 ≈ 11 分鐘，超過 go test 預設 10 分鐘上限，所以要帶 -timeout 30m.
// 金鑰只在程式內使用，不印出；一把都沒有直接失敗，不准 SKIP.

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/platform/config"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// liveRepeat 每句跑幾次（預設 3；LIVE_REPEAT 可調，非正整數退回 3）.
func liveRepeat() int {
	if n, err := strconv.Atoi(os.Getenv("LIVE_REPEAT")); err == nil && n > 0 {
		return n
	}
	return liveDefaultRepeat
}

// liveDefaultRepeat 預設每句次數：user 要的是每次都準，3 次全對才算過.
const liveDefaultRepeat = 3

// liveMaxInfraRetries 供應商失敗（Kind 空且非超限句）時，單次最多再試幾次；仍失敗記 INFRA.
const liveMaxInfraRetries = 2

// liveRun 一次真模型呼叫的結果.
type liveRun struct {
	infra    bool
	diffs    []string
	provider string
}

// liveParseOnce 呼叫一次（含 INFRA 重試）並比對；Kind 空且該句不是超限句 = 供應商失敗，不算邏輯錯.
func liveParseOnce(p *StrengthParser, tc *corpusCase) liveRun {
	var res StrengthResult
	var ok bool
	for attempt := 0; attempt <= liveMaxInfraRetries; attempt++ {
		livePace()
		res, ok = p.Parse(context.Background(), tc.text)
		if res.Kind != "" || tc.kind == corpusKindReject {
			return liveRun{diffs: compareCase(tc, &res, ok), provider: res.Provider}
		}
	}
	return liveRun{infra: true, provider: res.Provider}
}

// TestLiveStrengthCorpus [F1203-47] 57 句真模型：每句跑 liveRepeat() 次，逐動作與總分鐘用 compareCase 比對（與離線層同一張語料表）。
// gate 句全對才算過（0 次對 = WRONG、部分對 = FLAKY）；供應商失敗記 INFRA；soft 句只列 k/N。
// 總判定 VERDICT 取自 caseStatus / aggregateVerdict 的欄位：PASS / FAIL / INCOMPLETE（有 INFRA 不算 PASS）；
// 缺金鑰由 liveStrengthParser 直接 t.Fatal（不 SKIP）.
func TestLiveStrengthCorpus(t *testing.T) {
	p := liveStrengthParser(t)
	n := liveRepeat()
	corpus := strengthCorpus()
	outcomes := make([]caseOutcome, 0, len(corpus))
	for i := range corpus {
		tc := &corpus[i]
		pass, wrong, infra := 0, 0, 0
		var providers []string
		var firstDiffs []string
		for r := 0; r < n; r++ {
			run := liveParseOnce(p, tc)
			providers = append(providers, run.provider)
			switch {
			case run.infra:
				infra++
			case len(run.diffs) == 0:
				pass++
			default:
				wrong++
				if firstDiffs == nil {
					firstDiffs = run.diffs
				}
			}
		}
		status := caseStatus(pass, wrong, infra)
		outcomes = append(outcomes, caseOutcome{tier: tc.tier, status: status})
		t.Logf("%s [%s] %d/%d %s providers=%s", tc.id, tc.tier, pass, n, status, strings.Join(providers, ","))
		for _, d := range firstDiffs {
			t.Logf("    %s: %s", tc.id, d)
		}
	}
	verdict := aggregateVerdict(outcomes)
	t.Logf("VERDICT: %s", verdict)
	if verdict != verdictPass {
		t.Errorf("VERDICT: %s", verdict)
	}
}

func liveStrengthParser(t *testing.T) *StrengthParser {
	t.Helper()
	c := liveAIConfig(t)
	client := &http.Client{Timeout: 60 * time.Second}
	settings := liveSettings(c)
	r := ai.NewRouter(
		&settings,
		ai.NewGemini(c.GeminiAPIKey, client),
		ai.NewGroq(c.GroqAPIKey, client),
		ai.NewNVIDIA(c.NVIDIAAPIKey, client),
		ai.NewClaude(c.AnthropicAPIKey, c.ClaudeModel),
	)
	if len(r.Configured()) == 0 {
		t.Fatal("金鑰都無效，沒有可用的 AI 供應商")
	}
	t.Logf("可用供應商: %s；文字順序: %s", strings.Join(r.Configured(), ","), c.ProviderOrder)
	return NewStrengthParser(r)
}

// liveAIConfig 金鑰一律從 <NAME>_FILE 指到的檔案讀，程式只在記憶體裡用、不印出；
// 供應商順序與模型照 Render 同名的環境變數，沒設就用程式預設值.
// 刻意跑真模型卻一把金鑰都沒有時直接失敗，不准 SKIP 成假綠燈.
func liveAIConfig(t *testing.T) *config.AIConfig {
	t.Helper()
	c := &config.AIConfig{
		ProviderOrder:           os.Getenv("AI_PROVIDER_ORDER"),
		VisionProviderOrder:     os.Getenv("AI_VISION_PROVIDER_ORDER"),
		QAProviderOrder:         os.Getenv("AI_QA_PROVIDER_ORDER"),
		ClaudeModel:             os.Getenv("CLAUDE_MODEL"),
		AnthropicAPIKey:         keyFromFile(t, "ANTHROPIC_API_KEY_FILE"),
		GeminiAPIKey:            keyFromFile(t, "GEMINI_API_KEY_FILE"),
		GroqAPIKey:              keyFromFile(t, "GROQ_API_KEY_FILE"),
		NVIDIAAPIKey:            keyFromFile(t, "NVIDIA_API_KEY_FILE"),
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

// liveSettings 照正式 app.aiSettings 的對應組路由設定，重播測的才是正式會用的模型與時限.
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

// keyFromFile 讀環境變數指到的金鑰檔；沒設回空字串，設了卻讀不到直接失敗.
func keyFromFile(t *testing.T, env string) string {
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

// livePacer 真模型重播的節流：任兩次模型呼叫的開始時間至少隔 livePaceGap（預設 4 秒，LIVE_PACE_SECONDS 可調，0 = 不節流）.
// 免費方案有每分鐘上限，不節流的一輪重播 429 與逾時會把結果洗掉，分不出是邏輯還是供應商.
var livePacer struct {
	sync.Mutex
	last time.Time
}

func livePaceGap() time.Duration {
	if s := os.Getenv("LIVE_PACE_SECONDS"); s != "" {
		if n, err := strconv.ParseFloat(s, 64); err == nil && n >= 0 {
			return time.Duration(n * float64(time.Second))
		}
	}
	return 4 * time.Second
}

// livePace 在呼叫 Parse 之前叫：等待放在呼叫外面，不吃解析本身的時限.
func livePace() {
	livePacer.Lock()
	defer livePacer.Unlock()
	if wait := time.Until(livePacer.last.Add(livePaceGap())); wait > 0 {
		time.Sleep(wait)
	}
	livePacer.last = time.Now()
}
