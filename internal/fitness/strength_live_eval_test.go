//go:build liveeval

package fitness

// [F1203-11] 重訓解析真模型重播：期望值來自規格與決策（每組 1 分鐘、秒數照給、單邊 ×2），不是模型輸出的觀測值.
// 平常的 go test 與 CI 不會編進來；由使用者在場時手動跑（金鑰放在自己的憑證目錄，用 *_API_KEY_FILE 指過去）：
//   bash scripts/liveeval/run_liveeval.sh <worktree> ./internal/fitness/ TestLive
// 金鑰只在程式內使用，不印出；一把都沒有直接失敗，不准 SKIP.

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/platform/config"
	"context"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// liveStrengthCase 一句真模型重播的期望；sets / seconds / minutes 為 -1 表示不檢查（非重訓句）.
type liveStrengthCase struct {
	text     string
	kind     string
	sets     int
	seconds  float64
	minutes  float64
	totalMin float64 // 使用者明寫的總時間（kind=strength 時斷言 TotalMinutes）
}

// TestLiveStrengthParse [F1203-11] 12 句真模型：斷言程式算出的 Kind、組數、秒數、分鐘；評價只驗非空、≤maxCommentRunes（200）字、無網址 [F1203-15].
func TestLiveStrengthParse(t *testing.T) {
	p := liveStrengthParser(t)
	sample := "五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式 30秒撐住"
	cases := []liveStrengthCase{
		{sample, StrengthKindStrength, 9, 30, 9.5, 0},
		{"深蹲 5組 每組12下 80公斤", StrengthKindStrength, 5, 0, 5, 0},
		{"Did 3 sets of 10 push-ups and a 45 second plank", StrengthKindStrength, 3, 45, 3.8, 0},
		{"棒式 90秒", StrengthKindStrength, 0, 90, 1.5, 0},
		{"臥推 40公斤 8下 4組", StrengthKindStrength, 4, 0, 4, 0},
		{"單手啞鈴划船 左右各3組 每組12下", StrengthKindStrength, 6, 0, 6, 0},
		{"硬舉 三組 每組五下 六十公斤", StrengthKindStrength, 3, 0, 3, 0},
		{"伏地挺身 20下", StrengthKindStrength, 1, 0, 1, 0},
		{"我買了兩組沙發", StrengthKindNone, -1, -1, -1, 0},
		{"跑了三組 每組400公尺間歇", StrengthKindOther, -1, -1, -1, 0},
		{"啞鈴深蹲 3組10下 共30分鐘", StrengthKindStrength, 3, 0, 3, 30},
		{"深蹲 3組10下 每組休息1分鐘", StrengthKindStrength, 3, 0, 3, 0},
	}
	for i, tc := range cases {
		t.Run(strconv.Itoa(i+1), func(t *testing.T) {
			livePace()
			res, ok := p.Parse(context.Background(), tc.text)
			if res.Kind != tc.kind {
				t.Fatalf("Kind = %q (ok=%v), want %q", res.Kind, ok, tc.kind)
			}
			if tc.kind != StrengthKindStrength {
				if ok {
					t.Errorf("ok = true for kind %q", tc.kind)
				}
				return
			}
			if !ok {
				t.Fatalf("ok = false for a strength sentence (Kind=%q)", res.Kind)
			}
			est, estOK := EstimateFromExercises(res.Exercises)
			if !estOK {
				t.Fatalf("EstimateFromExercises rejected %+v", res.Exercises)
			}
			if est.Sets != tc.sets || est.Seconds != tc.seconds || math.Abs(est.DurationMin-tc.minutes) > 0.05 {
				t.Errorf("estimate = %+v, want sets %d seconds %v minutes %v", est, tc.sets, tc.seconds, tc.minutes)
			}
			if math.Abs(res.TotalMinutes-tc.totalMin) > 0.05 {
				t.Errorf("TotalMinutes = %v, want %v", res.TotalMinutes, tc.totalMin)
			}
			if res.Comment == "" || utf8.RuneCountInString(res.Comment) > maxCommentRunes || nutrition.ContainsURL(res.Comment) {
				t.Errorf("comment must be non-empty, <=%d runes and URL-free; got %d runes", maxCommentRunes, utf8.RuneCountInString(res.Comment))
			}
		})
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
