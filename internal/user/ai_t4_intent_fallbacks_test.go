package user

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// [F1204-28] 管理員統計的 intentFallbacks 區塊；本檔頂層識別字一律 aiT4 開頭.

// aiT4Reader 假的退路計數讀取器.
type aiT4Reader struct {
	since  time.Time
	counts map[string]int64
}

func (r aiT4Reader) IntentFallbackCounts() (since time.Time, counts map[string]int64) {
	return r.since, r.counts
}

func aiT4Keys(m map[string]any) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func aiT4WantKeys(t *testing.T, what string, m map[string]any, want ...string) {
	t.Helper()
	if len(m) != len(want) {
		t.Errorf("%s keys = %v, want exactly %v", what, aiT4Keys(m), want)
		return
	}
	for _, k := range want {
		if _, ok := m[k]; !ok {
			t.Errorf("%s lacks key %q: %v", what, k, aiT4Keys(m))
		}
	}
}

func TestStatsIntentFallbacksBlock(t *testing.T) {
	taipei := time.FixedZone("UTC+8", 8*3600)
	since := fixedNow.Add(-time.Hour).In(taipei)
	r := aiT4Reader{since: since, counts: map[string]int64{"budget": 3, "timeout": 1, "disabled": 0, "unavailable": 7}}
	out, body := statsOK(t, newTestHandler(&fakeStore{users: usersAt(fixedNow)}, nil).WithIntentFallbacks(r), "")
	if out.Users.Total != 1 {
		t.Errorf("users.total = %d, want 1 (the other blocks stay as before)", out.Users.Total)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	block, ok := raw["intentFallbacks"].(map[string]any)
	if !ok {
		t.Fatalf("intentFallbacks block missing: %s", body)
	}
	aiT4WantKeys(t, "intentFallbacks", block, "since", "byReason")
	gotSince, err := time.Parse(time.RFC3339Nano, block["since"].(string))
	if err != nil || !gotSince.Equal(since) || !strings.HasSuffix(block["since"].(string), "Z") {
		t.Errorf("since = %v (err %v), want %v in UTC (Z suffix)", block["since"], err, since)
	}
	items, _ := block["byReason"].([]any)
	wantOrder := []struct {
		reason string
		count  float64
	}{{"budget", 3}, {"disabled", 0}, {"timeout", 1}, {"unavailable", 7}}
	if len(items) != len(wantOrder) {
		t.Fatalf("byReason = %v, want %d items", items, len(wantOrder))
	}
	for i, w := range wantOrder {
		item, _ := items[i].(map[string]any)
		aiT4WantKeys(t, "byReason item", item, "reason", "count")
		if item["reason"] != w.reason || item["count"] != w.count {
			t.Errorf("byReason[%d] = %v, want reason=%s count=%v", i, item, w.reason, w.count)
		}
	}
}

func TestStatsWithoutIntentFallbackReaderOmitsBlock(t *testing.T) {
	handlers := map[string]*UserHandler{
		"never wired": newTestHandler(&fakeStore{users: usersAt(fixedNow)}, nil),
		"wired nil":   newTestHandler(&fakeStore{users: usersAt(fixedNow)}, nil).WithIntentFallbacks(nil),
	}
	for name, h := range handlers {
		t.Run(name, func(t *testing.T) {
			out, body := statsOK(t, h, "")
			if strings.Contains(body, `"intentFallbacks"`) || out.Users.Total != 1 {
				t.Errorf("intentFallbacks must be omitted and the rest intact: %s", body)
			}
		})
	}
}

func TestStatsIntentFallbackReaderIsReadOnly(t *testing.T) {
	if n := reflect.TypeFor[IntentFallbackReader]().NumMethod(); n != 1 {
		t.Fatalf("IntentFallbackReader has %d methods, want 1 (IntentFallbackCounts only)", n)
	}
	var r IntentFallbackReader = aiT4Reader{since: fixedNow}
	if _, ok := reflect.TypeOf(r).MethodByName("IntentFallbackCounts"); !ok {
		t.Fatal("fake lacks IntentFallbackCounts")
	}
}
