package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/intent"
	"context"
	"sync"
	"testing"
	"time"
)

// [F1204-28] 退路原因計數的測試；本檔頂層識別字一律 aiT4 開頭.

// aiT4Reasons 8 個 fallback 常數（測試自己列一份，不借被測的清單）.
func aiT4Reasons() []string {
	return []string{
		fallbackDisabled, fallbackFixedCommand, fallbackBudget, fallbackAIQuota,
		fallbackDailyLimit, fallbackTimeout, fallbackUnavailable, fallbackInvalidOutput,
	}
}

// aiT4WantCounts 鍵集合必須恰為 8 個常數；want 沒列的原因必須是 0.
func aiT4WantCounts(t *testing.T, got, want map[string]int64) {
	t.Helper()
	reasons := aiT4Reasons()
	if len(got) != len(reasons) {
		t.Errorf("snapshot keys = %v, want exactly the %d fallback constants", got, len(reasons))
	}
	for _, r := range reasons {
		n, ok := got[r]
		if !ok {
			t.Errorf("snapshot lacks key %q: %v", r, got)
		}
		if n != want[r] {
			t.Errorf("count[%q] = %d, want %d (all: %v)", r, n, want[r], got)
		}
	}
}

func TestIntentFallbackReasonCounts(t *testing.T) {
	// 觸發名 → 預期原因（classifier nil = disabled）；trig.name 不在表內 → Fatalf，aiT2Triggers 被增減時不得靜默少驗.
	wantReason := map[string]string{
		"classifier nil":                   fallbackDisabled,
		"classifier returns timeout error": fallbackTimeout,
		"all providers failed":             fallbackUnavailable,
		"invalid output":                   fallbackInvalidOutput,
		"daily limit exhausted":            fallbackDailyLimit,
		"remaining time below 46s":         fallbackBudget,
	}

	t.Run("keys_closed", func(t *testing.T) {
		got := (&WebhookHandler{}).fallbacks.snapshot()
		aiT4WantCounts(t, got, nil)
	})

	for _, trig := range aiT2Triggers() {
		reason, known := wantReason[trig.name]
		if !known {
			t.Fatalf("trigger %q is not in the expected-reason table: aiT2Triggers changed, update this test", trig.name)
		}
		t.Run(trig.name, func(t *testing.T) {
			f := newLegacyGoldenFixture(t)
			trig.setup(t, f)
			f.send(t, "午餐吃了牛肉麵")
			f.send(t, "跑步 會消耗比較多就對了")
			aiT4WantCounts(t, f.h.fallbacks.snapshot(), map[string]int64{reason: 2})
		})
	}

	t.Run("ai_quota", func(t *testing.T) {
		f := newLegacyGoldenFixture(t)
		c := &aiT2Classifier{res: aiT2Divergent}
		f.h.WithIntent(c)
		ctx := ai.EnsureBudget(context.Background())
		for range 2 { // PreFinalCalls = 2：問答前的額度用完
			if !ai.Take(ctx, false) {
				t.Fatal("the premise failed: the per-message budget ran out too early")
			}
		}
		f.h.handleTextMessage(ctx, "U1", "今天心情不錯出門走走", "tok")
		aiT4WantCounts(t, f.h.fallbacks.snapshot(), map[string]int64{fallbackAIQuota: 1})
		if c.count() != 0 {
			t.Errorf("classifier calls = %d, want 0", c.count())
		}
	})

	t.Run("fixed_command", func(t *testing.T) {
		f := newLegacyGoldenFixture(t)
		c := &aiT2Classifier{res: aiT2Divergent}
		f.h.WithIntent(c)
		f.h.stepAIIntent(context.Background(), &textMessage{userID: "U1", text: "今日統計", replyToken: "tok", fixedCommand: true})
		aiT4WantCounts(t, f.h.fallbacks.snapshot(), map[string]int64{fallbackFixedCommand: 1})
		if c.count() != 0 {
			t.Errorf("classifier calls = %d, want 0", c.count())
		}
	})

	t.Run("success_not_counted", func(t *testing.T) {
		f, _, _ := aiT4Fixture(t, aiT4Answer(t, intent.LogMeal, intent.ConfidenceHigh, "", false, nil))
		f.send(t, "午餐吃了牛肉麵")
		if len(f.meals.Items) != 1 {
			t.Fatalf("meals = %d, want 1 (the AI path must have run)", len(f.meals.Items))
		}
		aiT4WantCounts(t, f.h.fallbacks.snapshot(), nil)
	})

	t.Run("concurrent_adds", func(t *testing.T) {
		h := &WebhookHandler{}
		var wg sync.WaitGroup
		for range 50 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.fallbacks.add(fallbackBudget)
			}()
		}
		wg.Wait()
		aiT4WantCounts(t, h.fallbacks.snapshot(), map[string]int64{fallbackBudget: 50})
	})

	t.Run("reader_matches_snapshot", func(t *testing.T) {
		f := newLegacyGoldenFixture(t)
		f.h.WithIntent(nil)
		f.send(t, "午餐吃了牛肉麵")
		f.send(t, "跑步 會消耗比較多就對了")
		since, counts := f.h.IntentFallbackCounts()
		snap := f.h.fallbacks.snapshot()
		if len(counts) != len(snap) {
			t.Errorf("reader counts = %v, snapshot = %v", counts, snap)
		}
		for k, v := range snap {
			if counts[k] != v {
				t.Errorf("reader counts[%q] = %d, snapshot = %d", k, counts[k], v)
			}
		}
		aiT4WantCounts(t, counts, map[string]int64{fallbackDisabled: 2})
		if since.IsZero() || since.After(time.Now()) {
			t.Errorf("since = %v, want a non-zero time not after now", since)
		}
	})
}
