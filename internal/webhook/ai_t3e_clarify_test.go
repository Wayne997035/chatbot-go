package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// [F1204-19] 低信心反問卡與規則 7 窄字集否決的測試；helper 在 ai_t3e_route_test.go.
// 卡片提示句與按鈕標籤照 decision f19129bb 第 1 點逐字寫在測試裡，不引用產品常數取預期值.

const (
	aiT3eCardPrompt = "我不太確定你的意思，要我做哪一個？"
	aiT3eAskOnly    = "只是問問"
	aiT3eCancel     = "取消"
)

// aiT3eWantCard 斷言最後一則回覆是反問卡：提示句 + 快速回覆標籤恰為 labels（順序一致）.
func aiT3eWantCard(t *testing.T, f *aiT3eFix, sentence string, labels ...string) {
	t.Helper()
	if text, _ := lastMessage(t, f.api)["text"].(string); text != prQuoted(sentence, aiT3eCardPrompt) {
		t.Errorf("card text = %q, want %q", text, prQuoted(sentence, aiT3eCardPrompt))
	}
	if got := quickReplyTexts(t, f.api); !slices.Equal(got, labels) {
		t.Errorf("quick replies = %v, want %v", got, labels)
	}
}

// aiT3eWantNoWrites 這則訊息沒有任何寫入（運動、身體資料、餐點）.
func aiT3eWantNoWrites(t *testing.T, f *aiT3eFix) {
	t.Helper()
	if len(f.workouts.Items) != 0 || len(f.profiles.Items) != 0 || len(f.meals.Items) != 0 {
		t.Errorf("writes: workouts=%d profiles=%d meals=%d, want 0/0/0", len(f.workouts.Items), len(f.profiles.Items), len(f.meals.Items))
	}
}

func aiT3eWantState(t *testing.T, f *aiT3eFix, text string, cands ...string) {
	t.Helper()
	st := aiT3eState(t, f.h)
	if st == nil || st.Type != conversation.TypeIntentClarify || st.IntentClarify == nil {
		t.Fatalf("state = %+v, want intent_clarify with IntentClarify", st)
	}
	if st.IntentClarify.Text != text || !slices.Equal(st.IntentClarify.Candidates, cands) {
		t.Errorf("state = %+v, want text %q candidates %v", st.IntentClarify, text, cands)
	}
}

func aiT3eWantNoState(t *testing.T, f *aiT3eFix) {
	t.Helper()
	if st := aiT3eState(t, f.h); st != nil {
		t.Errorf("state = %+v, want none", st)
	}
}

func aiT3eSetCard(t *testing.T, h *WebhookHandler, text string, args map[string]string, cands ...string) {
	t.Helper()
	st := &conversation.State{Type: conversation.TypeIntentClarify, IntentClarify: &conversation.PendingIntentClarify{Text: text, Candidates: cands, Args: args}}
	if err := h.convManager.Set(context.Background(), "U1", st); err != nil {
		t.Fatal(err)
	}
}

const (
	aiT3eNote1 = "【系統備註】"
	aiT3eNote2 = "沒有產生修改確認卡"
)

// TestLowConfidenceClarify [F1204-19] 規格規則 2 / 3：低信心且候選含寫入類 → 反問卡（0 寫入）；全是讀類 → 問答；按鈕回覆直接分派、不叫 AI.
func TestLowConfidenceClarify(t *testing.T) {
	const (
		d7Text  = "記錄"
		w44Text = "跑步 30分鐘 體重 70"
		oneText = "我最近瘦到 65公斤"
	)

	t.Run("d7_two_write_candidates_card", func(t *testing.T) {
		meal, workout := aiT3eSpy(t, intent.LogMeal, true), aiT3eSpy(t, intent.LogWorkout, true)
		f := newAiT3eFix(t, aiT3eLow(intent.LogMeal, intent.LogWorkout))
		f.say(t, d7Text)
		aiT3eWantCard(t, f, d7Text, "記成一餐", "記成運動", aiT3eCancel)
		aiT3eWantNoWrites(t, f)
		aiT3eWantState(t, f, d7Text, intent.LogMeal, intent.LogWorkout)
		if len(f.qa.asked) != 0 || f.cls.count() != 1 || meal.n() != 0 || workout.n() != 0 {
			t.Errorf("qa=%d classifier=%d spies=%d/%d, want 0/1/0/0", len(f.qa.asked), f.cls.count(), meal.n(), workout.n())
		}
	})

	t.Run("w44_workout_or_profile_card", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		f.say(t, w44Text)
		aiT3eWantCard(t, f, w44Text, "記成運動", "更新身體資料", aiT3eCancel)
		aiT3eWantNoWrites(t, f)
		aiT3eWantState(t, f, w44Text, intent.LogWorkout, intent.UpdateProfile)
	})

	t.Run("one_write_candidate_card", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.Chitchat, intent.UpdateProfile))
		f.say(t, oneText)
		aiT3eWantCard(t, f, oneText, "更新身體資料", aiT3eAskOnly, aiT3eCancel)
		aiT3eWantNoWrites(t, f)
		aiT3eWantState(t, f, oneText, intent.UpdateProfile)
	})

	t.Run("all_read_goes_to_qa", func(t *testing.T) {
		const text = "跑步 會消耗比較多就對了"
		spy := aiT3eSpy(t, intent.AskQuestion, true)
		f := newAiT3eFix(t, aiT3eLow(intent.AskQuestion, intent.Chitchat))
		f.say(t, text)
		if len(f.qa.asked) != 1 || !strings.Contains(f.qa.asked[0], text) || len(f.api.replies) != 1 {
			t.Errorf("qa asked=%q replies=%d, want 1 question with the original text and 1 reply", f.qa.asked, len(f.api.replies))
		}
		if spy.n() != 0 {
			t.Errorf("ask_question route calls = %d, want 0 (the gate answers rule 3 itself)", spy.n())
		}
		if strings.Contains(f.api.lastReply(t), aiT3eCardPrompt) {
			t.Error("all-read candidates must not get a card")
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("tap_dispatches_without_ai", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogWorkout, true)
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		f.say(t, w44Text)
		f.tapButton("記成運動")
		if f.cls.count() != 1 {
			t.Errorf("classifier calls = %d, want 1 (a tap must not call the AI)", f.cls.count())
		}
		if spy.n() != 1 {
			t.Fatalf("log_workout route calls = %d, want 1", spy.n())
		}
		d := spy.decisions[0]
		if d.Intent != intent.LogWorkout || d.Confidence != intent.ConfidenceHigh || d.AlsoAsk || spy.texts[0] != w44Text {
			t.Errorf("route got %+v text %q, want log_workout/high/AlsoAsk=false/original text", d, spy.texts[0])
		}
		if d.Args == nil {
			t.Error("Decision.Args must never be nil")
		}
		aiT3eWantNoState(t, f)
		if len(f.api.replies) != 2 || !strings.Contains(f.api.lastReply(t), aiT3eSpyMarker) {
			t.Errorf("replies = %d last = %s, want card then the spy marker (no second card)", len(f.api.replies), f.api.lastReply(t))
		}
	})

	t.Run("clarified_route_declined_replies_fixed_sentence", func(t *testing.T) {
		const text = "午餐吃了"
		spy := aiT3eSpy(t, intent.LogMeal, false)
		f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
		aiT3eSetCard(t, f.h, text, map[string]string{}, intent.LogMeal)
		f.tapButton("記成一餐")
		if spy.n() != 1 || spy.texts[0] != text {
			t.Errorf("log_meal route calls = %d texts = %q, want 1 with the original text", spy.n(), spy.texts)
		}
		if got := lastMessage(t, f.api)["text"]; got != prNoMeal || len(f.qa.asked) != 0 {
			t.Errorf("reply = %q qa asked = %q, want %q and no question", got, f.qa.asked, prNoMeal)
		}
		if f.cls.count() != 0 || len(f.meals.Items) != 0 || len(f.api.replies) != 1 {
			t.Errorf("classifier=%d meals=%d replies=%d, want 0/0/1 (a declined tap must not leak the button text downstream)", f.cls.count(), len(f.meals.Items), len(f.api.replies))
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("clarified_edit_record_declined_keeps_edit_tried", func(t *testing.T) {
		const text = "把牛肉三明治改為早餐"
		f := newHonestyFixture(t)
		c := &aiT2Classifier{res: *aiT3eHigh(intent.EditRecord)}
		f.h.WithIntent(c)
		f.plan.answers = []string{planNone}
		if err := f.h.convManager.Set(context.Background(), "U1", &conversation.State{
			Type:          conversation.TypeIntentClarify,
			IntentClarify: &conversation.PendingIntentClarify{Text: text, Candidates: []string{intent.EditRecord}, Args: map[string]string{}},
		}); err != nil {
			t.Fatal(err)
		}
		f.quiet("U1", "修改紀錄")
		if got := f.planner.calls.Load(); got != 1 {
			t.Fatalf("planner calls = %d, want 1", got)
		}
		if got := lastMessage(t, f.api)["text"]; got != editInvalidMessage || len(f.qa.asked) != 0 {
			t.Fatalf("reply = %q qa asked = %q, want %q and no question", got, f.qa.asked, editInvalidMessage)
		}
		if c.count() != 0 || f.buttonData(t, "ok") != "" {
			t.Errorf("classifier=%d card=%q, want 0 / no card", c.count(), f.buttonData(t, "ok"))
		}
		if st, _ := f.h.convManager.Get(context.Background(), "U1"); st != nil {
			t.Errorf("state = %+v, want none", st)
		}

		// 正對照：同一個夾具、不經卡片、分類器直接回 edit_record high → 備註一樣取得到.
		g := newHonestyFixture(t)
		g.h.WithIntent(&aiT2Classifier{res: *aiT3eHigh(intent.EditRecord)})
		g.plan.answers = []string{planNone}
		g.quiet("U1", text)
		if len(g.qa.asked) != 1 || !strings.Contains(g.qa.asked[0], aiT3eNote1) || !strings.Contains(g.qa.asked[0], aiT3eNote2) {
			t.Errorf("control: QA prompt = %q, want both note literals", g.qa.asked)
		}
	})

	t.Run("low_edit_record_card_tap_keeps_edit_tried", func(t *testing.T) {
		const text = "把牛肉三明治改為早餐"
		if isFixedCommand(text) {
			t.Fatalf("premise: %q must not be a fixed command", text)
		}
		f := newHonestyFixture(t)
		c := &aiT2Classifier{res: *aiT3eLow(intent.EditRecord, "")}
		f.h.WithIntent(c)
		f.plan.answers = []string{planNone}
		f.quiet("U1", text)
		if got := quickReplyTexts(t, f.api); !slices.Equal(got, []string{"修改紀錄", aiT3eAskOnly, aiT3eCancel}) {
			t.Fatalf("quick replies = %v, want [修改紀錄 只是問問 取消]", got)
		}
		if f.planner.calls.Load() != 0 || len(f.qa.asked) != 0 {
			t.Errorf("planner=%d qa=%d, want 0/0 before the tap", f.planner.calls.Load(), len(f.qa.asked))
		}
		st, _ := f.h.convManager.Get(context.Background(), "U1")
		if st == nil || st.Type != conversation.TypeIntentClarify || st.IntentClarify == nil || !slices.Equal(st.IntentClarify.Candidates, []string{intent.EditRecord}) {
			t.Fatalf("state = %+v, want intent_clarify with candidates [edit_record]", st)
		}
		f.quiet("U1", "修改紀錄")
		if c.count() != 1 || f.planner.calls.Load() != 1 {
			t.Errorf("classifier=%d planner=%d, want 1/1", c.count(), f.planner.calls.Load())
		}
		if got := lastMessage(t, f.api)["text"]; got != editInvalidMessage || len(f.qa.asked) != 0 {
			t.Fatalf("reply = %q qa asked = %q, want %q and no question", got, f.qa.asked, editInvalidMessage)
		}
		if strings.Contains(f.api.lastReply(t), "postback") {
			t.Errorf("no confirm card expected: %s", f.api.lastReply(t))
		}
		if st, _ := f.h.convManager.Get(context.Background(), "U1"); st != nil {
			t.Errorf("state = %+v, want none", st)
		}
	})

	t.Run("just_asking_answers_original", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.Chitchat, intent.UpdateProfile))
		f.say(t, oneText)
		f.tapButton(aiT3eAskOnly)
		if len(f.qa.asked) != 1 || !strings.Contains(f.qa.asked[0], oneText) {
			t.Errorf("qa asked = %q, want 1 question with the original text", f.qa.asked)
		}
		if len(f.profiles.Items) != 0 || f.cls.count() != 1 {
			t.Errorf("profiles=%d classifier=%d, want 0/1", len(f.profiles.Items), f.cls.count())
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("cancel_clears_without_write", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.LogMeal, intent.LogWorkout))
		f.say(t, d7Text)
		f.tapButton(aiT3eCancel)
		if !strings.Contains(f.api.lastReply(t), "已取消") {
			t.Errorf("reply = %s, want 已取消", f.api.lastReply(t))
		}
		aiT3eWantNoState(t, f)
		aiT3eWantNoWrites(t, f)
		if f.cls.count() != 1 || len(f.qa.asked) != 0 {
			t.Errorf("classifier=%d qa=%d, want 1/0", f.cls.count(), len(f.qa.asked))
		}
	})

	t.Run("other_text_is_new_message", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.LogMeal, intent.LogWorkout))
		f.say(t, d7Text)
		f.setDecision(aiT3eHigh(intent.AskQuestion))
		f.say(t, "今天天氣如何")
		aiT3eWantNoState(t, f)
		if f.cls.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 (a different text is a new message)", f.cls.count())
		}
	})

	t.Run("expired_state_calls_classifier", func(t *testing.T) {
		start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
		var elapsed atomic.Int64 // 時鐘會被處理訊息的 goroutine 讀，用 atomic 避免競態
		spy := aiT3eSpy(t, intent.LogWorkout, true)
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		f.h.convManager = conversation.NewMemoryManagerWithClock(func() time.Time { return start.Add(time.Duration(elapsed.Load())) })
		f.say(t, w44Text)
		elapsed.Store(int64(5*time.Minute + time.Second))
		if isFixedCommand("記成運動") {
			t.Fatal("premise: the button text must not be a fixed command")
		}
		f.tapButton("記成運動")
		if f.cls.count() != 1 || spy.n() != 0 {
			t.Errorf("classifier=%d log_workout spy=%d, want 1/0 (an expired card label is not classified)", f.cls.count(), spy.n())
		}
		if got := lastMessage(t, f.api)["text"]; got != prExpired {
			t.Errorf("reply = %q, want %q", got, prExpired)
		}
	})

	t.Run("expired_toggle_button_runs_fixed_command", func(t *testing.T) {
		const text = "開啟天氣特報"
		if !isFixedCommand(text) {
			t.Fatalf("premise: %q must be a fixed command", text)
		}
		withAI := newIntentFixture(t, answerJSON("none", "", "high"))
		got := withAI.say(t, text)
		without := newIntentFixture(t, answerJSON("none", "", "high"))
		without.h.WithIntent(nil)
		want := without.say(t, text)
		if withAI.ai.count() != 0 {
			t.Errorf("classifier calls = %d, want 0 (fixed commands never reach the AI)", withAI.ai.count())
		}
		if got != want {
			t.Errorf("reply with a classifier = %s, want the same as without one: %s", got, want)
		}
		gs, _ := withAI.conv.Get(context.Background(), "U1")
		ws, _ := without.conv.Get(context.Background(), "U1")
		if (gs == nil) != (ws == nil) || (gs != nil && gs.Type != ws.Type) {
			t.Errorf("state with classifier = %+v, without = %+v, want the same type", gs, ws)
		}
		if !slices.Equal(withAI.subs.writes, without.subs.writes) {
			t.Errorf("subscription writes = %v, want %v", withAI.subs.writes, without.subs.writes)
		}
	})

	t.Run("erasure_blocks_state", func(t *testing.T) {
		fake := newHookRedis()
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		f.h.convManager = conversation.NewManager(fake.client(t))
		markErased(t, f.h.erased, context.Background(), "U1")
		if isFixedCommand(w44Text) {
			t.Fatalf("premise: %q must not be a fixed command", w44Text)
		}
		f.h.handleTextMessage(sentMinuteAgo(), "U1", w44Text, "tok")
		if reply := replyTextOf(t, f.api.lastReply(t)); !strings.Contains(reply, erasedMessage) {
			t.Errorf("reply = %s, want erasedMessage", reply)
		}
		if n := fake.convSets(); n != 0 || fake.has("conv:U1") {
			t.Errorf("SET conv:* count = %d, conv:U1 present = %v, want 0/false", n, fake.has("conv:U1"))
		}
		aiT3eWantNoWrites(t, f)
	})

	t.Run("no_state_backend_goes_to_qa", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		f.h.convManager = nil
		f.say(t, w44Text)
		if len(f.qa.asked) != 1 || len(f.api.replies) != 1 {
			t.Errorf("qa=%d replies=%d, want 1/1", len(f.qa.asked), len(f.api.replies))
		}
		if strings.Contains(f.api.lastReply(t), aiT3eCardPrompt) {
			t.Error("without a state backend there must be no card")
		}
		aiT3eWantNoWrites(t, f)
	})

	t.Run("args_kept_for_primary", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.UpdateProfile, true)
		low := aiT3eLow(intent.UpdateProfile, "")
		low.Args = map[string]string{"weight_kg": "65"}
		f := newAiT3eFix(t, low)
		f.say(t, oneText)
		aiT3eWantCard(t, f, oneText, "更新身體資料", aiT3eAskOnly, aiT3eCancel)
		f.tapButton("更新身體資料")
		if spy.n() != 1 || spy.decisions[0].Args["weight_kg"] != "65" {
			t.Fatalf("update_profile route calls = %d decisions = %+v, want 1 with weight_kg=65", spy.n(), spy.decisions)
		}

		// 點到 alt：不帶原決策的 args.
		spy2 := aiT3eSpy(t, intent.UpdateProfile, true)
		wlow := aiT3eLow(intent.LogWorkout, intent.UpdateProfile)
		wlow.Args = map[string]string{"duration_min": "30"}
		g := newAiT3eFix(t, wlow)
		g.say(t, w44Text)
		g.tapButton("更新身體資料")
		if spy2.n() != 1 || len(spy2.decisions[0].Args) != 0 || spy2.decisions[0].Args == nil {
			t.Errorf("alt tap decisions = %+v, want 1 with empty non-nil Args", spy2.decisions)
		}
	})
}

// TestWriteVetoNarrowWords [F1204-19] 規則 7：AI 判純記錄高信心、但句中有窄問句字且非 also_ask → 反問卡、0 寫入（範圍 log_meal / log_workout / update_profile）.
func TestWriteVetoNarrowWords(t *testing.T) {
	const example = "午餐吃了牛肉麵 是不是太油"

	t.Run("narrow_words", func(t *testing.T) {
		for _, w := range []string{"？", "?", "嗎", "多少", "是不是", "為何", "怎麼"} {
			t.Run(w, func(t *testing.T) {
				spy := aiT3eSpy(t, intent.LogMeal, true)
				f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
				f.say(t, "午餐吃了牛肉麵 "+w)
				aiT3eWantCard(t, f, "午餐吃了牛肉麵 "+w, "記成一餐", aiT3eAskOnly, aiT3eCancel)
				if spy.n() != 0 {
					t.Errorf("log_meal route calls = %d, want 0", spy.n())
				}
				aiT3eWantNoWrites(t, f)
			})
		}
		t.Run("example_sentence", func(t *testing.T) {
			spy := aiT3eSpy(t, intent.LogMeal, true)
			f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
			f.say(t, example)
			aiT3eWantCard(t, f, example, "記成一餐", aiT3eAskOnly, aiT3eCancel)
			if spy.n() != 0 {
				t.Errorf("log_meal route calls = %d, want 0", spy.n())
			}
		})
	})

	t.Run("also_ask_not_vetoed", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogMeal, true)
		d := aiT3eHigh(intent.LogMeal)
		d.AlsoAsk = true
		f := newAiT3eFix(t, d)
		f.say(t, example)
		if spy.n() != 1 || !spy.decisions[0].AlsoAsk {
			t.Fatalf("log_meal route calls = %d decisions = %+v, want 1 with AlsoAsk=true", spy.n(), spy.decisions)
		}
		aiT3eWantNoState(t, f)
		if strings.Contains(f.api.lastReply(t), aiT3eCardPrompt) {
			t.Error("also_ask must not be vetoed into a card")
		}
	})

	t.Run("outside_set_trusted", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogMeal, true)
		f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
		f.say(t, "晚餐吃了便當 呢")
		if spy.n() != 1 {
			t.Errorf("log_meal route calls = %d, want 1 (a word outside the narrow set is trusted)", spy.n())
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("update_profile_in_scope", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.UpdateProfile, true)
		d := aiT3eHigh(intent.UpdateProfile)
		d.Args = map[string]string{"weight_kg": "70"}
		f := newAiT3eFix(t, d)
		f.say(t, "體重70是不是太重")
		aiT3eWantCard(t, f, "體重70是不是太重", "更新身體資料", aiT3eAskOnly, aiT3eCancel)
		if spy.n() != 0 {
			t.Errorf("update_profile route calls = %d, want 0", spy.n())
		}
	})

	// [F1207-06] 小問號 U+FE56 是問號的相容字形，同樣要被否決.
	t.Run("small_question_mark", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.UpdateProfile, true)
		d := aiT3eHigh(intent.UpdateProfile)
		d.Args = map[string]string{"weight_kg": "70"}
		f := newAiT3eFix(t, d)
		f.say(t, "體重70﹖")
		aiT3eWantCard(t, f, "體重70﹖", "更新身體資料", aiT3eAskOnly, aiT3eCancel)
		if spy.n() != 0 {
			t.Errorf("update_profile route calls = %d, want 0", spy.n())
		}
		aiT3eWantNoWrites(t, f)
	})

	// [F1207-08] 問號的其餘相容字形（︖ ⁇ ⁈ ⁉）同樣要被否決；無問號的「體重70」照常寫入.
	for _, tc := range []struct{ name, text string }{
		// [F1214-05] 決策 561890bb：❓（U+2753）❔（U+2754）也算問號，含帶 VS16 的寫法.
		{"red_question_mark", "體重70❓"},
		{"white_question_mark", "體重70❔"},
		{"red_question_mark_vs16", "體重70❓️"},
		{"vertical_question_mark", "體重70︖"},
		{"double_question_mark", "體重70⁇"},
		{"question_exclamation_mark", "體重70⁈"},
		{"exclamation_question_mark", "體重70⁉\ufe0f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := aiT3eSpy(t, intent.UpdateProfile, true)
			d := aiT3eHigh(intent.UpdateProfile)
			d.Args = map[string]string{"weight_kg": "70"}
			f := newAiT3eFix(t, d)
			f.say(t, tc.text)
			aiT3eWantCard(t, f, tc.text, "更新身體資料", aiT3eAskOnly, aiT3eCancel)
			if spy.n() != 0 {
				t.Errorf("update_profile route calls = %d, want 0", spy.n())
			}
			aiT3eWantNoWrites(t, f)
		})
	}

	t.Run("no_question_mark_writes", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.UpdateProfile, true)
		d := aiT3eHigh(intent.UpdateProfile)
		d.Args = map[string]string{"weight_kg": "70"}
		f := newAiT3eFix(t, d)
		f.say(t, "體重70")
		if spy.n() != 1 {
			t.Errorf("update_profile route calls = %d, want 1", spy.n())
		}
	})

	t.Run("out_of_scope_write_not_vetoed", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.QuakeOn, true)
		f := newAiT3eFix(t, aiT3eHigh(intent.QuakeOn))
		f.say(t, "可以幫我開地震通知嗎")
		if spy.n() != 1 {
			t.Errorf("quake_on route calls = %d, want 1 (subscription switches are outside rule 7)", spy.n())
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("also_ask_false_originals", func(t *testing.T) {
		rows := []struct {
			name, text, intentName, label string
		}{
			{"D12", "午餐吃了牛肉麵 熱量多少", intent.LogMeal, "記成一餐"},
			{"A8", "今天跑步 30分鐘 消耗多少", intent.LogWorkout, "記成運動"},
			{"W47", "下午臥推 50公斤 5下 熱量多少？", intent.LogWorkout, "記成運動"},
		}
		for _, r := range rows {
			t.Run(r.name, func(t *testing.T) {
				spy := aiT3eSpy(t, r.intentName, true)
				f := newAiT3eFix(t, aiT3eHigh(r.intentName))
				f.say(t, r.text)
				aiT3eWantCard(t, f, r.text, r.label, aiT3eAskOnly, aiT3eCancel)
				if spy.n() != 0 {
					t.Errorf("%s route calls = %d, want 0", r.intentName, spy.n())
				}
				aiT3eWantNoWrites(t, f)
			})
		}
	})

	t.Run("read_intent_not_vetoed", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.AskQuestion, true)
		f := newAiT3eFix(t, aiT3eHigh(intent.AskQuestion))
		f.say(t, "跑步 30分鐘 會瘦嗎")
		if spy.n() != 1 {
			t.Errorf("ask_question route calls = %d, want 1", spy.n())
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("tap_not_reasked", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogMeal, true)
		f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
		f.say(t, example)
		f.tapButton("記成一餐")
		if spy.n() != 1 {
			t.Fatalf("log_meal route calls = %d, want 1", spy.n())
		}
		d := spy.decisions[0]
		if d.Confidence != intent.ConfidenceHigh || d.AlsoAsk || spy.texts[0] != example {
			t.Errorf("route got %+v text %q, want high/AlsoAsk=false/original text", d, spy.texts[0])
		}
		if f.cls.count() != 1 || !strings.Contains(f.api.lastReply(t), aiT3eSpyMarker) {
			t.Errorf("classifier=%d last=%s, want 1 and the spy marker (the tap must not be vetoed again)", f.cls.count(), f.api.lastReply(t))
		}
	})
}

// TestIntentClarifyLabelsCoverWriteIntents [F1204-19] 每個寫入類意圖都有按鈕標籤（registry 新增寫入意圖時不會漏）；讀類沒有.
func TestIntentClarifyLabelsCoverWriteIntents(t *testing.T) {
	seen := map[string]string{aiT3eAskOnly: "just asking", aiT3eCancel: "cancel"}
	for _, s := range intent.Specs() {
		label, has := intentClarifyLabels[s.Name]
		switch s.Class {
		case intent.ClassWrite:
			if label == "" {
				t.Errorf("write intent %q has no clarify label", s.Name)
				continue
			}
			if n := utf8.RuneCountInString(label); n > maxQuickReplyLabelLen {
				t.Errorf("label %q of %q has %d runes, want <= %d", label, s.Name, n, maxQuickReplyLabelLen)
			}
			if other, dup := seen[label]; dup {
				t.Errorf("label %q of %q duplicates %q", label, s.Name, other)
			}
			seen[label] = s.Name
		default:
			if has {
				t.Errorf("read intent %q must not have a clarify label (%q)", s.Name, label)
			}
		}
	}
	// 十個標籤字面照 decision f19129bb 第 1 點.
	wantLabels := []struct{ name, label string }{
		{intent.LogMeal, "記成一餐"},
		{intent.LogWorkout, "記成運動"},
		{intent.UpdateProfile, "更新身體資料"},
		{intent.EditRecord, "修改紀錄"},
		{intent.AdjustPortion, "調整份量"},
		{intent.AddToMeal, "加進上一餐"},
		{intent.WeatherWarningOn, "開啟天氣特報"},
		{intent.WeatherWarningOff, "關閉天氣特報"},
		{intent.QuakeOn, "開啟地震海嘯警告"},
		{intent.QuakeOff, "關閉地震海嘯警告"},
	}
	if len(intentClarifyLabels) != len(wantLabels) {
		t.Errorf("labels = %d, want %d", len(intentClarifyLabels), len(wantLabels))
	}
	seenIntent := map[string]bool{}
	for _, w := range wantLabels {
		if seenIntent[w.name] {
			t.Errorf("duplicate intent %q in wantLabels", w.name)
		}
		seenIntent[w.name] = true
		if got := intentClarifyLabels[w.name]; got != w.label {
			t.Errorf("label of %q = %q, want %q", w.name, got, w.label)
		}
	}
	// 反向：標籤表裡沒有 registry 不認識的意圖.
	known := map[string]bool{}
	for _, s := range intent.Specs() {
		known[s.Name] = true
	}
	for name := range intentClarifyLabels {
		if !known[name] {
			t.Errorf("label for unknown intent %q", name)
		}
	}
}

// TestAIClarifyTapNoSecondAsk [F1209-10] 通用確認卡點按後以原句重新分派：同一則訊息最多反問 1 次，不得再出「要記哪一個」第二張卡.
func TestAIClarifyTapNoSecondAsk(t *testing.T) {
	const (
		w44Text    = "跑步 30分鐘 體重 70"
		askLiteral = "這句同時有運動和身體資料，要記哪一個？" // 字面值，不引用產品常數取預期值
	)

	t.Run("tap_mixed_records_no_second_ask", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		aiT3eSetCard(t, f.h, w44Text, nil, intent.LogWorkout, intent.UpdateProfile)
		f.tapButton("記成運動")
		if f.cls.count() != 0 {
			t.Errorf("classifier calls = %d, want 0 (a tap must not call the AI)", f.cls.count())
		}
		if len(f.workouts.Items) != 1 || len(f.profiles.Items) != 0 {
			t.Fatalf("workouts=%+v profiles=%+v, want 1 record and no profile", f.workouts.Items, f.profiles.Items)
		}
		if w := f.workouts.Items[0]; w.Activity != "跑步" || w.DurationMin != 30 {
			t.Errorf("workout = %+v, want 跑步 30 min", w)
		}
		reply, _ := lastMessage(t, f.api)["text"].(string)
		mustContainAll(t, reply, profileNotUpdatedNote)
		mustNotContainAny(t, reply, askLiteral)
	})

	t.Run("tap_profile_no_second_ask", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eLow(intent.LogWorkout, intent.UpdateProfile))
		aiT3eSetCard(t, f.h, w44Text, nil, intent.LogWorkout, intent.UpdateProfile)
		f.tapButton("更新身體資料")
		// [F1211-12]：它是第二個候選、沒有 args，按下去仍要寫原句的體重，不能落到問答.
		if f.profiles.Items["U1"].WeightKG != 70 || len(f.workouts.Items) != 0 || len(f.qa.asked) != 0 {
			t.Errorf("profiles=%+v workouts=%+v qa=%d, want weight 70 and 0/0", f.profiles.Items, f.workouts.Items, len(f.qa.asked))
		}
		reply := f.api.lastReply(t)
		mustNotContainAny(t, reply, askLiteral)
	})
}
