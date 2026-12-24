//go:build liveeval && searchlive

package assistant

// 上網查兩支手動工具的離線測試：假供應商、假時鐘，不連外網、不需要金鑰.

import (
	"bytes"
	"chatbot-go/internal/ai"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

// searchAPIReply 假 Messages API 一次回應的內容.
type searchAPIReply struct {
	status   int
	text     string
	urls     []string
	usage    map[string]any
	searches int
	delay    time.Duration
}

// searchFakeAPI 假的 transport：不連外網，記下送到這裡的請求.
type searchFakeAPI struct {
	clock  *searchClock
	change func(n int, r *searchAPIReply)
	before func()
	sent   []string
}

func (f *searchFakeAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	if f.before != nil {
		f.before()
	}
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(req.Body, 1<<20))
	}
	f.sent = append(f.sent, string(body))
	n := len(f.sent)
	r := searchAPIReply{
		status: http.StatusOK, text: "這是查到的測試答案，內容不重要。", searches: 2, delay: time.Second,
		urls:  []string{fmt.Sprintf("https://good.example.com/q%d", n)},
		usage: map[string]any{"input_tokens": 10, "output_tokens": 5},
	}
	if f.change != nil {
		f.change(n, &r)
	}
	f.clock.sleep(r.delay)
	cites := []any{}
	for _, u := range r.urls {
		cites = append(cites, map[string]any{
			"type": "web_search_result_location", "url": u, "title": "標題", "encrypted_index": "i", "cited_text": "t",
		})
	}
	content := []any{}
	if r.text != "" {
		content = append(content, map[string]any{"type": "text", "text": r.text, "citations": cites})
	}
	r.usage["server_tool_use"] = map[string]any{"web_search_requests": r.searches, "web_fetch_requests": 0}
	out, err := json.Marshal(map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-haiku-5-5", "stop_reason": "end_turn",
		"content": content, "usage": r.usage,
		"error": map[string]any{"type": "authentication_error", "message": "invalid key SENTINEL-key"},
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: r.status, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(bytes.NewReader(out)), Request: req,
	}, nil
}

func runSearchPaidFake(t *testing.T, pay bool, api *searchFakeAPI, link func(string) int, buf *bytes.Buffer) (ok bool, out string) {
	t.Helper()
	if link == nil {
		link = func(string) int { return http.StatusOK }
	}
	ok = runSearchPaid(context.Background(), &searchPaidRun{
		pay: pay, corpus: loadSearchCorpus(t), transport: api, now: api.clock.now, out: buf,
		checkLink: func(_ context.Context, url string) int { return link(url) },
	})
	return ok, buf.String()
}

// [F1227-53] 付費閘門：沒帶旗標不送、算式先印、只送 https 的 Anthropic、最多 5 個請求.
func TestSearchCheckPayGate(t *testing.T) {
	for _, tt := range []struct {
		name, keyValue string
	}{
		{"沒帶旗標（有金鑰）", "file"},
		{"沒帶旗標（沒金鑰）", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_API_KEY_FILE", tt.keyValue)
			if tt.keyValue == "file" {
				writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
			}
			api := &searchFakeAPI{clock: &searchClock{t: fixedNow}}
			ok, out := runSearchPaidFake(t, false, api, nil, &bytes.Buffer{})
			if len(api.sent) != 0 {
				t.Errorf("requests without the pay flag = %d, want 0", len(api.sent))
			}
			if ok || !strings.HasPrefix(lastLine(out), "SEARCHPAID VERDICT: NOT_RUN ") || !strings.Contains(out, "$0.7506") {
				t.Errorf("ok = %v, output:\n%s", ok, out)
			}
			if strings.Contains(out, "ANTHROPIC_API_KEY_FILE") {
				t.Errorf("the key was looked for without the pay flag:\n%s", out)
			}
		})
	}
	t.Run("帶旗標但金鑰檔讀不到", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY_FILE", "SENTINEL-pasted-key")
		api := &searchFakeAPI{clock: &searchClock{t: fixedNow}}
		ok, out := runSearchPaidFake(t, true, api, nil, &bytes.Buffer{})
		if ok || len(api.sent) != 0 || !strings.Contains(out, "ANTHROPIC_API_KEY_FILE") || strings.Contains(out, "SENTINEL-") {
			t.Errorf("ok = %v, requests = %d, output:\n%s", ok, len(api.sent), out)
		}
	})
	t.Run("帶旗標：算式在第一個請求之前，5 題各 1 個請求", func(t *testing.T) {
		writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
		var buf bytes.Buffer
		api := &searchFakeAPI{clock: &searchClock{t: fixedNow}}
		api.before = func() {
			if !strings.Contains(buf.String(), "$0.7506") {
				t.Errorf("request sent before the cost formula was printed")
			}
		}
		runSearchPaidFake(t, true, api, nil, &buf)
		if len(api.sent) != 5 {
			t.Fatalf("requests = %d, want 5", len(api.sent))
		}
		texts := map[string]string{}
		for _, c := range loadSearchCorpus(t) {
			texts[c.ID] = c.Text
		}
		for i, id := range []string{"O01", "O07", "O12", "O19", "O22"} {
			for _, want := range []string{texts[id], `"max_uses":2`, `"model":"claude-haiku-5-5"`} {
				if !strings.Contains(api.sent[i], want) {
					t.Errorf("request %d lacks %q: %s", i+1, want, api.sent[i])
				}
			}
		}
	})
	t.Run("base URL 指到別的主機", func(t *testing.T) {
		writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
		t.Setenv("ANTHROPIC_BASE_URL", "https://other.example.com")
		api := &searchFakeAPI{clock: &searchClock{t: fixedNow}}
		ok, out := runSearchPaidFake(t, true, api, nil, &bytes.Buffer{})
		if ok || len(api.sent) != 0 || !strings.HasPrefix(lastLine(out), "SEARCHPAID VERDICT: FAIL ") {
			t.Errorf("ok = %v, requests = %d, output:\n%s", ok, len(api.sent), out)
		}
	})
	for url, allowed := range map[string]bool{
		"https://api.anthropic.com/v1/messages":               true,
		"http://api.anthropic.com/v1/messages":                false,
		"https://other.example.com/v1/messages":               false,
		"https://api.anthropic.com.other.example.com/v1/test": false,
	} {
		t.Run(url, func(t *testing.T) {
			api := &searchFakeAPI{clock: &searchClock{t: fixedNow}}
			err := sendSearchPaid(t, &searchPaidTransport{base: api}, url)
			if (err == nil) != allowed || (len(api.sent) == 1) != allowed {
				t.Errorf("error = %v, requests = %d, allowed = %v", err, len(api.sent), allowed)
			}
		})
	}
	t.Run("第 6 個請求拒送", func(t *testing.T) {
		api := &searchFakeAPI{clock: &searchClock{t: fixedNow}}
		transport := &searchPaidTransport{base: api}
		for i := range 6 {
			err := sendSearchPaid(t, transport, "https://api.anthropic.com/v1/messages")
			if (err != nil) != (i == 5) {
				t.Errorf("request %d error = %v", i+1, err)
			}
		}
		if len(api.sent) != 5 {
			t.Errorf("requests = %d, want 5", len(api.sent))
		}
	})
}

func sendSearchPaid(t *testing.T, transport http.RoundTripper, url string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

// [F1227-54] 付費報告：每一個條件都能單獨讓它不過，只有 PASS 回 true.
func TestSearchCheckPaidReport(t *testing.T) {
	// on 只改第 n 題的回應.
	on := func(n int, f func(*searchAPIReply)) func(int, *searchAPIReply) {
		return func(i int, r *searchAPIReply) {
			if i == n {
				f(r)
			}
		}
	}
	every := func(f func(*searchAPIReply)) func(int, *searchAPIReply) {
		return func(_ int, r *searchAPIReply) { f(r) }
	}
	noSource := func(r *searchAPIReply) { r.urls = nil }
	tokens := func(in, write, read int) func(*searchAPIReply) {
		return func(r *searchAPIReply) {
			r.usage = map[string]any{
				"input_tokens": in, "output_tokens": 1000, "cache_creation_input_tokens": write, "cache_read_input_tokens": read,
			}
		}
	}
	// status 網址含某段字就回那個狀態.
	status := func(codes map[string]int) func(string) int {
		return func(url string) int {
			for part, code := range codes {
				if strings.Contains(url, part) {
					return code
				}
			}
			return http.StatusOK
		}
	}
	twoLinks := func(r *searchAPIReply) { r.urls = []string{"https://good.example.com/a", "https://good.example.com/b"} }
	tests := []struct {
		name    string
		change  func(int, *searchAPIReply)
		link    func(string) int
		verdict string
		want    string
	}{
		{"有來源", nil, nil, "PASS", "sourced=5/5 max_seconds=1.0 searches=10 cost_usd=0.1000"},
		{"全部無來源", every(noSource), nil, "FAIL", "sourced=0/5"},
		{"1 題無來源", on(4, noSource), nil, "PASS", "sourced=4/5"},
		{"2 題無來源", func(i int, r *searchAPIReply) {
			if i >= 4 {
				noSource(r)
			}
		}, nil, "FAIL", "sourced=3/5"},
		{"連結 404", nil, status(map[string]int{"/q2": 404}), "FAIL", ""},
		{"連結連不上", nil, status(map[string]int{"/q2": 0}), "FAIL", ""},
		{"連結 403", nil, status(map[string]int{"/q2": 403}), "MANUAL", ""},
		{"連結 401 與 429", nil, status(map[string]int{"/q1": 401, "/q2": 429}), "MANUAL", ""},
		{"同題 403 與 404", on(1, twoLinks), status(map[string]int{"/a": 403, "/b": 404}), "FAIL", ""},
		{"同題 404 與 200", on(1, twoLinks), status(map[string]int{"/a": 404}), "PASS", ""},
		{"要人工點但另一題沒上網", on(5, func(r *searchAPIReply) { r.searches = 0 }), status(map[string]int{"/q1": 403}), "FAIL", ""},
		{"搜尋 0 次", on(3, func(r *searchAPIReply) { r.searches = 0 }), nil, "FAIL", "searches=8"},
		{"搜尋 3 次", on(3, func(r *searchAPIReply) { r.searches = 3 }), nil, "FAIL", "searches=11"},
		{"耗時 40 秒", on(2, func(r *searchAPIReply) { r.delay = 40 * time.Second }), nil, "PASS", "max_seconds=40.0"},
		{"耗時 41 秒", on(2, func(r *searchAPIReply) { r.delay = 41 * time.Second }), nil, "FAIL", "max_seconds=41.0"},
		{"查詢沒成功", on(2, func(r *searchAPIReply) { r.text = "" }), nil, "FAIL", "sourced=4/5"},
		{"沒有 usage", on(2, func(r *searchAPIReply) { r.usage = map[string]any{} }), nil, "FAIL", "cost_usd=unknown"},
		{"低價檔上緣", every(tokens(100_000, 0, 0)), nil, "PASS", "cost_usd=0.1650"},
		{"超過 10 萬走高價檔", every(tokens(60_000, 40_000, 1)), nil, "PASS", "cost_usd=0.4250"},
		{"輸入 200,000", on(2, tokens(100_000, 60_000, 40_000)), nil, "PASS", ""},
		{"輸入 200,001", on(2, tokens(100_000, 60_000, 40_001)), nil, "FAIL", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
			api := &searchFakeAPI{clock: &searchClock{t: fixedNow}, change: tt.change}
			ok, out := runSearchPaidFake(t, true, api, tt.link, &bytes.Buffer{})
			last := lastLine(out)
			if !strings.HasPrefix(last, "SEARCHPAID VERDICT: "+tt.verdict+" ") || !strings.Contains(last, tt.want) {
				t.Errorf("last line = %q, want verdict %s with %q", last, tt.verdict, tt.want)
			}
			if ok != (tt.verdict == "PASS") {
				t.Errorf("ok = %v with verdict %s", ok, tt.verdict)
			}
			if strings.Contains(out, "SENTINEL-") {
				t.Errorf("key in output:\n%s", out)
			}
		})
	}
	t.Run("供應商錯誤本文帶金鑰", func(t *testing.T) {
		writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
		var logs bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(old)
		api := &searchFakeAPI{clock: &searchClock{t: fixedNow}, change: every(func(r *searchAPIReply) { r.status = 401 })}
		_, out := runSearchPaidFake(t, true, api, nil, &bytes.Buffer{})
		if strings.Contains(out+logs.String(), "SENTINEL-") || !strings.Contains(out, "http=401") {
			t.Errorf("out:\n%s\nlogs:\n%s", out, logs.String())
		}
	})
	// 走整條路時，沒有 usage 的題搜尋次數也是 0，所以這一列直接餵給判定函式.
	t.Run("沒有 usage 但有搜尋次數", func(t *testing.T) {
		results := make([]searchPaidResult, 5)
		for i := range results {
			results[i] = searchPaidResult{searched: true, hasUsage: true, usage: searchUsage{searches: 1}, links: []int{200}}
		}
		results[2].hasUsage = false
		if got := judgeSearchPaid(results); got != "FAIL" {
			t.Errorf("verdict = %s, want FAIL", got)
		}
	})
	t.Run("答案段殘留網址", func(t *testing.T) {
		source := "\n\n來源：\n1. 標題\nhttps://good.example.com/a"
		for answer, want := range map[string]string{"詳見官網。": "PASS", "詳見 www.x.tw。": "FAIL", "詳見 HTTP://x.tw。": "FAIL"} {
			results := make([]searchPaidResult, 5)
			for i := range results {
				results[i] = searchPaidResult{
					reply: "答案。" + source, searched: true, hasUsage: true, usage: searchUsage{searches: 1}, links: []int{200},
				}
			}
			results[2].reply = answer + source
			if got := judgeSearchPaid(results); got != want {
				t.Errorf("answer %q: verdict = %s, want %s", answer, got, want)
			}
		}
	})
	t.Run("每題報告：超過 20 秒另印 WARN，費用註明上估", func(t *testing.T) {
		for delay, warns := range map[time.Duration]int{20 * time.Second: 0, 21 * time.Second: 1} {
			writeSearchKey(t, "ANTHROPIC_API_KEY_FILE", "SENTINEL-claude")
			api := &searchFakeAPI{clock: &searchClock{t: fixedNow}, change: on(2, func(r *searchAPIReply) { r.delay = delay })}
			_, out := runSearchPaidFake(t, true, api, nil, &bytes.Buffer{})
			if got := strings.Count(out, "WARN"); got != warns {
				t.Errorf("delay %v: WARN lines = %d, want %d", delay, got, warns)
			}
			if !strings.Contains(out, "cost_usd=0.0200（上估）") {
				t.Errorf("per-question cost is not marked as an upper estimate:\n%s", out)
			}
		}
	})
	t.Run("連結檢查器", func(t *testing.T) {
		var header http.Header
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header = r.Header.Clone()
			w.WriteHeader(http.StatusForbidden)
		}))
		check := searchCheckLink(srv.Client())
		if got := check(context.Background(), srv.URL); got != http.StatusForbidden {
			t.Errorf("status = %d, want 403", got)
		}
		if header.Get("User-Agent") != "Mozilla/5.0 (compatible; link-check)" || header.Get("X-Api-Key")+header.Get("Authorization") != "" {
			t.Errorf("headers = %v", header)
		}
		srv.Close()
		if got := check(context.Background(), srv.URL); got != 0 {
			t.Errorf("closed server status = %d, want 0", got)
		}
	})
}
