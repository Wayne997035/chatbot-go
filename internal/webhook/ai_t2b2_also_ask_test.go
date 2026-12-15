package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/models"
	"chatbot-go/internal/storage/database/workout"
	"chatbot-go/internal/storage/storagetest"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// [F1204-21] 記錄又問合併機制的測試輔助；頂層識別字一律 aiT2b2 開頭.

type aiT2b2Msg = map[string]any

// aiT2b2Messages 取一次 Reply payload 裡的 messages.
func aiT2b2Messages(t *testing.T, payload map[string]any) []aiT2b2Msg {
	t.Helper()
	raw, ok := payload["messages"].([]any)
	if !ok {
		t.Fatalf("payload has no messages: %v", payload)
	}
	out := make([]aiT2b2Msg, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			t.Fatalf("message is not an object: %v", r)
		}
		out = append(out, m)
	}
	return out
}

// aiT2b2Body 訊息拿掉 quickReply 後的 JSON（比對「逐字不變」用）.
func aiT2b2Body(m aiT2b2Msg) string {
	c := make(aiT2b2Msg, len(m))
	for k, v := range m {
		if k != "quickReply" {
			c[k] = v
		}
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// aiT2b2QR 訊息的 quickReply JSON；沒有回空字串.
func aiT2b2QR(m aiT2b2Msg) string {
	q, ok := m["quickReply"]
	if !ok {
		return ""
	}
	b, _ := json.Marshal(q)
	return string(b)
}

func aiT2b2Text(m aiT2b2Msg) string {
	s, _ := m["text"].(string)
	return s
}

// aiT2b2Run 直接呼叫 composeAlsoAsk，回傳結果、新增的 Reply 次數與最後一次 Reply 的訊息.
func aiT2b2Run(
	t *testing.T, ctx context.Context, h *WebhookHandler, api *lineAPI, text string, record func(context.Context) bool,
) (outcome routeOutcome, replies int, msgs []aiT2b2Msg) {
	t.Helper()
	before := len(api.replies)
	outcome = h.composeAlsoAsk(ctx, &textMessage{userID: "U1", text: text, replyToken: "tok"}, record)
	replies = len(api.replies) - before
	if replies > 0 {
		msgs = aiT2b2Messages(t, api.replies[len(api.replies)-1])
	}
	return outcome, replies, msgs
}

// aiT2b2Meal 記餐 fixture；問答固定回 assistantAnswer；mutate 可再改 handler.
func aiT2b2Meal(t *testing.T, mutate func(*mealFixture), texts ...string) *mealFixture {
	t.Helper()
	f := newMealFixture(t, texts...)
	f.qa.answer = assistantAnswer
	if mutate != nil {
		mutate(f)
	}
	return f
}

func aiT2b2MealRecord(f *mealFixture, text string) func(context.Context) bool {
	return func(rctx context.Context) bool { return f.h.handleTextMeal(rctx, "U1", text, "tok", true) }
}

// aiT2b2MealRef 「關係式」的參考值：同一句不經合併、直接呼叫既有記錄函式得到的那則回覆.
func aiT2b2MealRef(t *testing.T, ctx context.Context, mutate func(*mealFixture), text string, texts ...string) aiT2b2Msg {
	t.Helper()
	f := aiT2b2Meal(t, mutate, texts...)
	aiT2b2MealRecord(f, text)(ctx)
	if len(f.api.replies) != 1 {
		t.Fatalf("reference record sent %d replies, want 1", len(f.api.replies))
	}
	return aiT2b2Messages(t, f.api.replies[0])[0]
}

func aiT2b2WantQA(t *testing.T, f *mealFixture, n int) {
	t.Helper()
	if len(f.qa.asked) != n {
		t.Errorf("qa requests = %d, want %d", len(f.qa.asked), n)
	}
}

// aiT2b2Workout 運動 fixture + 問答.
func aiT2b2Workout(t *testing.T) (*fitnessFixture, *qaCompleter) {
	t.Helper()
	f := newFitnessFixture(t)
	qa := &qaCompleter{answer: assistantAnswer}
	f.h.WithAssistant(assistant.New(&assistant.Config{Completer: qa}), nil)
	return f, qa
}

func aiT2b2WorkoutRecord(h *WebhookHandler) func(context.Context) bool {
	return func(rctx context.Context) bool {
		h.recordWorkout(rctx, "U1", "tok", fitness.Parse("跑步 30分鐘"), workout.SourceText, workoutDay{})
		return true
	}
}

// [F1204-21] TestAlsoAskCompose 先記再答、同一次 Reply 兩則、快速回覆掛最後一則且用記錄那組；
// 估算失敗 / 判非食物 / 需要追問不接問答，其餘沒寫入照答；記完剩不到 20 秒回固定句.
func TestAlsoAskCompose(t *testing.T) {
	const askText = "午餐吃了牛肉麵 熱量多少"
	bg := context.Background()

	t.Run("meal_recorded_and_answered", func(t *testing.T) {
		ref := aiT2b2MealRef(t, bg, nil, askText, noodleText)
		f := aiT2b2Meal(t, nil, noodleText)
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if outcome != routeHandled || replies != 1 || len(msgs) != 2 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/2", outcome, replies, len(msgs))
		}
		if len(f.meals.Items) != 1 || len(f.ai.reqs) != 1 {
			t.Errorf("meals=%d estimates=%d, want 1/1", len(f.meals.Items), len(f.ai.reqs))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) || aiT2b2QR(msgs[0]) != "" {
			t.Errorf("first message must be the record reply without quick reply:\n got %v\nwant %v", msgs[0], ref)
		}
		if !strings.Contains(aiT2b2Text(msgs[1]), assistantAnswer) {
			t.Errorf("second message must carry the answer: %v", msgs[1])
		}
		if aiT2b2QR(ref) == "" || aiT2b2QR(msgs[1]) != aiT2b2QR(ref) {
			t.Errorf("quick reply must be the record's set on the last message:\n got %s\nwant %s", aiT2b2QR(msgs[1]), aiT2b2QR(ref))
		}
		if strings.Contains(aiT2b2QR(msgs[1]), "記成一餐") {
			t.Errorf("answer's 記成一餐 button must not appear: %s", aiT2b2QR(msgs[1]))
		}
		aiT2b2WantQA(t, f, 1)
		prompt := f.qa.asked[0]
		if i, j := strings.Index(prompt, "剛剛已記錄一餐"), strings.Index(prompt, "【問題】"); i < 0 || j < i {
			t.Errorf("prompt must carry the recorded note before 【問題】 (note=%d question=%d):\n%s", i, j, prompt)
		}
	})

	t.Run("meal_estimate_failed_no_answer", func(t *testing.T) {
		f := aiT2b2Meal(t, nil) // 沒有估算答案 = 估算失敗
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 || !strings.Contains(aiT2b2Text(msgs[0]), "目前無法估算") {
			t.Fatalf("outcome=%v replies=%d msgs=%v, want one 目前無法估算 reply", outcome, replies, msgs)
		}
		aiT2b2WantQA(t, f, 0)
		if len(f.meals.Items) != 0 {
			t.Errorf("meals = %d, want 0", len(f.meals.Items))
		}
	})

	t.Run("meal_not_food_no_answer", func(t *testing.T) {
		ref := aiT2b2MealRef(t, bg, nil, askText, notFoodText)
		f := aiT2b2Meal(t, nil, notFoodText)
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/1", outcome, replies, len(msgs))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) || aiT2b2QR(msgs[0]) != aiT2b2QR(ref) {
			t.Errorf("must be the record's own reply verbatim:\n got %v\nwant %v", msgs[0], ref)
		}
		aiT2b2WantQA(t, f, 0)
		if len(f.meals.Items) != 0 {
			t.Errorf("meals = %d, want 0", len(f.meals.Items))
		}
	})

	t.Run("meal_clarify_no_answer", func(t *testing.T) {
		const text = "晚餐吃了便當 熱量多少"
		ref := aiT2b2MealRef(t, bg, nil, text, bentoClarify)
		f := aiT2b2Meal(t, nil, bentoClarify)
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, text, aiT2b2MealRecord(f, text))
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/1", outcome, replies, len(msgs))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) || aiT2b2QR(msgs[0]) != aiT2b2QR(ref) {
			t.Errorf("must be the clarify question verbatim:\n got %v\nwant %v", msgs[0], ref)
		}
		aiT2b2WantQA(t, f, 0)
		if st, _ := f.h.convManager.Get(bg, "U1"); st == nil || st.Type != conversation.TypeMealClarify {
			t.Errorf("state = %+v, want meal_clarify", st)
		}
	})

	t.Run("meal_plan_still_answered", func(t *testing.T) {
		const text = "我想吃牛肉麵 熱量多少"
		ref := aiT2b2MealRef(t, bg, nil, text, noodleText)
		f := aiT2b2Meal(t, nil, noodleText)
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, text, aiT2b2MealRecord(f, text))
		if outcome != routeHandled || replies != 1 || len(msgs) != 2 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/2", outcome, replies, len(msgs))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) {
			t.Errorf("first message must be the plan reply verbatim:\n got %v\nwant %v", msgs[0], ref)
		}
		if !strings.Contains(aiT2b2Text(msgs[1]), assistantAnswer) {
			t.Errorf("second message must carry the answer: %v", msgs[1])
		}
		aiT2b2WantQA(t, f, 1)
		if strings.Contains(f.qa.asked[0], "剛剛已記錄") {
			t.Errorf("nothing was written, the prompt must not claim a record:\n%s", f.qa.asked[0])
		}
		if len(f.ai.reqs) != 0 || len(f.meals.Items) != 0 {
			t.Errorf("estimates=%d meals=%d, want 0/0", len(f.ai.reqs), len(f.meals.Items))
		}
	})

	t.Run("meal_resend_still_answered", func(t *testing.T) {
		f := aiT2b2Meal(t, nil, noodleText)
		run := func() (int, []aiT2b2Msg) {
			_, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
			return replies, msgs
		}
		run()
		replies, msgs := run()
		if replies != 1 || len(msgs) != 2 {
			t.Fatalf("second send: replies=%d msgs=%d, want 1/2", replies, len(msgs))
		}
		if len(f.meals.Items) != 1 {
			t.Errorf("meals = %d, want 1 (resend is not recorded twice)", len(f.meals.Items))
		}
		aiT2b2WantQA(t, f, 2)
		if strings.Contains(f.qa.asked[1], "剛剛已記錄") {
			t.Errorf("resend wrote nothing, the prompt must not claim a record:\n%s", f.qa.asked[1])
		}
		if !strings.Contains(f.qa.asked[0], "剛剛已記錄一餐") {
			t.Errorf("first send wrote a meal, the prompt must say so:\n%s", f.qa.asked[0])
		}
	})

	t.Run("meal_estimate_disabled_still_answered", func(t *testing.T) {
		off := func(f *mealFixture) { f.h.WithNutrition(nil, &storagetest.Meals{}, nil) }
		ref := aiT2b2MealRef(t, bg, off, askText)
		f := aiT2b2Meal(t, off)
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if outcome != routeHandled || replies != 1 || len(msgs) != 2 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/2", outcome, replies, len(msgs))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) || !strings.Contains(aiT2b2Text(msgs[1]), assistantAnswer) {
			t.Errorf("record reply verbatim then the answer, got %v", msgs)
		}
		aiT2b2WantQA(t, f, 1)
	})

	t.Run("budget_short_retry_later", func(t *testing.T) {
		ref := aiT2b2MealRef(t, bg, nil, askText, noodleText)
		f := aiT2b2Meal(t, nil, noodleText)
		ctx, cancel := context.WithTimeout(bg, 23*time.Second)
		defer cancel()
		outcome, replies, msgs := aiT2b2Run(t, ctx, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if outcome != routeHandled || replies != 1 || len(msgs) != 2 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/2", outcome, replies, len(msgs))
		}
		if len(f.meals.Items) != 1 {
			t.Errorf("meals = %d, want 1", len(f.meals.Items))
		}
		aiT2b2WantQA(t, f, 0)
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) || aiT2b2QR(msgs[0]) != "" {
			t.Errorf("first message must be the record reply: %v", msgs[0])
		}
		if aiT2b2Text(msgs[1]) != "想問的可以再問我一次" || aiT2b2QR(msgs[1]) != aiT2b2QR(ref) {
			t.Errorf("second message must be the fixed sentence with the record's quick reply: %v", msgs[1])
		}
	})

	t.Run("budget_enough_answers", func(t *testing.T) {
		f := aiT2b2Meal(t, nil, noodleText)
		ctx, cancel := context.WithTimeout(bg, 25*time.Second)
		defer cancel()
		_, replies, msgs := aiT2b2Run(t, ctx, f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if replies != 1 || len(msgs) != 2 {
			t.Fatalf("replies=%d msgs=%d, want 1/2", replies, len(msgs))
		}
		aiT2b2WantQA(t, f, 1)
	})

	t.Run("not_handled_declines", func(t *testing.T) {
		f := aiT2b2Meal(t, nil)
		outcome, replies, _ := aiT2b2Run(t, bg, f.h, f.api, askText, func(context.Context) bool { return false })
		if outcome != routeDeclined || replies != 0 {
			t.Errorf("outcome=%v replies=%d, want declined/0", outcome, replies)
		}
		aiT2b2WantQA(t, f, 0)
	})

	t.Run("not_handled_but_replied_flushes", func(t *testing.T) {
		f := aiT2b2Meal(t, nil)
		record := func(rctx context.Context) bool {
			_ = f.h.line.ReplyText(rctx, "tok", "先回一則")
			return false
		}
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, askText, record)
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 || aiT2b2Text(msgs[0]) != "先回一則" {
			t.Fatalf("outcome=%v replies=%d msgs=%v, want the already produced reply sent once", outcome, replies, msgs)
		}
		aiT2b2WantQA(t, f, 0)
	})

	t.Run("workout_recorded_note", func(t *testing.T) {
		ref, _ := aiT2b2Workout(t)
		aiT2b2WorkoutRecord(ref.h)(bg)
		refMsg := aiT2b2Messages(t, ref.api.replies[0])[0]

		f, qa := aiT2b2Workout(t)
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, "跑步30分鐘 消耗多少", aiT2b2WorkoutRecord(f.h))
		if outcome != routeHandled || replies != 1 || len(msgs) != 2 {
			t.Fatalf("outcome=%v replies=%d msgs=%d, want handled/1/2", outcome, replies, len(msgs))
		}
		if len(f.workouts.Items) != 1 {
			t.Errorf("workouts = %d, want 1", len(f.workouts.Items))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(refMsg) || aiT2b2QR(msgs[0]) != "" {
			t.Errorf("first message must be the record reply without quick reply:\n got %v\nwant %v", msgs[0], refMsg)
		}
		if aiT2b2QR(refMsg) == "" || aiT2b2QR(msgs[1]) != aiT2b2QR(refMsg) {
			t.Errorf("quick reply must be the record's set on the last message:\n got %s\nwant %s", aiT2b2QR(msgs[1]), aiT2b2QR(refMsg))
		}
		if len(qa.asked) != 1 || !strings.Contains(qa.asked[0], "剛剛已記錄一筆運動") {
			t.Errorf("prompt must carry the workout note: %v", qa.asked)
		}
	})

	t.Run("workout_ask_duration_no_answer", func(t *testing.T) {
		f, qa := aiT2b2Workout(t)
		record := func(rctx context.Context) bool {
			f.h.askDuration(rctx, "U1", "tok", "跑步", workoutDay{})
			return true
		}
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, "跑步 消耗多少", record)
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 || !strings.Contains(aiT2b2Text(msgs[0]), "多久") {
			t.Fatalf("outcome=%v replies=%d msgs=%v, want the single duration question", outcome, replies, msgs)
		}
		if len(qa.asked) != 0 {
			t.Errorf("qa requests = %d, want 0 (the user answers the question first)", len(qa.asked))
		}
	})

	t.Run("workout_ask_sets_no_answer", func(t *testing.T) {
		f, qa := aiT2b2Workout(t)
		const text = "深蹲 60公斤 消耗多少"
		m := &textMessage{userID: "U1", text: text, replyToken: "tok"}
		record := func(rctx context.Context) bool {
			f.h.askStrengthSets(rctx, m)
			return true
		}
		outcome, replies, msgs := aiT2b2Run(t, bg, f.h, f.api, text, record)
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 || aiT2b2Text(msgs[0]) != strengthSetsAskMessage {
			t.Fatalf("outcome=%v replies=%d msgs=%v, want the single sets question", outcome, replies, msgs)
		}
		if len(qa.asked) != 0 {
			t.Errorf("qa requests = %d, want 0 (the user answers the question first)", len(qa.asked))
		}
	})
}

// [F1204-21] TestAlsoAskMergeReplies 合併純函式：快速回覆只掛最後一則、用記錄那組；最多 5 則.
func TestAlsoAskMergeReplies(t *testing.T) {
	qa := []models.QuickReplyItem{models.MessageItem("A", "A")}
	qb := []models.QuickReplyItem{models.MessageItem("B", "B")}
	labels := func(m any) []string {
		var q *models.QuickReply
		switch v := m.(type) {
		case models.TextMessage:
			q = v.QuickReply
		case models.FlexMessage:
			q = v.QuickReply
		}
		if q == nil {
			return nil
		}
		out := make([]string, 0, len(q.Items))
		for _, it := range q.Items {
			out = append(out, it.Action.Label)
		}
		return out
	}
	text := func(m any) string { s, _ := m.(models.TextMessage); return s.Text }
	want := func(t *testing.T, got []any, texts, lastQR []string) {
		t.Helper()
		if len(got) != len(texts) {
			t.Fatalf("len = %d, want %d: %#v", len(got), len(texts), got)
		}
		for i, m := range got {
			if text(m) != texts[i] {
				t.Errorf("msg[%d] text = %q, want %q", i, text(m), texts[i])
			}
			if i < len(got)-1 && labels(m) != nil {
				t.Errorf("msg[%d] must have no quick reply, got %v", i, labels(m))
			}
		}
		if g := labels(got[len(got)-1]); strings.Join(g, ",") != strings.Join(lastQR, ",") {
			t.Errorf("last quick reply = %v, want %v", g, lastQR)
		}
	}

	t.Run("two_text", func(t *testing.T) {
		got := mergeAlsoAskReplies([]any{models.NewText("R", qa...)}, []any{models.NewText("Q", qb...)})
		want(t, got, []string{"R", "Q"}, []string{"A"})
	})
	t.Run("record_without_quick_reply", func(t *testing.T) {
		got := mergeAlsoAskReplies([]any{models.NewText("R")}, []any{models.NewText("Q", qb...)})
		want(t, got, []string{"R", "Q"}, nil)
	})
	t.Run("flex_record", func(t *testing.T) {
		flex := models.FlexMessage{Type: "flex", AltText: "alt", Contents: map[string]any{"type": "bubble"}, QuickReply: &models.QuickReply{Items: qa}}
		got := mergeAlsoAskReplies([]any{flex}, []any{models.NewText("Q", qb...)})
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		first, ok := got[0].(models.FlexMessage)
		if !ok || first.QuickReply != nil || first.AltText != "alt" {
			t.Errorf("first must stay the flex message without quick reply: %#v", got[0])
		}
		if text(got[1]) != "Q" || strings.Join(labels(got[1]), ",") != "A" {
			t.Errorf("last must be Q with the record's quick reply: %#v", got[1])
		}
	})
	t.Run("cap_five", func(t *testing.T) {
		record := []any{models.NewText("R1"), models.NewText("R2"), models.NewText("R3"), models.NewText("R4", qa...)}
		got := mergeAlsoAskReplies(record, []any{models.NewText("Q1", qb...), models.NewText("Q2")})
		want(t, got, []string{"R1", "R2", "R3", "R4", "Q1"}, []string{"A"})
	})
	t.Run("no_answer", func(t *testing.T) {
		got := mergeAlsoAskReplies([]any{models.NewText("R", qa...)}, nil)
		want(t, got, []string{"R"}, []string{"A"})
	})
}
