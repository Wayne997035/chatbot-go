package ai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 429 案例用的腳本回覆與順序檢查.
var limitedReply = fakeReply{err: &APIError{Status: 429, Message: "rate limited"}}

func complete(r *Router) Result { return r.Complete(context.Background(), textReq()) }

func joinedErrors(res *Result) string { return strings.Join(res.Errors, "\n") }

// [F1224-01] 限流中的模型讓位給後面的供應商；一個都沒得試的供應商留一行原因.
func TestRouterRateLimitedModelsYieldToLaterProviders(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("m1", "m2", "m3"), script: []fakeReply{limitedReply}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: []fakeReply{{err: &APIError{Status: 503}}}}
	nvidia := &fakeProvider{name: "nvidia", models: textModels("n"), script: []fakeReply{{text: "ok"}}}
	r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia"}}, groq, gemini, nvidia)

	if first := complete(r); first.OK() || joinCalls(groq) != "m1,m2,m3" {
		t.Fatalf("first request: groq calls = %v res = %+v", groq.calls, first)
	}
	res := complete(r)

	if len(groq.calls) != 3 {
		t.Errorf("rate limited groq models must not be tried first, calls = %v", groq.calls)
	}
	if res.Provider != "nvidia" || res.Attempts != 2 || len(gemini.calls) != 1 {
		t.Errorf("res = %+v gemini calls = %v", res, gemini.calls)
	}
	all := joinedErrors(&res)
	if !strings.Contains(all, "groq: 模型剛被限流，先試下一家") || strings.Contains(all, "沒有可用模型") {
		t.Errorf("errors = %v", res.Errors)
	}
}

// [F1224-01] 限流模型花 0 次，同家後面的模型拿得到名額.
func TestRouterRateLimitedProviderReachesThirdModel(t *testing.T) {
	gemini := &fakeProvider{name: "gemini", models: textModels("g1", "g2", "g3"), script: []fakeReply{limitedReply}}
	groq := &fakeProvider{name: "groq", models: textModels("m1", "m2", "m3"), script: []fakeReply{limitedReply, limitedReply, {text: "ok"}}}
	r, _ := newTestRouter(&Settings{TextOrder: []string{"gemini", "groq"}}, gemini, groq)

	complete(r)
	res := complete(r)

	if joinCalls(gemini) != "g1,g2,g3" || joinCalls(groq) != "m1,m2,m3" {
		t.Errorf("gemini calls = %v groq calls = %v", gemini.calls, groq.calls)
	}
	if res.Model != "m3" || res.Attempts != 3 {
		t.Errorf("res = %+v", res)
	}
}

// [F1224-02][F1224-03] 全部限流仍會實打；成功後解除延後.
func TestRouterAllRateLimitedStillTried(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("m1", "m2"), script: []fakeReply{limitedReply, limitedReply, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: []fakeReply{{text: "backup"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq)

	if first := complete(r); first.OK() || first.Attempts != 2 {
		t.Fatalf("first request = %+v", first)
	}
	clock.t = clock.t.Add(10 * time.Second)
	second := complete(r)
	if second.Model != "m1" || second.Attempts != 1 || joinCalls(groq) != "m1,m2,m1" {
		t.Fatalf("second pass must still try the limited model: %+v calls = %v", second, groq.calls)
	}
	if len(second.Errors) != 1 {
		t.Errorf("only the first-pass reason is expected, errors = %v", second.Errors)
	}
	r.providers["gemini"] = gemini
	clock.t = clock.t.Add(10 * time.Second)

	third := complete(r)

	if third.Model != "m1" || len(gemini.calls) != 0 {
		t.Errorf("a success must clear the deferral: %+v gemini calls = %v", third, gemini.calls)
	}
}

// [F1224-02] tried 兩輪共用：同一請求不重打同一模型.
func TestRouterSecondPassDoesNotRepeatModel(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("m0", "m1"), script: []fakeReply{limitedReply, {text: "ok"}, limitedReply}}
	r, _ := newTestRouter(&Settings{TextOrder: []string{"groq"}}, groq)

	if first := complete(r); first.Model != "m1" {
		t.Fatalf("first request = %+v", first)
	}
	second := complete(r)

	if joinCalls(groq) != "m0,m1,m1,m0" || second.Attempts != 2 {
		t.Errorf("calls = %v attempts = %d", groq.calls, second.Attempts)
	}
}

// [F1224-02] 呼叫端取消後不進第二輪.
func TestRouterSecondPassHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	groq := &fakeProvider{name: "groq", models: textModels("m1"), script: []fakeReply{{text: "ok"}}}
	gemini := &funcProvider{name: "gemini", models: []string{"g"}, fn: func(context.Context, string, *Request) (string, error) {
		cancel()
		return "", context.Canceled
	}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)
	r.limited[modelKey{"groq", Text, "m1"}] = clock.t.Add(time.Minute)

	res := r.Complete(ctx, textReq())

	if len(groq.calls) != 0 || res.OK() || gemini.callCount() != 1 {
		t.Errorf("no call may follow the cancellation: %+v groq calls = %v", res, groq.calls)
	}
}

// [F1224-03] 延後到期後模型回到原本的位置.
func TestRouterRateLimitCooldownExpires(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("m1"), script: []fakeReply{limitedReply}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: []fakeReply{{text: "ok"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)
	complete(r)
	start := clock.t

	clock.t = start.Add(30 * time.Second)
	complete(r)
	if len(groq.calls) != 1 {
		t.Fatalf("+30s must still be deferred, calls = %v", groq.calls)
	}
	clock.t = start.Add(61 * time.Second)
	complete(r)
	if len(groq.calls) != 2 {
		t.Errorf("+61s must try the model again, calls = %v", groq.calls)
	}
}

// [F1224-03] 延後時長夾在 60 秒到 10 分鐘.
func TestRateLimitCooldown(t *testing.T) {
	cases := []struct {
		name string
		err  *APIError
		want time.Duration
	}{
		{"no hint", &APIError{Status: 429}, time.Minute},
		{"short message hint", &APIError{Status: 429, Message: "Please try again in 6.5s."}, time.Minute},
		{"retry after", &APIError{Status: 429, RetryAfter: 3 * time.Minute}, 3*time.Minute + time.Second},
		{"too long", &APIError{Status: 429, RetryAfter: time.Hour}, 10 * time.Minute},
		{"unparseable number", &APIError{Status: 429, Message: "try again in 1.2.3s"}, time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rateLimitCooldown(tc.err); got != tc.want {
				t.Errorf("rateLimitCooldown = %v, want %v", got, tc.want)
			}
		})
	}
}

// [F1224-04] 原地等完重試的那次 429 不算延後.
func TestRouterWaitedRetryIsNotDeferred(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("m1"), script: []fakeReply{{err: groqTPM429}, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: []fakeReply{{text: "backup"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}, RateLimitWait: 8 * time.Second}, groq, gemini)

	res := complete(r)

	if res.Provider != "groq" || len(clock.sleeps) != 1 || len(gemini.calls) != 0 {
		t.Errorf("res = %+v sleeps = %v gemini calls = %v", res, clock.sleeps, gemini.calls)
	}
}

// [F1224-01] 只有 429 會延後；每日額度走既有的冷卻.
func TestRouterOnlyPlainRateLimitIsDeferred(t *testing.T) {
	for name, err := range map[string]error{"daily quota": geminiDaily, "503": &APIError{Status: 503}, "400": &APIError{Status: 400}} {
		t.Run(name, func(t *testing.T) {
			groq := &fakeProvider{name: "groq", models: textModels("m1"), script: []fakeReply{{err: err}}}
			r, _ := newTestRouter(&Settings{TextOrder: []string{"groq"}}, groq)
			complete(r)
			if len(r.limited) != 0 {
				t.Errorf("limited = %v", r.limited)
			}
		})
	}
}

// [F1224-01] 延後的鍵含能力：文字限流不影響看圖.
func TestRouterRateLimitIsPerCapability(t *testing.T) {
	both := map[Capability][]string{Text: {"m1"}, Vision: {"m1"}}
	groq := &fakeProvider{name: "groq", models: both, script: []fakeReply{limitedReply, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: both, script: []fakeReply{{text: "backup"}}}
	order := []string{"groq", "gemini"}
	r, _ := newTestRouter(&Settings{TextOrder: order, VisionOrder: order}, groq, gemini)
	complete(r)

	res := r.Complete(context.Background(), visionRequest())

	if res.Provider != "groq" {
		t.Errorf("a text rate limit must not defer the vision model: %+v", res)
	}
}

// errorFrom 讓 doJSON 對一個固定回應的 server 解析出錯誤.
func errorFrom(t *testing.T, status int, body string) *APIError {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body) // 測試 server，寫失敗會讓下面的斷言紅.
	}))
	defer srv.Close()
	var out struct{}
	err := doJSON(context.Background(), srv.Client(), http.MethodPost, srv.URL, nil, nil, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %v", err)
	}
	return apiErr
}

// [F1224-06] 400 只多印類型欄位；回應本文的其他內容不進摘要.
func TestShortError400CarriesTypeAndCodeOnly(t *testing.T) {
	cases := []struct {
		name, body, want, message string
	}{
		{
			name: "groq",
			body: `{"error":{"message":"PROMPT_CANARY 體重七十","type":"invalid_request_error",` +
				`"code":"json_validate_failed","failed_generation":"PROMPT_CANARY"}}`,
			want:    "p(m) 400 type=invalid_request_error code=json_validate_failed",
			message: "PROMPT_CANARY 體重七十",
		},
		{
			name:    "gemini numeric code",
			body:    `{"error":{"code":400,"message":"PROMPT_CANARY","status":"INVALID_ARGUMENT"}}`,
			want:    "p(m) 400 code=INVALID_ARGUMENT",
			message: "PROMPT_CANARY",
		},
		{name: "no fields", body: `{"error":"PROMPT_CANARY"}`, want: "p(m) 400", message: "PROMPT_CANARY"},
		{name: "not json", body: `PROMPT_CANARY`, want: "p(m) 400", message: "PROMPT_CANARY"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := errorFrom(t, http.StatusBadRequest, tc.body)
			got := shortError("p", "m", apiErr)
			if got != tc.want {
				t.Errorf("shortError = %q, want %q", got, tc.want)
			}
			if strings.Contains(got, "PROMPT_CANARY") {
				t.Errorf("response body leaked into the summary: %q", got)
			}
			if apiErr.Message != tc.message {
				t.Errorf("Message = %q, want %q", apiErr.Message, tc.message)
			}
		})
	}
}

// [F1224-06] 不符白名單的值一律印 invalid，原字串不出現.
func TestAPIErrorFieldsAreAllowlisted(t *testing.T) {
	cases := []struct{ name, value, want string }{
		{"digit", "error7", "invalid"},
		{"space", "bad request", "invalid"},
		{"non ascii", "體重七十", "invalid"},
		{"65 chars", strings.Repeat("a", 65), "invalid"},
		{"leading underscore", "_x", "invalid"},
		{"newline", "ok\nforged", "invalid"},
		{"64 chars", strings.Repeat("a", 64), strings.Repeat("a", 64)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shortError("p", "m", &APIError{Status: 400, Type: tc.value, Code: tc.value})
			want := "p(m) 400 type=" + tc.want + " code=" + tc.want
			if got != want {
				t.Errorf("shortError = %q, want %q", got, want)
			}
		})
	}
}

// [F1224-06] 400 以外的狀態碼輸出不變.
func TestShortErrorOtherStatusUnchanged(t *testing.T) {
	for status, want := range map[int]string{401: "p(m) 401", 429: "p(m) 429", 503: "p(m) 503"} {
		got := shortError("p", "m", &APIError{Status: status, Type: "tokens", Code: "rate_limit_exceeded", RetryAfter: time.Second})
		if got != want {
			t.Errorf("shortError = %q, want %q", got, want)
		}
	}
}

// [F1224-01][F1224-02] 同時有限流中與低於下限的模型：原因寫限流；第二輪挑完不再補「低於下限」那一行.
func TestRouterRateLimitReasonBeatsSizeFloor(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("big-70b", "small-7b"), script: []fakeReply{limitedReply}}
	r, _ := newTestRouter(&Settings{TextOrder: []string{"groq"}}, groq)
	req := textReq()
	req.MinParamsB = 30

	r.Complete(context.Background(), req)
	res := r.Complete(context.Background(), req)

	if joinCalls(groq) != "big-70b,big-70b" || res.Attempts != 1 {
		t.Fatalf("calls = %v attempts = %d", groq.calls, res.Attempts)
	}
	all := joinedErrors(&res)
	if !strings.Contains(all, "模型剛被限流") || strings.Contains(all, "沒有達") {
		t.Errorf("errors = %v", res.Errors)
	}
}

// reserveReq 帶 ReserveLater 的文字請求（名單內查紀錄）.
func reserveReq() *Request {
	req := textReq()
	req.ReserveLater = true
	return req
}

// [F1224-53] 全部限流中：第二輪照樣替後面每一家留 1 次，不會全花在第一家.
func TestRouterSecondPassSharesAttempts(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2", "a3"), script: []fakeReply{limitedReply}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: []fakeReply{limitedReply}}
	nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: []fakeReply{{text: "ok"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia"}}, groq, gemini, nvidia)
	for _, k := range []modelKey{{"groq", Text, "a1"}, {"groq", Text, "a2"}, {"groq", Text, "a3"}, {"gemini", Text, "g1"}, {"nvidia", Text, "n1"}} {
		r.limited[k] = clock.t.Add(time.Minute)
	}

	res := r.Complete(context.Background(), reserveReq())

	if res.Provider != "nvidia" || res.Attempts != 3 || joinCalls(groq) != "a1" || joinCalls(gemini) != "g1" {
		t.Errorf("res = %+v groq = %v gemini = %v", res, groq.calls, gemini.calls)
	}
}

// [F1224-53] 前面那家還有沒被限流的模型：第二輪先打它，不先打剛被限流的.
func TestRouterSecondPassPrefersUnlimitedModels(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2", "a3"), script: []fakeReply{{err: &APIError{Status: 400}}, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: []fakeReply{limitedReply}}
	nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: []fakeReply{limitedReply}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia"}}, groq, gemini, nvidia)
	r.limited[modelKey{"gemini", Text, "g1"}] = clock.t.Add(time.Minute)
	r.limited[modelKey{"nvidia", Text, "n1"}] = clock.t.Add(time.Minute)

	res := r.Complete(context.Background(), reserveReq())

	if res.Model != "a2" || res.Attempts != 2 || len(gemini.calls)+len(nvidia.calls) != 0 {
		t.Errorf("res = %+v groq = %v gemini = %v nvidia = %v", res, groq.calls, gemini.calls, nvidia.calls)
	}
}

// [F1224-53] 沒有任何模型被延後時不走第二輪：行為與只有一輪時相同.
func TestRouterSecondPassOnlyAfterDeferral(t *testing.T) {
	bad := []fakeReply{{err: &APIError{Status: 400}}}
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2", "a3"), script: bad}
	gemini := &fakeProvider{name: "gemini", models: map[Capability][]string{}, script: bad}
	r, _ := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)

	res := r.Complete(context.Background(), reserveReq())

	if res.OK() || res.Attempts != 2 || joinCalls(groq) != "a1,a2" {
		t.Errorf("res = %+v groq = %v", res, groq.calls)
	}
}

// [F1224-54] 原地等待期間別的請求把同一模型寫成延後：等完仍重試它.
func TestRouterWaitedRetryIgnoresOtherDeferral(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("m1"), script: []fakeReply{{err: groqTPM429}, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g"), script: []fakeReply{{text: "backup"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}, RateLimitWait: 8 * time.Second}, groq, gemini)
	r.sleep = func(_ context.Context, d time.Duration) error {
		clock.t = clock.t.Add(d)
		r.limited[modelKey{"groq", Text, "m1"}] = clock.t.Add(time.Minute)
		return nil
	}

	if res := complete(r); res.Provider != "groq" || len(gemini.calls) != 0 {
		t.Errorf("res = %+v gemini calls = %v", res, gemini.calls)
	}
}

// [F1224-53] 同一家同時在兩張名單：第二次輪到它不能把沒打過的那一家的次數用掉.
func TestRouterSecondPassDuplicateDoesNotStarveLater(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2", "a3"), script: []fakeReply{{err: &APIError{Status: 400}}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: []fakeReply{{text: "ok"}}}
	nvidia := &fakeProvider{name: "nvidia", models: textModels("n1"), script: []fakeReply{{text: "ok"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini", "nvidia"}}, groq, gemini, nvidia)
	for _, k := range []modelKey{{"groq", Text, "a1"}, {"gemini", Text, "g1"}, {"nvidia", Text, "n1"}} {
		r.limited[k] = clock.t.Add(time.Minute)
	}

	res := r.Complete(context.Background(), reserveReq())

	if res.Provider != "gemini" || res.Attempts != 3 || joinCalls(groq) != "a2,a3" {
		t.Errorf("res = %+v groq = %v gemini = %v", res, groq.calls, gemini.calls)
	}
}

// [F1224-53] 第二輪挑不出模型時不再留原因：第一輪已經寫過同一家為什麼沒打.
func TestRouterSecondPassAddsNoReason(t *testing.T) {
	bad := []fakeReply{{err: &APIError{Status: 400}}}
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2", "a3"), script: bad}
	gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: bad}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)
	for _, k := range []modelKey{{"groq", Text, "a1"}, {"gemini", Text, "g1"}} {
		r.limited[k] = clock.t.Add(time.Minute)
	}

	res := r.Complete(context.Background(), reserveReq())

	if got := strings.Count(strings.Join(res.Errors, "\n"), "剛被限流"); got != 1 {
		t.Errorf("rate-limit reasons = %d, want only the first-pass one for gemini: %v", got, res.Errors)
	}
}

// [F1224-53] 後面每一家都打過時，照原本順序重試限流的模型，不因為「後面還有一家」就跳過.
func TestRouterSecondPassKeepsOrderWhenAllTried(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2"), script: []fakeReply{{err: &APIError{Status: 400}}, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g1", "g2"), script: []fakeReply{{err: &APIError{Status: 400}}, {text: "ok"}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)
	for _, k := range []modelKey{{"groq", Text, "a1"}, {"gemini", Text, "g1"}} {
		r.limited[k] = clock.t.Add(time.Minute)
	}

	res := r.Complete(context.Background(), reserveReq())

	if res.Provider != "groq" || res.Attempts != 3 || joinCalls(groq) != "a2,a1" {
		t.Errorf("res = %+v groq = %v gemini = %v", res, groq.calls, gemini.calls)
	}
}

// [F1224-53] 次數還夠每一家沒打過的各一次時，打過的那家照樣試它限流中的模型.
func TestRouterSecondPassUsesSpareAttempt(t *testing.T) {
	groq := &fakeProvider{name: "groq", models: textModels("a1", "a2"), script: []fakeReply{{err: &APIError{Status: 400}}, {text: "ok"}}}
	gemini := &fakeProvider{name: "gemini", models: textModels("g1"), script: []fakeReply{{err: &APIError{Status: 400}}}}
	r, clock := newTestRouter(&Settings{TextOrder: []string{"groq", "gemini"}}, groq, gemini)
	for _, k := range []modelKey{{"groq", Text, "a1"}, {"gemini", Text, "g1"}} {
		r.limited[k] = clock.t.Add(time.Minute)
	}

	res := r.Complete(context.Background(), reserveReq())

	if res.Provider != "groq" || res.Attempts != 2 || joinCalls(groq) != "a2,a1" {
		t.Errorf("res = %+v groq = %v gemini = %v", res, groq.calls, gemini.calls)
	}
}
