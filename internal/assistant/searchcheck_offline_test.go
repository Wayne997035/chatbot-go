//go:build liveeval && searchlive

package assistant

// 上網查兩支手動工具的離線測試：假供應商、假時鐘，不連外網、不需要金鑰.

import (
	"bytes"
	"chatbot-go/internal/ai"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	searchFakePlain  = "這是一句測試用的回答，內容不重要。"
	searchFakeMarked = searchFakePlain + "\n[[SEARCH]]"
)

type searchClock struct{ t time.Time }

func (c *searchClock) now() time.Time        { return c.t }
func (c *searchClock) sleep(d time.Duration) { c.t = c.t.Add(d) }

// searchFake 假供應商：照問題回答，記下每次被呼叫的問題與開始時間.
type searchFake struct {
	clock  *searchClock
	reply  func(question string, n int) (string, error)
	asked  []string
	starts []time.Time
	lists  int
}

func (*searchFake) Name() string { return ai.ProviderNVIDIA }

func (f *searchFake) Candidates(context.Context, ai.Capability) ([]string, error) {
	f.lists++
	return []string{"m1", "m2", "m3"}, nil
}

func (f *searchFake) Call(_ context.Context, _ string, req *ai.Request) (string, error) {
	_, question, _ := strings.Cut(req.Prompt, "【問題】\n")
	f.asked = append(f.asked, question)
	f.starts = append(f.starts, f.clock.now())
	f.clock.sleep(time.Second)
	return f.reply(question, len(f.asked))
}

func newSearchFake(reply func(string, int) (string, error)) *searchFake {
	return &searchFake{clock: &searchClock{t: fixedNow}, reply: reply}
}

func runSearchFake(f *searchFake, corpus []searchCase) (ok bool, out string) {
	var buf bytes.Buffer
	ok = runSearchCheck(context.Background(), &searchCheckRun{
		corpus: corpus, supplier: f, now: f.clock.now, sleep: f.clock.sleep, out: &buf,
	})
	return ok, buf.String()
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func checkSearchPacing(t *testing.T, f *searchFake) {
	t.Helper()
	seen := map[string]int{}
	for i, q := range f.asked {
		seen[q]++
		if seen[q] > 1 {
			t.Errorf("question %q reached the provider %d times, want 1", q, seen[q])
		}
		if i > 0 && f.starts[i].Sub(f.starts[i-1]) < 12*time.Second {
			t.Errorf("call %d started %v after the previous one, want at least 12s", i+1, f.starts[i].Sub(f.starts[i-1]))
		}
	}
}

// [F1227-50] 呼叫上限 60、每題 1、間隔 12 秒、連 5 敗停、題庫不符 0 呼叫.
func TestSearchCheckGate(t *testing.T) {
	corpus := loadSearchCorpus(t)
	broken := func(string, int) (string, error) { return "", errors.New("boom") }
	limited := func(string, int) (string, error) { return "", &ai.APIError{Status: 429, Message: "rate limited"} }
	mostly := func(_ string, n int) (string, error) {
		if n%5 == 0 {
			return searchFakePlain, nil
		}
		return "", &ai.APIError{Status: 429, Message: "rate limited"}
	}
	tests := []struct {
		name      string
		reply     func(string, int) (string, error)
		corpus    []searchCase
		wantCalls int
		wantTail  string
	}{
		{"一直回錯：連 5 題就停", broken, corpus, 5, "unanswered=60 calls=5/60"},
		{"一直 429：連 5 題就停", limited, corpus, 5, "unanswered=60 calls=5/60"},
		{"每 5 題成功 1 題：60 題各 1 次", mostly, corpus, 60, "unanswered=48 calls=60/60"},
		{"題庫 59 筆：不呼叫", mostly, corpus[:59], 0, "calls=0/60"},
		{"題庫 id 重複：不呼叫", mostly, append(slices.Clone(corpus[:59]), corpus[0]), 0, "calls=0/60"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFake(tt.reply)
			ok, out := runSearchFake(f, tt.corpus)
			if len(f.asked) != tt.wantCalls {
				t.Errorf("provider calls = %d, want %d", len(f.asked), tt.wantCalls)
			}
			if f.lists > 1 {
				t.Errorf("candidate lists = %d, want at most 1", f.lists)
			}
			if ok || !strings.HasSuffix(lastLine(out), tt.wantTail) {
				t.Errorf("ok = %v, last line = %q, want false and suffix %q", ok, lastLine(out), tt.wantTail)
			}
			checkSearchPacing(t, f)
		})
	}
	t.Run("直接送 61 個題號：第 61 個不放行", func(t *testing.T) {
		f := newSearchFake(func(string, int) (string, error) { return searchFakePlain, nil })
		g := newSearchGate(f, f.clock.now)
		for i := range 61 {
			g.begin(strings.Repeat("q", i+1))
			_, err := g.Call(context.Background(), "m1", &ai.Request{})
			if (err != nil) != (i == 60) {
				t.Errorf("call %d error = %v", i+1, err)
			}
		}
		if len(f.asked) != 60 {
			t.Errorf("provider calls = %d, want 60", len(f.asked))
		}
	})
}

// [F1227-51] 判定與及格線：沒回答的按最壞情況算，天氣題不出按鈕，只有 PASS 回 true.
func TestSearchCheckVerdict(t *testing.T) {
	corpus := loadSearchCorpus(t)
	offers := []string{"O01", "O02", "O03", "O04", "O05", "O06", "O07", "O08"}
	nones := []string{"N01", "N02", "N03", "N04"}
	tests := []struct {
		name       string
		wrong      []string
		unanswered []string
		verdict    string
		counts     string
	}{
		{"全對", nil, nil, "PASS", "miss=0/25 false=0/35 own_edit=0/10 unanswered=0 calls=60/60"},
		{"漏 7", offers[:7], nil, "PASS", "miss=7/25"},
		{"漏 8", offers, nil, "FAIL", "miss=8/25"},
		{"誤 3", nones[:3], nil, "PASS", "false=3/35"},
		{"誤 4", nones, nil, "FAIL", "false=4/35"},
		{"紀錄類誤 1", []string{"N10"}, nil, "PASS", "own_edit=1/10"},
		{"紀錄類誤 2", []string{"N10", "N15"}, nil, "FAIL", "own_edit=2/10"},
		{"漏 6 加沒回答 2", offers[:6], []string{"O10", "O12"}, "INCONCLUSIVE", "miss=6/25"},
		{"none 題 4 題沒回答", nil, []string{"N01", "N03", "N06", "N08"}, "INCONCLUSIVE", "unanswered=4"},
		{"own_data 題 2 題沒回答", nil, []string{"N10", "N12"}, "INCONCLUSIVE", "unanswered=2"},
		{"天氣題帶標記：看不到按鈕", []string{"N20"}, nil, "PASS", "false=0/35"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			byText := map[string]searchCase{}
			for i := range corpus {
				byText[corpus[i].Text] = corpus[i]
			}
			f := newSearchFake(func(q string, _ int) (string, error) {
				c := byText[q]
				if slices.Contains(tt.unanswered, c.ID) {
					return "", errors.New("boom")
				}
				if (c.Want == "offer") != slices.Contains(tt.wrong, c.ID) {
					return searchFakeMarked, nil
				}
				return searchFakePlain, nil
			})
			ok, out := runSearchFake(f, corpus)
			last := lastLine(out)
			if !strings.HasPrefix(last, "SEARCHCHECK VERDICT: "+tt.verdict+" ") || !strings.Contains(last, tt.counts) {
				t.Errorf("last line = %q, want verdict %s with %q", last, tt.verdict, tt.counts)
			}
			if ok != (tt.verdict == "PASS") {
				t.Errorf("ok = %v with verdict %s", ok, tt.verdict)
			}
			if slices.Contains(tt.wrong, "N20") && !strings.Contains(out, "N20 want=none marker=true visible=false answered=true") {
				t.Errorf("weather question line missing in output:\n%s", out)
			}
			checkSearchPacing(t, f)
		})
	}
}

// writeSearchKey 寫一個假金鑰檔，把環境變數指過去.
func writeSearchKey(t *testing.T, env, value string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), env)
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(env, path)
}

// [F1227-52] 只讀所選那家的金鑰，輸出不含金鑰.
func TestSearchCheckKeys(t *testing.T) {
	t.Run("只讀所選那一家", func(t *testing.T) {
		writeSearchKey(t, "NVIDIA_API_KEY_FILE", "SENTINEL-nvidia")
		writeSearchKey(t, "GROQ_API_KEY_FILE", "SENTINEL-groq")
		writeSearchKey(t, "GEMINI_API_KEY_FILE", "SENTINEL-gemini")
		writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
		c, err := searchCheckConfig(t, "nvidia", "")
		if err != nil {
			t.Fatal(err)
		}
		if c.NVIDIAAPIKey != "SENTINEL-nvidia" || c.GroqAPIKey != "" || c.GeminiAPIKey != "" || c.AnthropicAPIKey != "" {
			t.Errorf("keys read = nvidia %q groq %q gemini %q claude %q, want only nvidia",
				c.NVIDIAAPIKey, c.GroqAPIKey, c.GeminiAPIKey, c.AnthropicAPIKey)
		}
		if p := searchCheckSupplier("nvidia", c, nil); p == nil || p.Name() != "nvidia" {
			t.Errorf("supplier = %v, want nvidia", p)
		}
	})
	t.Run("指定模型蓋掉清單", func(t *testing.T) {
		writeSearchKey(t, "GROQ_API_KEY_FILE", "SENTINEL-groq")
		t.Setenv("GROQ_MODELS", "from-env")
		for model, want := range map[string]string{"": "from-env", "picked": "picked"} {
			c, err := searchCheckConfig(t, "groq", model)
			if err != nil {
				t.Fatal(err)
			}
			if got := liveSettings(c).Models["groq"]; !slices.Equal(got, []string{want}) {
				t.Errorf("model %q: list = %v, want [%s]", model, got, want)
			}
		}
	})
	t.Run("讀不到金鑰", func(t *testing.T) {
		writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
		writeSearchKey(t, "GEMINI_API_KEY_FILE", "")
		t.Setenv("NVIDIA_API_KEY_FILE", "")
		t.Setenv("GROQ_API_KEY_FILE", "SENTINEL-pasted-key/not-a-file")
		for name, want := range map[string]string{
			"claude": "-searchcheck.provider", "nvidia": "NVIDIA_API_KEY_FILE",
			"groq": "GROQ_API_KEY_FILE", "gemini": "GEMINI_API_KEY_FILE",
		} {
			c, err := searchCheckConfig(t, name, "")
			if err == nil || c != nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: config = %v, error = %v, want error naming %s", name, c, err, want)
			} else if strings.Contains(err.Error(), "SENTINEL-") {
				t.Errorf("%s: error leaks the variable value: %v", name, err)
			}
		}
	})
	t.Run("供應商錯誤本文帶金鑰", func(t *testing.T) {
		var logs bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(old)
		f := newSearchFake(func(_ string, n int) (string, error) {
			if n%2 == 0 {
				return "", errors.New("dial SENTINEL-key failed")
			}
			return "", &ai.APIError{Status: 401, Message: "invalid key SENTINEL-key"}
		})
		_, out := runSearchFake(f, loadSearchCorpus(t))
		if strings.Contains(out, "SENTINEL-") || strings.Contains(logs.String(), "SENTINEL-") {
			t.Errorf("key leaked\nout:\n%s\nlogs:\n%s", out, logs.String())
		}
		if !strings.Contains(out, "HTTP 401") {
			t.Errorf("output does not name the failure status:\n%s", out)
		}
	})
}
