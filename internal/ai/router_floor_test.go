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
	const (
		line        = "groq: 沒有達 20B 以上的可用模型，換下一家"
		noOtherLine = "groq: 沒有其他達 20B 以上、可再試的模型，換下一家"
	)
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
		if countLine(res.Errors, noOtherLine) != 1 || len(res.Errors) != 2 {
			t.Errorf("errors = %q, want the failed attempt plus %q", res.Errors, noOtherLine)
		}
	})
	t.Run("floored after a rate limited attempt", func(t *testing.T) {
		groq := &fakeProvider{
			name: "groq", models: textModels("openai/gpt-oss-20b", "allam-2-7b"),
			script: []fakeReply{limitedReply},
		}
		gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: floorOK}
		r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)

		res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})

		if res.Provider != "gemini" || countLine(res.Errors, noOtherLine) != 1 || countLine(res.Errors, line) != 0 {
			t.Errorf("result %+v, want gemini after exactly one %q", res, noOtherLine)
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

// reserveFail 建一個每個模型都回同一個錯誤的文字供應商.
func reserveFail(name string, err error, models ...string) *fakeProvider {
	return &fakeProvider{name: name, models: textModels(models...), script: []fakeReply{{err: err}}}
}

// [F1209-25] 重播情境：groq 429（<20B 被濾）、gemini 兩個模型都 429、nvidia 可用.
// 帶 ReserveLater 時每家各 1 次，nvidia 被試到；不帶（正對照）時 3 次用在前兩家、nvidia 沒被呼叫.
func TestRouterReserveLaterReachesLastProvider(t *testing.T) {
	tests := []struct {
		name         string
		reserve      bool
		wantGemini   []string
		wantNvidia   []string
		wantOK       bool
		wantProvider string
	}{
		{"reserve on", true, []string{"g1"}, []string{"n1"}, true, "nvidia"},
		{"reserve off", false, []string{"g1", "g2"}, nil, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groq := reserveFail("groq", groqTPM429, "qwen/qwen3.8-27b", "allam-2-7b", "llama-3.1-8b-instant")
			gemini := reserveFail("gemini", groqTPM429, "g1", "g2")
			nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: floorOK}
			r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia"}}, groq, gemini, nvidia)

			res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20, ReserveLater: tt.reserve})

			if res.OK() != tt.wantOK || res.Provider != tt.wantProvider || res.Attempts != 3 {
				t.Errorf("res = %+v, want ok=%v provider=%q attempts=3", res, tt.wantOK, tt.wantProvider)
			}
			if !reflect.DeepEqual(groq.calls, []string{"qwen/qwen3.8-27b"}) {
				t.Errorf("groq.calls = %v", groq.calls)
			}
			if !reflect.DeepEqual(gemini.calls, tt.wantGemini) {
				t.Errorf("gemini.calls = %v, want %v", gemini.calls, tt.wantGemini)
			}
			if !reflect.DeepEqual(nvidia.calls, tt.wantNvidia) {
				t.Errorf("nvidia.calls = %v, want %v", nvidia.calls, tt.wantNvidia)
			}
		})
	}
}

// [F1209-25] 四家都失敗：預留不會超過總上限 3，第四家不被呼叫.
func TestRouterReserveLaterKeepsTotalCap(t *testing.T) {
	plain := errors.New("boom")
	groq := reserveFail("groq", plain, "a1", "a2", "a3")
	gemini := reserveFail("gemini", plain, "b1", "b2", "b3")
	nvidia := reserveFail("nvidia", plain, "c1", "c2", "c3")
	extra := reserveFail("extra", plain, "d1", "d2", "d3")
	r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia", "extra"}}, groq, gemini, nvidia, extra)

	res := r.Complete(context.Background(), &Request{Prompt: "p", ReserveLater: true})

	if res.OK() || res.Attempts != 3 || len(groq.calls) != 1 || len(gemini.calls) != 1 || len(nvidia.calls) != 1 || len(extra.calls) != 0 {
		t.Errorf("res=%+v groq=%v gemini=%v nvidia=%v extra=%v", res, groq.calls, gemini.calls, nvidia.calls, extra.calls)
	}
}

// [F1209-25] 只設定 groq 一家（TextOrder 還列著沒設定的 gemini、nvidia）：沒設定的不預留，groq 用滿 3 次.
func TestRouterReserveLaterSoleProviderUsesAllAttempts(t *testing.T) {
	groq := reserveFail("groq", errors.New("boom"), "m1", "m2", "m3", "m4")
	r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia"}}, groq)

	res := r.Complete(context.Background(), &Request{Prompt: "p", ReserveLater: true})

	if res.OK() || len(groq.calls) != 3 {
		t.Errorf("groq.calls = %v (want 3 entries), res = %+v", groq.calls, res)
	}
}

// [F1209-25] 第一家只分到 1 次：429 不原地等（等完也不會再試同一家）；不帶欄位（正對照）時有次數就會等.
func TestRouterReserveLaterDoesNotWaitOutRateLimitWithNoAttemptLeft(t *testing.T) {
	tests := []struct {
		name         string
		reserve      bool
		wantSleeps   int
		wantProvider string
	}{
		{"reserve on", true, 0, "nvidia"},
		{"reserve off", false, 1, "groq"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groq := &fakeProvider{name: "groq", models: textModels("qwen", "llama"), script: []fakeReply{{err: groqTPM429}, {text: "ok"}}}
			nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: floorOK}
			gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: floorOK}
			r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "nvidia", "gemini"}, RateLimitWait: 8 * time.Second}, groq, nvidia, gemini)

			res := r.Complete(context.Background(), &Request{Prompt: "p", ReserveLater: tt.reserve})

			if len(clock.sleeps) != tt.wantSleeps || !res.OK() || res.Provider != tt.wantProvider {
				t.Errorf("res=%+v sleeps=%v groq=%v", res, clock.sleeps, groq.calls)
			}
			if tt.reserve && !reflect.DeepEqual(groq.calls, []string{"qwen"}) {
				t.Errorf("groq.calls = %v, want [qwen]", groq.calls)
			}
			if !tt.reserve && len(groq.calls) < 2 {
				t.Errorf("groq.calls = %v, want a retry", groq.calls)
			}
		})
	}
}

// [F1209-25] 看圖請求有沒有帶 ReserveLater 結果一樣（看圖本來就留）.
func TestRouterReserveLaterVisionUnchanged(t *testing.T) {
	run := func(reserve bool) (Result, []string, []string, []string) {
		timeout := &APIError{Status: 504, Message: "逾時無回應"}
		groq := &fakeProvider{name: "groq", models: map[Capability][]string{Vision: {"qwen"}}, script: []fakeReply{{err: groqTPM429}}}
		nvidia := &fakeProvider{name: "nvidia", models: map[Capability][]string{Vision: {"vl", "nano"}}, script: []fakeReply{{err: timeout}}}
		gemini := &fakeProvider{name: "gemini", models: map[Capability][]string{Vision: {"flash"}}, script: []fakeReply{{text: validJSON}}}
		r, _ := newTestRouter(&Settings{VisionOrder: []string{"groq", "nvidia", "gemini"}}, groq, nvidia, gemini)
		res := r.Complete(context.Background(), &Request{Prompt: "p", ReserveLater: reserve, Images: []Image{{MIME: "image/jpeg", Data: []byte{1}}}})
		return res, groq.calls, nvidia.calls, gemini.calls
	}
	resOff, gOff, nOff, mOff := run(false)
	resOn, gOn, nOn, mOn := run(true)
	if resOff.Provider != "gemini" || resOff.Attempts != 3 {
		t.Fatalf("control (reserve off) = %+v, want gemini after 3 attempts", resOff)
	}
	if !reflect.DeepEqual(resOff, resOn) || !reflect.DeepEqual(gOff, gOn) || !reflect.DeepEqual(nOff, nOn) || !reflect.DeepEqual(mOff, mOn) {
		t.Errorf("vision must not change: off=%+v/%v/%v/%v on=%+v/%v/%v/%v", resOff, gOff, nOff, mOff, resOn, gOn, nOn, mOn)
	}
}

// reserveProbe [F1209-27] 真時鐘測試用的假供應商：stall 時卡到 ctx 結束，並記錄每次呼叫當下離 ctx 期限還剩多久.
type reserveProbe struct {
	name      string
	models    map[Capability][]string
	stall     bool
	err       error
	text      string
	calls     []string
	remaining []time.Duration
}

func (p *reserveProbe) Name() string { return p.name }

func (p *reserveProbe) Candidates(_ context.Context, c Capability) ([]string, error) {
	return p.models[c], nil
}

func (p *reserveProbe) Call(ctx context.Context, model string, _ *Request) (string, error) {
	p.calls = append(p.calls, model)
	if d, ok := ctx.Deadline(); ok {
		p.remaining = append(p.remaining, time.Until(d))
	}
	if p.stall {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return p.text, p.err
}

// [F1209-27] 真時鐘：第一家卡住時，ReserveLater 替後面每家各留 ReserveSlice 的時間；控制組（不帶）後面兩家沒時間.
func TestRouterReserveLaterKeepsTimeForLaterProviders(t *testing.T) {
	const slow = "qwen/qwen3.8-27b"
	newProviders := func() (*reserveProbe, *reserveProbe, *reserveProbe) {
		return &reserveProbe{name: "groq", models: textModels(slow), stall: true},
			&reserveProbe{name: "gemini", models: textModels("g1"), err: errors.New("boom")},
			&reserveProbe{name: "nvidia", models: textModels("n1"), text: "{}"}
	}
	settings := func() *Settings {
		return &Settings{
			TextOrder: []string{"groq", "gemini", "nvidia"}, AttemptTimeout: time.Second, ProviderBudget: time.Second, ReserveSlice: 100 * time.Millisecond,
		}
	}
	tests := []struct {
		name       string
		reserve    bool
		window     time.Duration // 0 = 沒有呼叫端期限
		wantOK     bool
		wantGemini []string
		wantNvidia []string
		minRemain  time.Duration // groq 呼叫當下剩餘時間下界（開區間）
		maxRemain  time.Duration // 上界（含）
		groqOnly   bool          // true = 只斷言 groq（後面兩家拿到多少時間取決於剩下的窗口，不在這一列的判定範圍）
	}{
		{"reserve on", true, 600 * time.Millisecond, true, []string{"g1"}, []string{"n1"}, 0, 450 * time.Millisecond, false},
		{"control (reserve off)", false, 600 * time.Millisecond, false, nil, nil, 499 * time.Millisecond, time.Second, false},
		{"window shorter than reservations", true, 150 * time.Millisecond, false, nil, nil, 0, 110 * time.Millisecond, true},
		{"no caller deadline", true, 0, true, []string{"g1"}, []string{"n1"}, 450 * time.Millisecond, time.Second, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groq, gemini, nvidia := newProviders() // 每個子測試全新 Router 與全新假 provider
			r := NewRouter(settings(), groq, gemini, nvidia)
			ctx := context.Background()
			if tt.window > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.window)
				defer cancel()
			}

			res := r.Complete(ctx, &Request{Prompt: "p", MinParamsB: 20, ReserveLater: tt.reserve})

			if !tt.groqOnly && res.OK() != tt.wantOK {
				t.Errorf("res = %+v, want ok=%v", res, tt.wantOK)
			}
			if !tt.groqOnly && tt.wantOK && (res.Provider != "nvidia" || res.Attempts != 3) {
				t.Errorf("res = %+v, want nvidia after 3 attempts", res)
			}
			if !reflect.DeepEqual(groq.calls, []string{slow}) || len(groq.remaining) != 1 {
				t.Fatalf("groq.calls = %v remaining = %v", groq.calls, groq.remaining)
			}
			if got := groq.remaining[0]; got <= tt.minRemain || got > tt.maxRemain {
				t.Errorf("groq remaining = %v, want in (%v, %v]", got, tt.minRemain, tt.maxRemain)
			}
			if tt.groqOnly {
				return
			}
			if !reflect.DeepEqual(gemini.calls, tt.wantGemini) {
				t.Errorf("gemini.calls = %v, want %v", gemini.calls, tt.wantGemini)
			}
			if !reflect.DeepEqual(nvidia.calls, tt.wantNvidia) {
				t.Errorf("nvidia.calls = %v, want %v", nvidia.calls, tt.wantNvidia)
			}
		})
	}

	// [F1209-27] 看圖不吃時間保留（本來就留次數）：帶保留時第一家會被壓到約 400ms，這裡必須仍有 >= 500ms.
	t.Run("vision keeps full window", func(t *testing.T) {
		vm := map[Capability][]string{Vision: {"v1"}}
		groq := &reserveProbe{name: "groq", models: vm, stall: true}
		gemini := &reserveProbe{name: "gemini", models: vm, err: errors.New("boom")}
		nvidia := &reserveProbe{name: "nvidia", models: vm, text: "{}"}
		r := NewRouter(&Settings{
			VisionOrder: []string{"groq", "gemini", "nvidia"}, AttemptTimeout: time.Second, ProviderBudget: time.Second, ReserveSlice: 100 * time.Millisecond,
		}, groq, gemini, nvidia)
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()

		r.Complete(ctx, &Request{Prompt: "p", ReserveLater: true, Images: []Image{{MIME: "image/jpeg", Data: []byte{1}}}})

		if len(groq.remaining) != 1 || groq.remaining[0] < 500*time.Millisecond {
			t.Errorf("groq remaining = %v, want >= 500ms (vision gets no time reservation)", groq.remaining)
		}
	})
}

// [F1209-27] ReserveSlice 預設 4 秒；零與負值套預設，正值保留.
func TestRouterReserveLaterSliceDefault(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{"zero gets default", 0, 4 * time.Second},
		{"negative gets default", -time.Second, 4 * time.Second},
		{"positive kept", 250 * time.Millisecond, 250 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRouter(&Settings{ReserveSlice: tt.in})
			if r.settings.ReserveSlice != tt.want {
				t.Errorf("ReserveSlice = %v, want %v", r.settings.ReserveSlice, tt.want)
			}
		})
	}
}

// listFailProvider [F1209-32] 列模型就失敗的假供應商.
type listFailProvider struct{ name string }

func (p *listFailProvider) Name() string { return p.name }

func (p *listFailProvider) Candidates(context.Context, Capability) ([]string, error) {
	return nil, errors.New("boom")
}

func (p *listFailProvider) Call(context.Context, string, *Request) (string, error) {
	return "", errors.New("must not be called")
}

// [F1209-32] 某家全部模型冷卻中時不能沉默：留一筆原因；下限與列模型錯誤已有原因的不重複記.
func TestRouterNamesProviderWithNoUsableModel(t *testing.T) {
	const silent = "沒有可用模型"
	countSilent := func(errs []string) int {
		n := 0
		for _, e := range errs {
			if strings.Contains(e, silent) {
				n++
			}
		}
		return n
	}

	t.Run("cooled provider named", func(t *testing.T) {
		// handleFailure → unusableFor：404 讓這個模型冷卻 24 小時（只冷卻模型，整家不冷卻），第二次 Complete 時 gemini 沒有可用模型.
		gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: []fakeReply{{err: nvidia404}}}
		nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: floorOK}
		r, _ := newTestRouter(&Settings{TextOrder: []string{"gemini", "nvidia"}}, gemini, nvidia)

		if first := r.Complete(context.Background(), &Request{Prompt: "p"}); !first.OK() || len(gemini.calls) != 1 {
			t.Fatalf("setup: first = %+v gemini.calls = %v", first, gemini.calls)
		}
		res := r.Complete(context.Background(), &Request{Prompt: "p"})

		if !res.OK() || res.Provider != "nvidia" {
			t.Fatalf("res = %+v, want nvidia answer", res)
		}
		if len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "gemini: "+silent) {
			t.Errorf("errors = %q, want exactly one entry starting with %q", res.Errors, "gemini: "+silent)
		}
		if len(gemini.calls) != 1 {
			t.Errorf("gemini.calls = %v, want still 1 (cooled model not retried)", gemini.calls)
		}
	})

	t.Run("floored keeps one reason", func(t *testing.T) {
		groq := &fakeProvider{name: "groq", models: textModels("allam-2-7b"), script: floorOK}
		gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: floorOK}
		r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)

		res := r.Complete(context.Background(), &Request{Prompt: "p", MinParamsB: 20})

		if !res.OK() || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "沒有達 20B") || countSilent(res.Errors) != 0 {
			t.Errorf("res = %+v, want only the floor reason", res)
		}
	})

	t.Run("list error keeps one reason", func(t *testing.T) {
		gemini := &listFailProvider{name: "gemini"}
		nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: floorOK}
		r, _ := newTestRouter(&Settings{TextOrder: []string{"gemini", "nvidia"}}, gemini, nvidia)

		res := r.Complete(context.Background(), &Request{Prompt: "p"})

		if !res.OK() || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "gemini(list)") || countSilent(res.Errors) != 0 {
			t.Errorf("res = %+v, want only the list error", res)
		}
	})
}
