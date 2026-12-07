package conversation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// [F1204-19] 反問卡狀態 TypeIntentClarify：無 Redis 也能存、5 分鐘過期、舊 JSON 相容.
func TestIntentClarifyStateRoundTripAndTTL(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	m := newManager(nil, clk.now) // 無 Redis 的 Manager

	want := &PendingIntentClarify{
		Text:       "記錄",
		Candidates: []string{"log_meal", "log_workout"},
		Args:       map[string]string{"weight_kg": "65"},
	}
	if err := m.Set(ctx, "U1", &State{Type: TypeIntentClarify, IntentClarify: want}); err != nil {
		t.Fatalf("Set intent_clarify without Redis = %v, want nil (must not be in needShared)", err)
	}
	got, err := m.Get(ctx, "U1")
	if err != nil || got == nil || got.Type != TypeIntentClarify || got.IntentClarify == nil {
		t.Fatalf("Get = %+v, %v; want Type=%q with IntentClarify", got, err, TypeIntentClarify)
	}
	p := got.IntentClarify
	if p.Text != want.Text || len(p.Candidates) != 2 || p.Candidates[0] != "log_meal" || p.Candidates[1] != "log_workout" || p.Args["weight_kg"] != "65" {
		t.Errorf("round trip = %+v, want %+v", p, want)
	}

	// TTL 用字面 5 分鐘（釘住規格），不用 stateTTL 表示.
	clk.advance(5*time.Minute - time.Second)
	if got, _ := m.Get(ctx, "U1"); got == nil {
		t.Fatal("intent_clarify state expired before 5 minutes")
	}
	clk.advance(2 * time.Second)
	if got, _ := m.Get(ctx, "U1"); got != nil {
		t.Fatalf("intent_clarify state still present after 5 minutes + 1s: %+v", got)
	}

	// 舊 JSON（沒有 intentClarify）解出 nil.
	var old State
	if err := json.Unmarshal([]byte(`{"type":"strength_sets","regions":null}`), &old); err != nil || old.IntentClarify != nil {
		t.Errorf("old JSON decode = %+v, %v; want nil IntentClarify", old, err)
	}
	// nil 時 marshal 不含 intentClarify.
	data, err := json.Marshal(&State{Type: TypeStrengthSets})
	if err != nil || strings.Contains(string(data), "intentClarify") {
		t.Errorf("marshal without IntentClarify = %s, %v; want no intentClarify key", data, err)
	}
}
