package webhook

import (
	"chatbot-go/internal/intent"
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// [F1204-22] 分類旗標 LastTurnOfferedEdit 與快取繞過的守門測試（實作在 T2 的 intent_handler.go，本檔只釘住它）.

const aiT2b1Yes = "好"

// aiT2b1RouteSpy 把某意圖的分派列換成只計次的 spy；Cleanup 換回.
func aiT2b1RouteSpy(t *testing.T, name string) *int {
	t.Helper()
	n := new(int)
	old, had := intentRoutes[name]
	t.Cleanup(func() {
		if had {
			intentRoutes[name] = old
		} else {
			delete(intentRoutes, name)
		}
	})
	intentRoutes[name] = intentRoute{func(*WebhookHandler, context.Context, *textMessage, *intent.Decision) routeOutcome {
		*n++
		return routeHandled
	}}
	return n
}

func aiT2b1HintsFixture(t *testing.T, res *intent.Decision) (*honestyFixture, *aiT2Classifier) {
	t.Helper()
	f := newHonestyFixture(t)
	c := &aiT2Classifier{res: *res}
	f.h.WithIntent(c)
	return f, c
}

// [F1204-22] 旗標只在「上一輪助理是改數字提議、這句是肯定短句」時為真；帶旗標的分類不讀不寫同句快取.
func TestIntentHintsLastTurnOfferedEdit(t *testing.T) {
	chitchat := &intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}
	if isFixedCommand(aiT2b1Yes) || isFixedCommand(aiT2b1MealText) {
		t.Fatal("premise: the test sentences must not be fixed commands")
	}

	// flagFor 送一句並回傳分類器收到的旗標（分類器必須恰被叫 1 次）.
	flagFor := func(t *testing.T, f *honestyFixture, c *aiT2Classifier, text string) bool {
		t.Helper()
		f.quiet("U1", text)
		if len(c.hints) != 1 {
			t.Fatalf("classifier calls = %d, want 1 (control: the sentence must reach the classifier)", len(c.hints))
		}
		return c.hints[0].LastTurnOfferedEdit
	}

	t.Run("offer_affirmative_sets_flag", func(t *testing.T) {
		aiT2b1RouteSpy(t, intent.Chitchat)
		f, c := aiT2b1HintsFixture(t, chitchat)
		f.lastAnswer(honestyOffer)
		if !flagFor(t, f, c, aiT2b1Yes) {
			t.Error("an affirmative after an edit offer must set LastTurnOfferedEdit (corpus D8)")
		}
	})

	t.Run("offer_but_not_affirmative_no_flag", func(t *testing.T) {
		aiT2b1RouteSpy(t, intent.Chitchat)
		f, c := aiT2b1HintsFixture(t, chitchat)
		f.lastAnswer(honestyOffer)
		if flagFor(t, f, c, aiT2b1MealText) {
			t.Error("a non-affirmative sentence must not set the flag even after an offer")
		}
	})

	t.Run("plain_chat_no_flag", func(t *testing.T) {
		aiT2b1RouteSpy(t, intent.Chitchat)
		f, c := aiT2b1HintsFixture(t, chitchat)
		f.lastAnswer(honestyChat)
		if flagFor(t, f, c, aiT2b1Yes) {
			t.Error("an affirmative after a plain answer must not set the flag")
		}
	})

	t.Run("no_history_no_flag", func(t *testing.T) {
		aiT2b1RouteSpy(t, intent.Chitchat)
		f, c := aiT2b1HintsFixture(t, chitchat)
		if flagFor(t, f, c, aiT2b1Yes) {
			t.Error("an affirmative with no history must not set the flag")
		}
	})

	t.Run("no_assistant_no_flag", func(t *testing.T) {
		aiT2b1RouteSpy(t, intent.Chitchat)
		f, c := aiT2b1HintsFixture(t, chitchat)
		f.lastAnswer(honestyOffer)
		f.h.assistant = nil
		if flagFor(t, f, c, aiT2b1Yes) {
			t.Error("without an assistant the flag must stay false (and must not panic)")
		}
	})

	t.Run("cache_bypassed_when_flag", func(t *testing.T) {
		chitchatCalls := aiT2b1RouteSpy(t, intent.Chitchat)
		editCalls := aiT2b1RouteSpy(t, intent.EditRecord)
		f, c := aiT2b1HintsFixture(t, chitchat)
		mr := miniredis.RunT(t)
		f.h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = f.h.limiter.Close() })

		// ① 沒提議：分類 1 次、判閒聊.
		f.quiet("U1", aiT2b1Yes)
		if c.count() != 1 || *chitchatCalls != 1 {
			t.Fatalf("step 1: classifier=%d chitchat=%d, want 1/1", c.count(), *chitchatCalls)
		}
		// ② 再送：快取命中（正對照：證明這條路真的有快取）.
		f.quiet("U1", aiT2b1Yes)
		if c.count() != 1 || *chitchatCalls != 2 {
			t.Fatalf("step 2: classifier=%d chitchat=%d, want 1/2 (cache hit control)", c.count(), *chitchatCalls)
		}
		// ③ 助理提議後再送：帶旗標，不讀快取 → 分類第 2 次、收到旗標、判成修改.
		c.mu.Lock()
		c.res = intent.Decision{Intent: intent.EditRecord, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}
		c.mu.Unlock()
		f.lastAnswer(honestyOffer)
		f.quiet("U1", aiT2b1Yes)
		if c.count() != 2 || !c.hints[1].LastTurnOfferedEdit || *editCalls != 1 {
			t.Fatalf("step 3: classifier=%d hints=%+v edit=%d, want 2 / flag true / 1", c.count(), c.hints, *editCalls)
		}
		// ④ 助理改回一般回答再送：旗標消失，讀到 ① 存的閒聊；③ 的修改結果沒寫進快取.
		f.lastAnswer(honestyChat)
		f.quiet("U1", aiT2b1Yes)
		if c.count() != 2 || *chitchatCalls != 3 || *editCalls != 1 {
			t.Errorf("step 4: classifier=%d chitchat=%d edit=%d, want 2/3/1 (the flagged result must not be cached)", c.count(), *chitchatCalls, *editCalls)
		}
	})
}
