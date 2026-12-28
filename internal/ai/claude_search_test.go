package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const sentinelQuestion = "SENTINEL-question"

// fakeSearch 模擬上網查的 Messages API.
func fakeSearch(t *testing.T, reply func(w http.ResponseWriter, r *http.Request)) (Provider, *claudeCapture) {
	t.Helper()
	c := &claudeCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.calls.Add(1)
		c.header = r.Header.Clone()
		data, _ := io.ReadAll(r.Body)
		c.body = map[string]any{}
		_ = json.Unmarshal(data, &c.body)
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path = %s", r.URL.Path)
		}
		reply(w, r)
	}))
	t.Cleanup(srv.Close)
	return NewClaudeSearch("SENTINEL-key", "", option.WithBaseURL(srv.URL), option.WithHTTPClient(srv.Client())), c
}

func replyJSON(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// 依官方文件的 web search 回應範例組成.
const (
	toolBlocks = `{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"SENTINEL-query"}},` +
		`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[{"type":"web_search_result",` +
		`"url":"https://a.example/1","title":"A","encrypted_content":"x","page_age":"1 day ago"}]}`
	citedBlocks = `{"type":"text","text":"根據資料，","citations":null},` +
		`{"type":"text","text":"第一點。","citations":[` + citeB + `,` + citeA + `]},` +
		`{"type":"text","text":"第二點。","citations":[` + citeB + `,` + citeDoc + `,` + citeC + `]}`
	citeA = `{"type":"web_search_result_location","url":"https://a.example/1","title":"A","encrypted_index":"i","cited_text":"t"}`
	citeB = `{"type":"web_search_result_location","url":"https://b.example/2","title":"B","encrypted_index":"i","cited_text":"t"}`
	citeC = `{"type":"web_search_result_location","url":"http://c.example/3","title":"C","encrypted_index":"i","cited_text":"t"}`
	// citeDoc 不是網頁搜尋結果的引用，不算來源.
	citeDoc = `{"type":"char_location","cited_text":"t","document_index":0,"document_title":"D","start_char_index":0,"end_char_index":1}`
)

func searchJSON(stopReason, blocks string) string {
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5","stop_reason":"` + stopReason +
		`","content":[` + blocks + `],"usage":{"input_tokens":10,"output_tokens":5,` +
		`"server_tool_use":{"web_search_requests":2,"web_fetch_requests":0}}}`
}

func searchRequest(maxUses int) *Request {
	return &Request{System: "規則", Prompt: sentinelQuestion, Search: &SearchOptions{MaxUses: maxUses}}
}

// [F1227-01] 請求只有一個 web_search 工具、次數上限照傳，供應商自帶 40 秒時限.
func TestClaudeSearchSendsMaxUses(t *testing.T) {
	p, c := fakeSearch(t, replyJSON(http.StatusOK, searchJSON("end_turn", citedBlocks)))

	models, err := p.Candidates(context.Background(), Text)
	if err != nil || !reflect.DeepEqual(models, []string{"claude-haiku-5-5"}) {
		t.Fatalf("models=%v err=%v", models, err)
	}
	if vision, err := p.Candidates(context.Background(), Vision); err != nil || len(vision) != 0 {
		t.Errorf("vision models=%v err=%v", vision, err)
	}
	if _, err := p.Call(context.Background(), models[0], searchRequest(3)); err != nil {
		t.Fatal(err)
	}

	tools, _ := c.body["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", c.body["tools"])
	}
	tool, _ := tools[0].(map[string]any)
	if tool["type"] != "web_search_20250305" || tool["name"] != "web_search" {
		t.Errorf("tool = %v", tool)
	}
	if tool["max_uses"] != float64(3) {
		t.Errorf("max_uses = %v, want 3", tool["max_uses"])
	}
	wantLocation := map[string]any{"type": "approximate", "country": "TW", "timezone": "Asia/Taipei"}
	if !reflect.DeepEqual(tool["user_location"], wantLocation) {
		t.Errorf("user_location = %v", tool["user_location"])
	}
	if c.body["model"] != "claude-haiku-5-5" || c.body["max_tokens"] != float64(2048) {
		t.Errorf("model=%v max_tokens=%v", c.body["model"], c.body["max_tokens"])
	}
	for _, key := range []string{"fallbacks", "output_config"} {
		if _, ok := c.body[key]; ok {
			t.Errorf("%s must not be sent: %v", key, c.body[key])
		}
	}
	if beta := c.header.Get("Anthropic-Beta"); strings.Contains(beta, "server-side-fallback") {
		t.Errorf("beta header = %q", beta)
	}
	system, _ := json.Marshal(c.body["system"])
	if string(system) != `[{"cache_control":{"type":"ephemeral"},"text":"規則","type":"text"}]` {
		t.Errorf("system = %s", system)
	}

	limits, ok := p.(limitsProvider)
	if !ok {
		t.Fatal("search provider must carry its own time limits")
	}
	if attempt, budget := limits.Limits(); attempt != 40*time.Second || budget != 40*time.Second {
		t.Errorf("limits = %v %v, want 40s 40s", attempt, budget)
	}
}

// [F1227-02] 來源依出現順序、同網址一筆；pause_turn 有文字照樣回傳.
func TestClaudeSearchCollectsCitations(t *testing.T) {
	cited := []Source{
		{Title: "B", URL: "https://b.example/2"},
		{Title: "A", URL: "https://a.example/1"},
		{Title: "C", URL: "http://c.example/3"},
	}
	tests := []struct {
		name, stopReason, blocks, text string
		sources                        []Source
	}{
		{"end_turn", "end_turn", toolBlocks + "," + citedBlocks, "根據資料，第一點。第二點。", cited},
		{"pause_turn with text", "pause_turn", toolBlocks + "," + citedBlocks, "根據資料，第一點。第二點。", cited},
		{"no citations overwrites old outcome", "end_turn", `{"type":"text","text":"沒有引用"}`, "沒有引用", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := fakeSearch(t, replyJSON(http.StatusOK, searchJSON(tt.stopReason, tt.blocks)))
			req := searchRequest(3)
			req.Search.Out = SearchOutcome{Sources: []Source{{URL: "https://old.example"}}, Searches: 9}

			text, err := p.Call(context.Background(), DefaultClaudeSearchModel, req)
			if err != nil || text != tt.text {
				t.Fatalf("text=%q err=%v", text, err)
			}
			want := SearchOutcome{Sources: tt.sources, Searches: 2}
			if !reflect.DeepEqual(req.Search.Out, want) {
				t.Errorf("out = %+v, want %+v", req.Search.Out, want)
			}
		})
	}
}

// [F1227-03] 一般問答的請求不帶工具，就算 Request 帶了 Search 也一樣.
func TestQARequestHasNoSearchTool(t *testing.T) {
	p, c := fakeAnthropic(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, messageJSON("end_turn", "ok"))
	})
	for _, req := range []*Request{{Prompt: sentinelQuestion}, searchRequest(3)} {
		if _, err := p.Call(context.Background(), DefaultClaudeModel, req); err != nil {
			t.Fatal(err)
		}
		if tools, ok := c.body["tools"]; ok {
			t.Errorf("QA request carries tools: %v", tools)
		}
	}
}

// [F1227-04] 搜尋供應商故障只冷卻它自己，一般 claude 仍排在原位.
func TestSearchFailureDoesNotPoisonClaude(t *testing.T) {
	claude, _ := fakeAnthropic(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, messageJSON("end_turn", "一般回答"))
	})
	search, searchCalls := fakeSearch(t, replyJSON(http.StatusInternalServerError,
		`{"type":"error","error":{"type":"api_error","message":"SENTINEL-down"}}`))
	groq := &fakeProvider{name: "groq", models: textModels("g"), script: []fakeReply{{text: "備援回答"}}}
	r, _ := newTestRouter(&Settings{}, claude, search, groq)

	if got := strings.Join(r.Configured(), ","); got != "claude,claude-search,groq" {
		t.Fatalf("configured = %s", got)
	}
	req := searchRequest(3)
	req.Order = []string{"claude-search"}
	if res := r.Complete(context.Background(), req); res.OK() || searchCalls.calls.Load() != 1 {
		t.Fatalf("search must fail once: %+v calls=%d", res, searchCalls.calls.Load())
	}
	res := r.Complete(context.Background(), &Request{Prompt: "p", Order: []string{"claude", "groq"}})
	if res.Provider != "claude" || res.Text != "一般回答" {
		t.Errorf("claude was affected by the search failure: %+v", res)
	}
}

// [F1227-05] 每一種失敗都回錯誤，Search.Out 維持空，錯誤訊息不帶問題原文.
func TestClaudeSearchFailures(t *testing.T) {
	ok := replyJSON(http.StatusOK, searchJSON("end_turn", citedBlocks))
	apiFailure := func(status int) func(http.ResponseWriter, *http.Request) {
		return replyJSON(status, `{"type":"error","error":{"type":"invalid_request_error","message":"SENTINEL-failure"}}`)
	}
	release := make(chan struct{})
	stall := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}
	tests := []struct {
		name    string
		req     *Request
		reply   func(http.ResponseWriter, *http.Request)
		timeout time.Duration
		wantIs  error
		status  int
		unsent  bool
	}{
		{name: "no search options", req: &Request{Prompt: sentinelQuestion}, reply: ok, unsent: true},
		{name: "zero max uses", req: searchRequest(0), reply: ok, unsent: true},
		{name: "negative max uses", req: searchRequest(-1), reply: ok, unsent: true},
		{name: "timeout", req: searchRequest(3), reply: stall, timeout: 200 * time.Millisecond, wantIs: context.DeadlineExceeded},
		{name: "refusal", req: searchRequest(3), reply: replyJSON(200, searchJSON("refusal", citedBlocks)), wantIs: errRefused},
		{name: "only tool blocks", req: searchRequest(3), reply: replyJSON(200, searchJSON("end_turn", toolBlocks)), wantIs: ErrEmpty},
		{name: "blank text", req: searchRequest(3), reply: replyJSON(200, searchJSON("end_turn", `{"type":"text","text":"  "}`)), wantIs: ErrEmpty},
		{name: "pause_turn without text", req: searchRequest(3), reply: replyJSON(200, searchJSON("pause_turn", toolBlocks)), wantIs: ErrEmpty},
		{name: "rate limited", req: searchRequest(3), reply: apiFailure(429), status: 429},
		{name: "search disabled", req: searchRequest(3), reply: apiFailure(400), status: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, c := fakeSearch(t, tt.reply)
			ctx := context.Background()
			if tt.timeout > 0 {
				t.Cleanup(func() { close(release) }) // 比 srv.Close 先跑，handler 才不會卡住關閉.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.timeout)
				defer cancel()
			}
			text, err := p.Call(ctx, DefaultClaudeSearchModel, tt.req)
			if err == nil || text != "" {
				t.Fatalf("want error, got text=%q err=%v", text, err)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("err = %v, want %v", err, tt.wantIs)
			}
			var apiErr *APIError
			if tt.status != 0 && (!errors.As(err, &apiErr) || apiErr.Status != tt.status) {
				t.Errorf("err = %v, want status %d", err, tt.status)
			}
			if strings.Contains(err.Error(), sentinelQuestion) {
				t.Errorf("error leaks the question: %v", err)
			}
			if tt.req.Search != nil && !reflect.DeepEqual(tt.req.Search.Out, SearchOutcome{}) {
				t.Errorf("out = %+v, want empty", tt.req.Search.Out)
			}
			want := int32(1) // 失敗不重送.
			if tt.unsent {
				want = 0
			}
			if c.calls.Load() != want {
				t.Errorf("sent %d requests, want %d", c.calls.Load(), want)
			}
		})
	}
	if NewClaudeSearch("", "") != nil {
		t.Error("no key means no provider")
	}
}

// [F1227-05] 國家代碼不被支援時拿掉國家再送一次，只送一次；其他 400 不重送.
func TestClaudeSearchCountryRejected(t *testing.T) {
	const rejected = `{"type":"error","error":{"type":"invalid_request_error","message":"tools.0.web_search_20250305: Country code TW is not supported."}}`
	tests := []struct {
		name   string
		second func(http.ResponseWriter, *http.Request)
		text   string
		status int
	}{
		{name: "works without the country", second: replyJSON(http.StatusOK, searchJSON("end_turn", citedBlocks)), text: "根據資料，第一點。第二點。"},
		{name: "still rejected", second: replyJSON(http.StatusBadRequest, rejected), status: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sent int
			p, c := fakeSearch(t, func(w http.ResponseWriter, r *http.Request) {
				sent++
				if sent == 1 {
					replyJSON(http.StatusBadRequest, rejected)(w, r)
					return
				}
				tt.second(w, r)
			})

			text, err := p.Call(context.Background(), DefaultClaudeSearchModel, searchRequest(3))
			var apiErr *APIError
			if errors.As(err, &apiErr) != (tt.status != 0) || (apiErr != nil && apiErr.Status != tt.status) || text != tt.text {
				t.Fatalf("text=%q err=%v", text, err)
			}
			if c.calls.Load() != 2 {
				t.Errorf("calls = %d, want 2", c.calls.Load())
			}
			tools, _ := c.body["tools"].([]any)
			tool, _ := tools[0].(map[string]any)
			want := map[string]any{"type": "approximate", "timezone": "Asia/Taipei"}
			if !reflect.DeepEqual(tool["user_location"], want) || tool["max_uses"] != float64(3) {
				t.Errorf("second request tool = %v", tool)
			}
		})
	}
}
