package ai

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// floorGroq 建一個只有 groq 的路由器；每個案例都用全新的 Router，避免 promote 改掉共用候選順序.
func floorGroq(models []string, script []fakeReply, settings *Settings) (*Router, *fakeProvider) {
	groq := &fakeProvider{name: "groq", models: textModels(models...), script: script}
	if settings == nil {
		settings = &Settings{}
	}
	settings.TextOrder = []string{"groq"}
	r, _ := newTestRouter(settings, groq)
	return r, groq
}

var floorOK = []fakeReply{{text: "ok"}}

// [F1209-21] 小模型在前時，有下限只會打到 20B 以上的；沒下限維持原行為（第一個就是小模型）.
func TestRouterMinParamsSkipsSmallModels(t *testing.T) {
	models := []string{"allam-2-7b", "llama-3.1-8b-instant", "openai/gpt-oss-20b"}
	tests := []struct {
		name  string
		floor float64
		want  []string
	}{
		{"floor 20 skips both small models", 20, []string{"openai/gpt-oss-20b"}},
		{"no floor keeps today's first pick", 0, []string{"allam-2-7b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, groq := floorGroq(models, floorOK, nil) // 全新 Router 與全新假 provider
			res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: tt.floor})
			if !res.OK() || res.Provider != "groq" {
				t.Fatalf("result = %+v", res)
			}
			if !reflect.DeepEqual(groq.calls, tt.want) {
				t.Errorf("calls = %v, want %v", groq.calls, tt.want)
			}
		})
	}
}

// [F1209-21] 邊界：20B 等於下限放行（嚴格小於才跳過）.
func TestRouterMinParamsBoundary(t *testing.T) {
	tests := []struct {
		name   string
		models []string
		want   []string
		wantOK bool
	}{
		{"big models none skipped", []string{
			"qwen/qwen3.8-27b", "nvidia/nemotron-3-ultra-550b-a55b", "nvidia/nemotron-3-nano-omni-30b-a3b-reasoning", "openai/gpt-oss-20b",
		}, []string{"qwen/qwen3.8-27b"}, true},
		{"single candidate exactly 20B is allowed", []string{"x-20b"}, []string{"x-20b"}, true},
		{"19.9B is skipped", []string{"x-19.9b", "y-30b"}, []string{"y-30b"}, true},
		{"only 19.9B leaves nothing to call", []string{"x-19.9b"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, groq := floorGroq(tt.models, floorOK, nil)
			res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})
			if res.OK() != tt.wantOK {
				t.Errorf("OK = %v, want %v (%+v)", res.OK(), tt.wantOK, res)
			}
			if !reflect.DeepEqual(groq.calls, tt.want) {
				t.Errorf("calls = %v, want %v", groq.calls, tt.want)
			}
		})
	}
}

// [F1209-21] 名字判不出參數量（gemini / claude）照常可用；名字帶 Nb 且 < 下限的才跳過（看名字、不看供應商）.
func TestRouterMinParamsUnknownSizeAllowed(t *testing.T) {
	tests := []struct {
		name   string
		models []string
		want   []string
	}{
		{"gemini first", []string{"gemini-2.5-flash", "claude-sonnet-x"}, []string{"gemini-2.5-flash"}},
		{"claude alone", []string{"claude-sonnet-x"}, []string{"claude-sonnet-x"}},
		{"gemma e4b is sized 4 and skipped", []string{"gemma-3n-e4b-it", "gemini-2.5-flash"}, []string{"gemini-2.5-flash"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, groq := floorGroq(tt.models, floorOK, nil)
			if res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20}); !res.OK() {
				t.Fatalf("result = %+v", res)
			}
			if !reflect.DeepEqual(groq.calls, tt.want) {
				t.Errorf("calls = %v, want %v", groq.calls, tt.want)
			}
		})
	}
}

// [F1209-21] 一家的候選全被濾掉：不呼叫、留下一行原因、換下一家；全部被濾的也可能發生在已試過別的模型之後.
func TestRouterAllCandidatesBelowFloorMovesToNextProvider(t *testing.T) {
	const line = "groq: 沒有達 20B 以上的可用模型，換下一家"
	t.Run("only small models", func(t *testing.T) {
		groq := &fakeProvider{name: "groq", models: textModels("allam-2-7b"), script: floorOK}
		gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: floorOK}
		r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)

		res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})

		if len(groq.calls) != 0 {
			t.Errorf("groq must not be called, calls = %v", groq.calls)
		}
		if res.Provider != "gemini" || !reflect.DeepEqual(gemini.calls, []string{"g"}) || res.Attempts != 1 {
			t.Errorf("want gemini answered with 1 attempt, got %+v gemini.calls=%v", res, gemini.calls)
		}
		if n := countLine(res.Errors, line); n != 1 || len(res.Errors) != 1 {
			t.Errorf("errors = %q, want exactly one %q", res.Errors, line)
		}
	})
	t.Run("floored after a real attempt failed", func(t *testing.T) {
		groq := &fakeProvider{
			name: "groq", models: textModels("openai/gpt-oss-20b", "allam-2-7b"),
			script: []fakeReply{{err: errors.New("boom")}},
		}
		gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: floorOK}
		r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)

		res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})

		if !reflect.DeepEqual(groq.calls, []string{"openai/gpt-oss-20b"}) || res.Provider != "gemini" {
			t.Fatalf("groq.calls = %v, result %+v", groq.calls, res)
		}
		if countLine(res.Errors, line) != 1 || len(res.Errors) != 2 {
			t.Errorf("errors = %q, want the failed attempt plus one floor line", res.Errors)
		}
	})
}

func countLine(lines []string, want string) int {
	n := 0
	for _, l := range lines {
		if l == want {
			n++
		}
	}
	return n
}

// [F1209-21] Settings.Models 指定清單也要過濾，而且不改到清單本身、不列模型.
func TestRouterMinParamsAppliesToConfiguredList(t *testing.T) {
	r, groq := floorGroq(nil, floorOK, &Settings{Models: map[string][]string{"groq": {"allam-2-7b", "openai/gpt-oss-20b"}}})

	res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})

	if !res.OK() || !reflect.DeepEqual(groq.calls, []string{"openai/gpt-oss-20b"}) {
		t.Errorf("calls = %v, result %+v", groq.calls, res)
	}
	if groq.listCalls != 0 {
		t.Errorf("listCalls = %d, configured list must not list models", groq.listCalls)
	}
	if got := r.settings.Models["groq"]; !reflect.DeepEqual(got, []string{"allam-2-7b", "openai/gpt-oss-20b"}) {
		t.Errorf("Settings.Models was mutated: %v", got)
	}
}

// [F1209-21] 過濾只在挑選當下，不能修剪共用候選快取：成功的模型會被 promote 到最前面，
// 所以第二個請求（沒下限）第一個呼叫失敗後，必須還能走到 allam-2-7b.
func TestRouterMinParamsDoesNotMutateCandidateCache(t *testing.T) {
	r, groq := floorGroq([]string{"allam-2-7b", "openai/gpt-oss-20b"},
		[]fakeReply{{text: "ok"}, {err: &APIError{Status: 500, Message: "boom"}}, {text: "ok"}}, nil)

	if res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20}); !res.OK() {
		t.Fatalf("first request: %+v", res)
	}
	if res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 0}); !res.OK() {
		t.Fatalf("second request: %+v", res)
	}

	want := []string{"openai/gpt-oss-20b", "openai/gpt-oss-20b", "allam-2-7b"}
	if !reflect.DeepEqual(groq.calls, want) {
		t.Errorf("calls = %v, want %v", groq.calls, want)
	}
}

// [F1209-21] 被跳過的模型不算 Attempts、不佔 MaxAttempts / MaxTotalAttempts.
func TestRouterMinParamsSkipsDoNotConsumeAttempts(t *testing.T) {
	r, groq := floorGroq(
		[]string{"a-7b", "b-8b", "c-3b", "bad-20b", "good-30b"},
		[]fakeReply{{err: errors.New("boom")}, {text: "ok"}},
		&Settings{MaxAttempts: 4, MaxTotalAttempts: 3},
	)

	res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})

	if !res.OK() || res.Model != "good-30b" {
		t.Fatalf("result = %+v", res)
	}
	if !reflect.DeepEqual(groq.calls, []string{"bad-20b", "good-30b"}) {
		t.Errorf("calls = %v", groq.calls)
	}
	if res.Attempts != 2 {
		t.Errorf("Attempts = %d, want 2 (only p.Call counts)", res.Attempts)
	}
}

// [F1209-22] MinAttempt 同時放寬單次與每家預算；沒設時維持 8 秒單次.
func TestRouterMinAttemptRaisesAttemptAndBudget(t *testing.T) {
	p := &ctxProvider{}
	r, _ := newTestRouter(&Settings{}, p)

	if res := r.Complete(context.Background(), &Request{Prompt: "p", Order: []string{"ctx"}, MinAttempt: 20 * time.Second}); res.Text != "ok" {
		t.Fatalf("call failed: %+v", res)
	}
	if p.remaining <= defaultProviderBudget || p.remaining > 20*time.Second {
		t.Errorf("MinAttempt 20s got %v, want more than %v and at most 20s", p.remaining, defaultProviderBudget)
	}

	r.Complete(context.Background(), &Request{Prompt: "p", Order: []string{"ctx"}})
	if p.remaining > defaultAttemptTimeout {
		t.Errorf("no MinAttempt got %v, want at most %v", p.remaining, defaultAttemptTimeout)
	}
}

// [F1209-22] 呼叫端期限仍優先於 MinAttempt.
func TestRouterMinAttemptRespectsCallerDeadline(t *testing.T) {
	p := &ctxProvider{}
	r, _ := newTestRouter(&Settings{}, p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r.Complete(ctx, &Request{Prompt: "p", Order: []string{"ctx"}, MinAttempt: 20 * time.Second})

	if p.remaining <= 0 || p.remaining > 5*time.Second {
		t.Errorf("caller's 5s deadline must cap the call, got %v", p.remaining)
	}
}

// [F1209-22] 看圖（15 秒）與 MinAttempt 取較大者.
func TestRouterMinAttemptWithVisionTakesMax(t *testing.T) {
	img := []Image{{MIME: "image/jpeg", Data: []byte{1}}}
	tests := []struct {
		name       string
		minAttempt time.Duration
		above      time.Duration
		atMost     time.Duration
	}{
		{"min attempt larger than vision", 20 * time.Second, visionAttemptTimeout, 20 * time.Second},
		{"vision larger than min attempt", 10 * time.Second, 10 * time.Second, visionAttemptTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &ctxProvider{}
			r, _ := newTestRouter(&Settings{}, p)
			if res := r.Complete(context.Background(), &Request{Prompt: "p", Images: img, Order: []string{"ctx"}, MinAttempt: tt.minAttempt}); res.Text != "ok" {
				t.Fatalf("call failed: %+v", res)
			}
			if p.remaining <= tt.above || p.remaining > tt.atMost {
				t.Errorf("got %v, want more than %v and at most %v", p.remaining, tt.above, tt.atMost)
			}
		})
	}
}

// [F1209-21] 兩個輸入共用的正規化：rankModels 與過濾看同一個參數量.
func TestModelParamsBMatchesRankNormalisation(t *testing.T) {
	tests := []struct {
		id   string
		want float64
	}{
		{"openai/gpt-oss-20b", 20},
		{"NVIDIA/Nemotron-3-Ultra-550B-A55B", 550},
		{"gemini-2.5-flash", 0},
		{"org/20b-team/x-8b", 8},
	}
	for _, tt := range tests {
		if got := modelParamsB(tt.id); got != tt.want {
			t.Errorf("modelParamsB(%q) = %v, want %v", tt.id, got, tt.want)
		}
	}
	if !strings.Contains(strings.Join(rankModels([]string{"a/x-7b", "a/x-70b"}, &rankRules{}), ","), "x-70b,a/x-7b") {
		t.Errorf("rankModels ordering changed")
	}
}
