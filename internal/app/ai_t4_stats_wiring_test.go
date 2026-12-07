package app

import (
	"chatbot-go/internal/platform/config"
	"reflect"
	"testing"
)

// [F1204-28] 管理員統計處理器真的接上 webhook 的退路計數（正式環境的唯一讀取出口）.
func TestBuildWiresIntentFallbacksIntoStats(t *testing.T) {
	a, err := build(&config.Config{}, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.userHandler == nil || a.webhook == nil {
		t.Fatalf("userHandler=%v webhook=%v, want both built", a.userHandler, a.webhook)
	}
	// reflect 對未匯出欄位可讀 Kind / IsNil / Elem / Pointer（不可 Interface / Set）.
	field := reflect.ValueOf(a.userHandler).Elem().FieldByName("fallbacks")
	if !field.IsValid() {
		t.Fatal("UserHandler has no fallbacks field")
	}
	if field.IsNil() {
		t.Fatal("the stats handler has no intent fallback reader: GET /api/v1/stats would omit intentFallbacks in production")
	}
	if got, want := field.Elem().Pointer(), reflect.ValueOf(a.webhook).Pointer(); got != want {
		t.Errorf("the reader is a different object (%#x) than the webhook handler (%#x): counts would never move", got, want)
	}
}
