//go:build liveeval && searchlive

package assistant

// 上網查一次的手動驗收：Claude 查 5 題，看來源、連結、耗時、搜尋次數、殘留網址與費用. 會花錢，要帶 -searchcheck.pay 才送出.
//   ANTHROPIC_API_KEY_FILE=<金鑰檔> go test -tags 'liveeval searchlive' ./internal/assistant/ \
//     -run '^TestSearchCheckPaid$' -count=1 -v -timeout 10m -args -searchcheck.pay

import (
	"bytes"
	"chatbot-go/internal/ai"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

var searchCheckPay = flag.Bool("searchcheck.pay", false, "確認要花錢查 5 題")

// [F1227-53] 費用上限. 單價是 Haiku 5.5 超過 10 萬 token 的高價檔：
// https://platform.claude.com/docs/en/about-claude/pricing
const (
	searchPaidMaxRequests = 5
	searchPaidMaxUses     = 2
	searchPaidMaxInput    = 200_000
	searchPaidMaxOutput   = 2048
	searchPaidHost        = "api.anthropic.com"
	searchPaidTierInput   = 100_000
	searchPerCall         = 0.01
)

// 每百萬 token 的單價；輸入一律用該檔最高的那一種（5 分鐘快取寫入），所以是上估.
const (
	searchHighInput  = 0.625
	searchHighOutput = 2.50
	searchLowInput   = 0.125
	searchLowOutput  = 0.50
)

// [F1227-54] 判定門檻.
const (
	searchPaidMaxElapsed  = 40 * time.Second
	searchPaidWarnElapsed = 20 * time.Second
	searchPaidMinSourced  = 4
)

const (
	searchVerdictManual = "MANUAL"
	searchVerdictNotRun = "NOT_RUN"

	searchSourceSep = "\n\n來源：\n"
)

var searchPaidIDs = []string{"O01", "O07", "O12", "O19", "O22"}

var searchLeftoverRe = regexp.MustCompile(`(?i)https?://|www\.`)

type searchUsage struct {
	input, cacheWrite, cacheRead, output, searches int
}

func (u *searchUsage) totalInput() int { return u.input + u.cacheWrite + u.cacheRead }

// cost [F1227-54] 一個請求的費用上估.
func (u *searchUsage) cost() float64 {
	in, out := searchLowInput, searchLowOutput
	if u.totalInput() > searchPaidTierInput {
		in, out = searchHighInput, searchHighOutput
	}
	return (float64(u.totalInput())*in+float64(u.output)*out)/1e6 + float64(u.searches)*searchPerCall
}

// parseSearchUsage 沒有輸入或輸出 token 數就當作沒拿到.
func parseSearchUsage(body []byte) (u searchUsage, ok bool) {
	var msg struct {
		Usage struct {
			Input      *int `json:"input_tokens"`
			Output     *int `json:"output_tokens"`
			CacheWrite int  `json:"cache_creation_input_tokens"`
			CacheRead  int  `json:"cache_read_input_tokens"`
			Server     struct {
				Searches int `json:"web_search_requests"`
			} `json:"server_tool_use"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return u, false
	}
	m := msg.Usage
	u = searchUsage{cacheWrite: m.CacheWrite, cacheRead: m.CacheRead, searches: m.Server.Searches}
	if m.Input == nil || m.Output == nil {
		return u, false
	}
	u.input, u.output = *m.Input, *m.Output
	return u, true
}

// searchPaidTransport [F1227-53] 只送到 https://api.anthropic.com、最多 5 個請求，並記下 usage. NEVER dump request：header 有金鑰.
type searchPaidTransport struct {
	base   http.RoundTripper
	sent   int
	usage  []searchUsage
	status int
}

func (s *searchPaidTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != searchPaidHost {
		return nil, errors.New("searchcheck: 只能送到 https://" + searchPaidHost)
	}
	if s.sent >= searchPaidMaxRequests {
		return nil, errors.New("searchcheck: 請求數已達上限")
	}
	s.sent++
	resp, err := s.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	s.status = resp.StatusCode
	if u, ok := parseSearchUsage(body); ok {
		s.usage = append(s.usage, u)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// searchCheckLink 回 HTTP 狀態；連不上回 0. 不帶任何金鑰.
func searchCheckLink(client *http.Client) func(context.Context, string) int {
	return func(ctx context.Context, url string) int {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
		if err != nil {
			return 0
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; link-check)")
		resp, err := client.Do(req)
		if err != nil {
			return 0
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
}

func searchLinkOpens(status int) bool { return status >= 200 && status < 300 }

func searchLinkManual(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
}

type searchPaidResult struct {
	id, reply  string
	searched   bool
	elapsed    time.Duration
	usage      searchUsage
	hasUsage   bool
	rawSources int
	// links 每條顯示連結的 HTTP 狀態.
	links []int
}

func searchAnswerSegment(reply string) string {
	answer, _, _ := strings.Cut(reply, searchSourceSep)
	return answer
}

func searchShownLinks(reply string) []string {
	_, list, _ := strings.Cut(reply, searchSourceSep)
	var out []string
	for _, line := range strings.Split(list, "\n") {
		if strings.HasPrefix(line, "https://") {
			out = append(out, line)
		}
	}
	return out
}

// failed [F1227-54] 與連結無關的不過條件.
func (r *searchPaidResult) failed() bool {
	switch {
	case !r.searched, r.elapsed > searchPaidMaxElapsed:
		return true
	case !r.hasUsage, r.usage.totalInput() > searchPaidMaxInput:
		return true
	case r.usage.searches < 1, r.usage.searches > searchPaidMaxUses:
		return true
	default:
		return searchLeftoverRe.MatchString(searchAnswerSegment(r.reply))
	}
}

// linkVerdict [F1227-54] 有來源的題至少 1 條開得了；全部要人工點是 MANUAL.
func (r *searchPaidResult) linkVerdict() string {
	manual := 0
	for _, status := range r.links {
		if searchLinkOpens(status) {
			return searchVerdictPass
		}
		if searchLinkManual(status) {
			manual++
		}
	}
	switch {
	case len(r.links) == 0:
		return searchVerdictPass
	case manual == len(r.links):
		return searchVerdictManual
	default:
		return searchVerdictFail
	}
}

// judgeSearchPaid [F1227-54] 全部條件成立才 PASS.
func judgeSearchPaid(results []searchPaidResult) string {
	sourced, manual := 0, false
	for i := range results {
		r := &results[i]
		if r.failed() {
			return searchVerdictFail
		}
		if len(r.links) > 0 {
			sourced++
		}
		switch r.linkVerdict() {
		case searchVerdictFail:
			return searchVerdictFail
		case searchVerdictManual:
			manual = true
		}
	}
	switch {
	case sourced < searchPaidMinSourced:
		return searchVerdictFail
	case manual:
		return searchVerdictManual
	default:
		return searchVerdictPass
	}
}

// searchRecorder 只記這次查詢供應商回寫的內容.
type searchRecorder struct {
	inner Completer
	out   ai.SearchOutcome
}

func (s *searchRecorder) Complete(ctx context.Context, req *ai.Request) ai.Result {
	res := s.inner.Complete(ctx, req)
	if req.Search != nil {
		s.out = req.Search.Out
	}
	return res
}

type searchPaidRun struct {
	pay       bool
	corpus    []searchCase
	transport http.RoundTripper
	checkLink func(context.Context, string) int
	now       func() time.Time
	out       io.Writer
}

// printSearchCost [F1227-53] 送任何請求之前先印費用算式.
func printSearchCost(out io.Writer) {
	each := (float64(searchPaidMaxInput)*searchHighInput+float64(searchPaidMaxOutput)*searchHighOutput)/1e6 +
		searchPaidMaxUses*searchPerCall
	_, _ = fmt.Fprintf(out, "費用上估：%d 題 × (輸入 %d × $%.3f/百萬 + 輸出 %d × $%.2f/百萬 + 搜尋 %d × $%.2f) = %d × $%.5f = $%.4f\n",
		searchPaidMaxRequests, searchPaidMaxInput, searchHighInput, searchPaidMaxOutput, searchHighOutput,
		searchPaidMaxUses, searchPerCall, searchPaidMaxRequests, each, searchPaidMaxRequests*each)
	_, _ = fmt.Fprintf(out, "假設：輸入 %d token 不是硬上限（搜尋結果長度程式控不到）；max_tokens 是否涵蓋工具迴圈的全部輸出未驗證.\n",
		searchPaidMaxInput)
}

func askSearchPaid(ctx context.Context, run *searchPaidRun, provider ai.Provider, t *searchPaidTransport, c *searchCase) searchPaidResult {
	rec := &searchRecorder{inner: ai.NewRouter(&ai.Settings{}, provider)}
	a := New(&Config{Completer: rec})
	seen := len(t.usage)
	t.status = 0
	start := run.now()
	res := a.Search(ctx, "searchcheck-"+c.ID, c.Text, searchPaidMaxUses)
	r := searchPaidResult{id: c.ID, reply: res.Text, searched: res.Searched, elapsed: run.now().Sub(start), rawSources: len(rec.out.Sources)}
	if len(t.usage) > seen {
		r.usage, r.hasUsage = t.usage[len(t.usage)-1], true
	}
	for _, url := range searchShownLinks(r.reply) {
		r.links = append(r.links, run.checkLink(ctx, url))
	}
	return r
}

func printSearchPaidResult(out io.Writer, r *searchPaidResult, status int) {
	_, _ = fmt.Fprintf(out, "%s searched=%v http=%d sec=%.1f searches=%d sources=%d/%d leftover_url=%v\n%s\n",
		r.id, r.searched, status, r.elapsed.Seconds(), r.usage.searches, r.rawSources, len(r.links),
		searchLeftoverRe.MatchString(searchAnswerSegment(r.reply)), r.reply)
	if r.elapsed > searchPaidWarnElapsed {
		_, _ = fmt.Fprintf(out, "  WARN 超過 %v\n", searchPaidWarnElapsed)
	}
	for i, url := range searchShownLinks(r.reply) {
		note := "壞"
		if searchLinkOpens(r.links[i]) {
			note = "開得了"
		} else if searchLinkManual(r.links[i]) {
			note = "要人工點"
		}
		_, _ = fmt.Fprintf(out, "  連結 %s status=%d %s\n", url, r.links[i], note)
	}
	if !r.hasUsage {
		_, _ = fmt.Fprintln(out, "  usage 沒拿到；費用未知")
		return
	}
	u := r.usage
	_, _ = fmt.Fprintf(out, "  usage input=%d cache_creation=%d cache_read=%d output=%d cost_usd=%.4f（上估）\n",
		u.input, u.cacheWrite, u.cacheRead, u.output, u.cost())
}

func printSearchPaidVerdict(out io.Writer, verdict string, results []searchPaidResult) {
	sourced, searches, longest, cost, known := 0, 0, time.Duration(0), 0.0, true
	for i := range results {
		r := &results[i]
		if len(r.links) > 0 {
			sourced++
		}
		searches += r.usage.searches
		longest = max(longest, r.elapsed)
		cost += r.usage.cost()
		known = known && r.hasUsage
	}
	total := fmt.Sprintf("%.4f", cost)
	if !known {
		total = "unknown"
	}
	_, _ = fmt.Fprintf(out, "SEARCHPAID VERDICT: %s sourced=%d/%d max_seconds=%.1f searches=%d cost_usd=%s\n",
		verdict, sourced, searchPaidMaxRequests, longest.Seconds(), searches, total)
}

// runSearchPaid [F1227-53][F1227-54] 查 5 題；只有 VERDICT 是 PASS 才回 true.
func runSearchPaid(ctx context.Context, run *searchPaidRun) bool {
	defer searchCheckQuiet()()
	printSearchCost(run.out)
	var results []searchPaidResult
	notRun := func(reason string) bool {
		_, _ = fmt.Fprintln(run.out, reason)
		printSearchPaidVerdict(run.out, searchVerdictNotRun, results)
		return false
	}
	if !run.pay {
		return notRun("沒帶 -searchcheck.pay，不送任何請求")
	}
	key, err := searchCheckReadKey("ANTHROPIC_API_KEY_FILE")
	if err != nil {
		return notRun(err.Error())
	}
	cases := map[string]searchCase{}
	for i := range run.corpus {
		cases[run.corpus[i].ID] = run.corpus[i]
	}
	for _, id := range searchPaidIDs {
		if cases[id].Text == "" {
			return notRun("題庫沒有 " + id)
		}
	}
	transport := &searchPaidTransport{base: run.transport}
	// 模型固定用預設值：上面的單價只對它.
	provider := ai.NewClaudeSearch(key, "", option.WithHTTPClient(&http.Client{Transport: transport}))
	for _, id := range searchPaidIDs {
		c := cases[id]
		r := askSearchPaid(ctx, run, provider, transport, &c)
		results = append(results, r)
		printSearchPaidResult(run.out, &r, transport.status)
	}
	verdict := judgeSearchPaid(results)
	printSearchPaidVerdict(run.out, verdict, results)
	return verdict == searchVerdictPass
}

func TestSearchCheckPaid(t *testing.T) {
	ok := runSearchPaid(context.Background(), &searchPaidRun{
		pay:       *searchCheckPay,
		corpus:    loadSearchCorpus(t),
		transport: http.DefaultTransport,
		checkLink: searchCheckLink(&http.Client{}),
		now:       time.Now,
		out:       os.Stdout,
	})
	if !ok {
		t.Fatal("沒有通過，見 SEARCHPAID VERDICT 那一行")
	}
}
