package webhook

import (
	"chatbot-go/internal/intent"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// aiT1CorpusRow 只取同步測試需要的兩欄；語料完整 schema 由 internal/intent 的 TestCorpusSchema 守.
type aiT1CorpusRow struct {
	ID         string `json:"id"`
	WantIntent string `json:"want_intent"`
	WantAlt    string `json:"want_alt"`
}

func aiT1LoadCorpus(t *testing.T) []aiT1CorpusRow {
	t.Helper()
	raw, err := os.ReadFile("../intent/testdata/corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var rows []aiT1CorpusRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("corpus is empty")
	}
	return rows
}

// [F1204-03] TestRegistryAndRoutesInSync 把註冊表、webhook 分派表、語料綁成三方同步：
// 每個 Spec 都有 route、每個 route 都有 Spec、每個 Spec 在語料至少一列、語料用到的意圖都已註冊、prompt 含每個 Describe.
// 新增意圖只改這三處（registry / intentRoutes / 語料），少一邊即紅.
func TestRegistryAndRoutesInSync(t *testing.T) {
	specs := intent.Specs()
	if len(specs) == 0 {
		t.Fatal("intent.Specs() is empty")
	}
	names := map[string]bool{}
	for _, s := range specs {
		names[s.Name] = true
	}
	corpus := aiT1LoadCorpus(t)
	inCorpus := map[string]bool{}
	for _, r := range corpus {
		for _, n := range []string{r.WantIntent, r.WantAlt} {
			if n == "" {
				continue
			}
			inCorpus[n] = true
			if !names[n] {
				t.Errorf("corpus row %s names %q which is not a registered intent", r.ID, n)
			}
		}
	}
	prompt := intent.BuildPrompt()

	for _, s := range specs {
		if route, ok := intentRoutes[s.Name]; !ok || route.Handle == nil {
			t.Errorf("intent %q has no route in intentRoutes", s.Name)
		}
		if !inCorpus[s.Name] {
			t.Errorf("intent %q has no row in corpus.json", s.Name)
		}
		if !strings.Contains(prompt, s.Describe) {
			t.Errorf("BuildPrompt() misses Describe of %q", s.Name)
		}
	}
	for name := range intentRoutes {
		if !names[name] {
			t.Errorf("route %q has no Spec in the registry", name)
		}
	}
	if len(intentRoutes) != len(specs) {
		t.Errorf("intentRoutes has %d entries, registry has %d", len(intentRoutes), len(specs))
	}
}

// [F1204-03] 本單的 stub 一律回 routeDeclined（規格：Declined → 問答），且不碰 handler 狀態、不回覆任何文字.
func TestAiT1RouteStubsDecline(t *testing.T) {
	if routeHandled == routeDeclined {
		t.Fatal("routeHandled and routeDeclined must be distinct outcomes")
	}
	if len(intentRoutes) == 0 {
		t.Fatal("intentRoutes is empty")
	}
	for name, route := range intentRoutes {
		t.Run(name, func(t *testing.T) {
			got := route.Handle(&WebhookHandler{}, context.Background(), &textMessage{text: "x"}, &intent.Decision{Intent: name})
			if got != routeNotMigrated {
				t.Fatalf("stub route %q returned %v, want routeNotMigrated", name, got)
			}
		})
	}
}

// [F1204-03] composeAlsoAsk 是預建 stub：回傳 recordReply 原樣（T3a/T3b 才接問答）.
func TestAiT1ComposeAlsoAskStub(t *testing.T) {
	h := &WebhookHandler{}
	for _, reply := range []string{"已記錄午餐：牛肉麵", "", "多行\n回覆"} {
		t.Run("F1204-03 composeAlsoAsk returns recordReply unchanged", func(t *testing.T) {
			if got := h.composeAlsoAsk(context.Background(), &textMessage{text: "x"}, reply); got != reply {
				t.Fatalf("composeAlsoAsk(%q) = %q, want unchanged", reply, got)
			}
		})
	}
}
