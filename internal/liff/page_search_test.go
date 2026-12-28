package liff

import (
	"strings"
	"testing"
)

// [F1227-10] 告知第 4 點要說明上網查；放在「對象與方式」前面，AI 供應商名單才會緊接在說「下列 AI 供應商」的那一條下面.
func TestConsentMentionsWebSearch(t *testing.T) {
	const item = "<li>上網查：你按下「上網查這題」時，只把那一句問題送給 AI 供應商（Claude），由它查詢網路後回答；每人每天最多 20 次。</li>"
	before, after, ok := strings.Cut(renderPage(t), "<li>對象與方式：")
	if !ok {
		t.Fatal("「對象與方式」item missing from page")
	}
	if list := before[strings.LastIndex(before, "<ul>"):]; !strings.Contains(list, item) {
		t.Errorf("section 4 list does not mention web search, got: %q", list)
	}
	rest, _, _ := strings.Cut(after, `<div class="providers"`)
	if strings.Count(rest, "</li>") != 1 {
		t.Errorf("the provider list must follow 「對象與方式」 directly, got between them: %q", rest)
	}
}

// [F1227-11] 告知內容改了，版本要換新日期，使用者才會重新同意.
func TestPrivacyVersionBumped(t *testing.T) {
	js, err := webFS.ReadFile("web/static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	const want = `var PRIVACY_VERSION = "2026-12-26";`
	if !strings.Contains(string(js), want) {
		t.Errorf("app.js must declare %s", want)
	}
}

// [F1227-13] claude 與 claude-search 都設定時，告知名單只列一次 Claude，其餘順序不變.
func TestProviderNamesDedupe(t *testing.T) {
	tests := []struct {
		name      string
		providers []string
		want      []string
	}{
		{"both claude codes", []string{"claude", "gemini", "claude-search"}, []string{"Claude", "Gemini"}},
		{"search first keeps position", []string{"claude-search", "groq", "claude"}, []string{"Claude", "Groq"}},
		{"search only still disclosed", []string{"claude-search"}, []string{"Claude"}},
		{"unknown code dropped", []string{"evil", "claude-search"}, []string{"Claude"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := &pageData{}
			WithAIProviders(tt.providers)(data)
			if got := strings.Join(data.AIProviders, ","); got != strings.Join(tt.want, ",") {
				t.Errorf("AIProviders = %q, want %q", data.AIProviders, tt.want)
			}
		})
	}
}

// 告知寫的次數要等於實際生效的上限；沒有設定時是預設的 20 次.
func TestConsentShowsSearchLimit(t *testing.T) {
	for n, want := range map[int64]string{0: "每人每天最多 20 次。", -1: "每人每天最多 20 次。", 30: "每人每天最多 30 次。"} {
		if body := renderPage(t, WithSearchDaily(n)); !strings.Contains(body, want) || strings.Count(body, "每人每天最多") != 1 {
			t.Errorf("WithSearchDaily(%d): the notice must say %q", n, want)
		}
	}
}

// 上網查會短期存下的兩樣東西也要列在暫存清單.
func TestConsentListsSearchStorage(t *testing.T) {
	_, rest, _ := strings.Cut(renderPage(t), "<li>短期暫存（自動失效）：")
	item, _, _ := strings.Cut(rest, "</li>")
	for _, want := range []string{"等你按「上網查這題」的那一句問題 5 分鐘", "已顯示過上網查說明的註記 30 天"} {
		if !strings.Contains(item, want) {
			t.Errorf("short-term storage item misses %q: %q", want, item)
		}
	}
}
