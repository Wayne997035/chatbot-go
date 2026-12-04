package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// [F1204-20] 反問卡兩個接點（clarifyGate / clarifyAnswer）的接線測試：stub 階段 0 行為改變，
// 但接點一定要接在「分類成功後、分派前」與「TypeIntentClarify 狀態」上，T3e 才能只寫本體.

const aiT2b1MealText = "午餐吃了牛肉麵" // 非固定指令（isFixedCommand 為 false，見各子測試的前提斷言）

// aiT2b1Spies 換掉兩個接點與 log_meal 分派列的 spy；Cleanup 一律換回.
type aiT2b1Spies struct {
	gateCalls   []intent.Decision
	gateResult  bool
	answerCalls int
	answerRes   bool
	routeCalls  int
}

func aiT2b1Install(t *testing.T) *aiT2b1Spies {
	t.Helper()
	s := &aiT2b1Spies{}
	oldGate, oldAnswer, oldRoute := clarifyGate, clarifyAnswer, intentRoutes[intent.LogMeal]
	t.Cleanup(func() {
		clarifyGate, clarifyAnswer, intentRoutes[intent.LogMeal] = oldGate, oldAnswer, oldRoute
	})
	clarifyGate = func(_ *WebhookHandler, _ context.Context, _ *textMessage, d *intent.Decision) bool {
		s.gateCalls = append(s.gateCalls, *d)
		return s.gateResult
	}
	clarifyAnswer = func(_ *WebhookHandler, _ context.Context, _ *textMessage) bool {
		s.answerCalls++
		return s.answerRes
	}
	intentRoutes[intent.LogMeal] = intentRoute{func(*WebhookHandler, context.Context, *textMessage, *intent.Decision) routeOutcome {
		s.routeCalls++
		return routeHandled
	}}
	return s
}

func aiT2b1Fixture(t *testing.T, res *intent.Decision) (*mealFixture, *aiT2Classifier) {
	t.Helper()
	f := newMealFixture(t, noodleText)
	c := &aiT2Classifier{res: *res}
	f.h.WithIntent(c)
	return f, c
}

func aiT2b1LogMeal(confidence string) *intent.Decision {
	return &intent.Decision{Intent: intent.LogMeal, Confidence: confidence, Args: map[string]string{}}
}

// [F1204-20] 閘門只在分類成功後被叫（退路不經過）、TypeIntentClarify 狀態一定交給按鈕回覆接點.
func TestClarifyHooksWiring(t *testing.T) {
	t.Run("gate_called_after_classify", func(t *testing.T) {
		if isFixedCommand(aiT2b1MealText) {
			t.Fatalf("premise: %q must not be a fixed command", aiT2b1MealText)
		}
		s := aiT2b1Install(t)
		f, c := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if len(s.gateCalls) != 1 || s.gateCalls[0].Intent != intent.LogMeal {
			t.Errorf("gate calls = %+v, want exactly one with Intent=log_meal", s.gateCalls)
		}
		if s.routeCalls != 1 || c.count() != 1 {
			t.Errorf("route calls = %d, classifier calls = %d, want 1 and 1", s.routeCalls, c.count())
		}
	})

	t.Run("gate_true_skips_route", func(t *testing.T) {
		s := aiT2b1Install(t)
		s.gateResult = true
		f, c := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if len(s.gateCalls) != 1 {
			t.Fatalf("gate calls = %d, want 1 (control: the gate must have been reached)", len(s.gateCalls))
		}
		if c.count() != 1 {
			t.Errorf("classifier calls = %d, want 1", c.count())
		}
		if s.routeCalls != 0 || len(f.qa.asked) != 0 || len(f.api.replies) != 0 || len(f.meals.Items) != 0 {
			t.Errorf("a gate that answered must stop the pipeline: route=%d qa=%d replies=%d meals=%d",
				s.routeCalls, len(f.qa.asked), len(f.api.replies), len(f.meals.Items))
		}
	})

	t.Run("gate_sees_cached_decision", func(t *testing.T) {
		s := aiT2b1Install(t)
		f, c := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		mr := miniredis.RunT(t)
		f.h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = f.h.limiter.Close() })
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if c.count() != 1 {
			t.Errorf("classifier calls = %d, want 1 (the second send is a cache hit)", c.count())
		}
		if len(s.gateCalls) != 2 || s.gateCalls[0].Intent != intent.LogMeal || s.gateCalls[1].Intent != intent.LogMeal {
			t.Errorf("gate calls = %+v, want two log_meal decisions (cache hit also passes the gate)", s.gateCalls)
		}
	})

	t.Run("fallback_skips_gate", func(t *testing.T) {
		// 正對照：同一組 spy 在 gate_called_after_classify 被叫過 1 次；這裡兩種退路都 0 次.
		s := aiT2b1Install(t)
		f, c := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		c.err = intent.ErrUnavailable
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if c.count() != 1 {
			t.Errorf("classifier calls = %d, want 1 (the failure path must really run)", c.count())
		}
		f.h.WithIntent(nil)
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if len(s.gateCalls) != 0 {
			t.Errorf("gate calls = %d, want 0: fallback paths must not pass the gate", len(s.gateCalls))
		}
	})

	setState := func(t *testing.T, f *mealFixture, typ conversation.StateType) {
		t.Helper()
		if err := f.h.convManager.Set(context.Background(), "U1", &conversation.State{Type: typ}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("clarify_state_goes_to_answer_hook", func(t *testing.T) {
		s := aiT2b1Install(t)
		s.answerRes = true
		f, c := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		setState(t, f, conversation.TypeIntentClarify)
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if s.answerCalls != 1 || c.count() != 0 || len(s.gateCalls) != 0 {
			t.Errorf("answer=%d classifier=%d gate=%d, want 1/0/0", s.answerCalls, c.count(), len(s.gateCalls))
		}
	})

	t.Run("clarify_answer_false_falls_through", func(t *testing.T) {
		s := aiT2b1Install(t)
		s.answerRes = false
		f, c := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		setState(t, f, conversation.TypeIntentClarify)
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if s.answerCalls != 1 || c.count() != 1 {
			t.Errorf("answer=%d classifier=%d, want 1/1 (an unhandled answer continues down the pipeline)", s.answerCalls, c.count())
		}
	})

	t.Run("other_state_skips_answer_hook", func(t *testing.T) {
		s := aiT2b1Install(t)
		s.answerRes = true
		f, _ := aiT2b1Fixture(t, aiT2b1LogMeal(intent.ConfidenceHigh))
		setState(t, f, conversation.TypeStrengthSets)
		f.h.handleTextMessage(context.Background(), "U1", aiT2b1MealText, "tok")
		if s.answerCalls != 0 {
			t.Errorf("answer calls = %d, want 0 for a non-clarify state", s.answerCalls)
		}
	})
}
