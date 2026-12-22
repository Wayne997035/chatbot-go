package app

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/platform/config"
	"testing"
)

// [F1221-06] AI 停用（router 為 nil）時回未具型別的 nil：介面裝 nil 指標會被當成可用，呼叫時 panic.
func TestNewWeekCompleterNilRouter(t *testing.T) {
	if got := newWeekCompleter(nil); got != nil {
		t.Errorf("newWeekCompleter(nil) = %#v, want an untyped nil interface", got)
	}
	if got := newWeekCompleter(&ai.Router{}); got == nil {
		t.Error("a real router must give a usable completer")
	}
}

// [F1221-06] 接線守衛：經 app 實際組裝路徑（build），有 AI 金鑰時一週分析的 AI 接上 webhook，沒金鑰時為 nil.
func TestBuildWiresWeekAnalysis(t *testing.T) {
	with, err := build(&config.Config{AI: config.AIConfig{GroqAPIKey: "test-key"}}, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if with.webhook.WeekAnalysis() == nil {
		t.Error("the week analysis AI is not wired although an AI key is set")
	}
	without, err := build(&config.Config{}, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if without.webhook.WeekAnalysis() != nil {
		t.Error("no AI key: the week analysis AI must be nil")
	}
}
