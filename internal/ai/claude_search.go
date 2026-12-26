package ai

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

// DefaultClaudeSearchModel 上網查使用的 Claude 模型.
const DefaultClaudeSearchModel = "claude-haiku-5-5"

// claudeSearchMaxTokens 上網查回覆的上限.
const claudeSearchMaxTokens = 2048

// 搜尋要多跑幾輪，時限比一般問答長；呼叫端期限仍優先.
const (
	claudeSearchAttemptTimeout = 40 * time.Second
	claudeSearchProviderBudget = 40 * time.Second
)

// 搜尋結果偏向的使用者位置.
const (
	searchCountry  = "TW"
	searchTimezone = "Asia/Taipei"
)

// errNoSearchOptions 請求沒有帶可用的搜尋設定.
var errNoSearchOptions = errors.New("claude search needs search options")

// claudeSearch 帶 web_search 工具的 Claude；只接有帶 Request.Search 的請求.
type claudeSearch struct {
	client anthropic.Client
	model  string
}

// NewClaudeSearch 建立上網查供應商；apiKey 為空時回傳 nil. model 為空時用 DefaultClaudeSearchModel.
func NewClaudeSearch(apiKey, model string, opts ...option.RequestOption) Provider {
	if apiKey == "" {
		return nil
	}
	return &claudeSearch{client: newClaudeClient(apiKey, opts), model: cmp.Or(model, DefaultClaudeSearchModel)}
}

// Name [F1227-04] 供應商代號.
func (*claudeSearch) Name() string { return ProviderClaudeSearch }

// Candidates 只用設定的模型；不接看圖.
func (c *claudeSearch) Candidates(_ context.Context, capability Capability) ([]string, error) {
	if capability == Vision {
		return nil, nil
	}
	return []string{c.model}, nil
}

// Limits [F1227-01] 實作 limitsProvider.
func (*claudeSearch) Limits() (attempt, budget time.Duration) {
	return claudeSearchAttemptTimeout, claudeSearchProviderBudget
}

// Call 做一次帶上網搜尋的呼叫；成功時把來源與搜尋次數寫進 req.Search.Out.
func (c *claudeSearch) Call(ctx context.Context, model string, req *Request) (string, error) {
	if req.Search == nil || req.Search.MaxUses <= 0 { // [F1227-05]
		return "", errNoSearchOptions
	}
	params := searchParams(model, req)
	msg, err := c.client.Beta.Messages.New(ctx, params)
	if countryRejected(err) {
		params.Tools[0].OfWebSearchTool20250305.UserLocation.Country = param.Opt[string]{}
		msg, err = c.client.Beta.Messages.New(ctx, params)
	}
	if err != nil {
		return "", toAPIError(err)
	}
	if msg.StopReason == anthropic.BetaStopReasonRefusal {
		return "", errRefused
	}
	text, sources := readSearchReply(msg.Content)
	// [F1227-05] pause_turn 或其他原因停下都一樣：有文字就用，沒有文字就是失敗.
	if strings.TrimSpace(text) == "" {
		return "", ErrEmpty
	}
	req.Search.Out = SearchOutcome{Sources: sources, Searches: int(msg.Usage.ServerToolUse.WebSearchRequests)}
	return text, nil
}

// countryRejected [F1227-05] 國家代碼不在搜尋工具的支援清單時整個請求回 400，而清單沒有公開
// （https://github.com/anthropics/anthropic-sdk-python/issues/995）：呼叫端拿掉國家、只留時區再送一次.
func countryRejected(err error) bool {
	var apiErr *APIError
	return errors.As(toAPIError(err), &apiErr) && apiErr.Status == http.StatusBadRequest &&
		strings.Contains(strings.ToLower(apiErr.Message), "country code")
}

// searchParams [F1227-01] 組出請求：只有一個 web_search 工具，不帶圖片、effort 與 fallback.
func searchParams(model string, req *Request) anthropic.BetaMessageNewParams {
	params := anthropic.BetaMessageNewParams{
		Model:     model,
		MaxTokens: claudeSearchMaxTokens,
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(req.Prompt))},
		Tools: []anthropic.BetaToolUnionParam{{OfWebSearchTool20250305: &anthropic.BetaWebSearchTool20250305Param{
			MaxUses: param.NewOpt(int64(req.Search.MaxUses)),
			UserLocation: anthropic.BetaUserLocationParam{
				Country:  param.NewOpt(searchCountry),
				Timezone: param.NewOpt(searchTimezone),
			},
		}}},
	}
	if req.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: req.System, CacheControl: anthropic.NewBetaCacheControlEphemeralParam()}}
	}
	return params
}

// readSearchReply [F1227-02] 依序接起文字，並收集網頁搜尋的引用來源（同網址只留第一筆，不過濾網址）.
func readSearchReply(content []anthropic.BetaContentBlockUnion) (string, []Source) {
	var sb strings.Builder
	var sources []Source
	seen := make(map[string]bool)
	for i := range content {
		block, ok := content[i].AsAny().(anthropic.BetaTextBlock)
		if !ok {
			continue
		}
		sb.WriteString(block.Text)
		for j := range block.Citations {
			cite, ok := block.Citations[j].AsAny().(anthropic.BetaCitationsWebSearchResultLocation)
			if !ok || seen[cite.URL] {
				continue
			}
			seen[cite.URL] = true
			sources = append(sources, Source{Title: cite.Title, URL: cite.URL})
		}
	}
	return sb.String(), sources
}
