package app

import (
	"chatbot-go/internal/ai"
	"context"
	"testing"
)

// strengthWiringProvider 只為了讓 ai.NewRouter 建得出非 nil 的 router：這裡不會真的呼叫它.
type strengthWiringProvider struct{}

func (strengthWiringProvider) Name() string { return ai.ProviderGroq }

func (strengthWiringProvider) Candidates(context.Context, ai.Capability) ([]string, error) {
	return []string{"m"}, nil
}

func (strengthWiringProvider) Call(context.Context, string, *ai.Request) (string, error) {
	return "", nil
}

// [F1203-10] AI 停用（nil *ai.Router）必須得到 nil parser：直接 NewStrengthParser(nil router) 會得到「非 nil 的 Completer 介面裝著 nil 指標」，
// webhook 以為 AI 可用而在 Parse 時 panic.
func TestNewStrengthParserNilRouter(t *testing.T) {
	if got := newStrengthParser(nil); got != nil {
		t.Errorf("nil *ai.Router must give a nil parser (otherwise the Completer interface holds a nil pointer and Parse panics), got %+v", got)
	}
	r := ai.NewRouter(&ai.Settings{}, strengthWiringProvider{})
	if got := newStrengthParser(r); got == nil {
		t.Error("a real router must give a usable parser")
	}
}
