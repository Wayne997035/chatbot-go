package webhook

import (
	"chatbot-go/internal/assistant/recordedit"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

// [F1225-80] 反問之後使用者自己打字的測試；夾具重用 ai_t3e_route_test.go，期望字串照規格逐字寫.

const (
	prNotRecorded = "好，這句先不記錄"
	prOneAtATime  = "一次只能選一個，請把剛剛那句再傳一次"
	prExpired     = "這張卡片已經用過或過期了；如果剛剛那句沒記到，再傳一次就好"
	prClash       = "補充的內容我沒辦法一起算，這句先不記錄；請把要記的整句重新傳一次"
	prNoMeal      = "這句我記不成一餐，請直接傳吃了什麼，例如「午餐吃了牛肉麵」"
	prNoWorkout   = "這句我記不成運動，請直接打例如「跑步 30分鐘」"
	prMixed       = "跑步 30分鐘 身高 175 30歲"
	prMealBody    = "我體重50公斤 午餐吃了牛肉麵"
)

// prAnswer 分類器回「這句在回答剛才的反問」.
func prAnswer(name string, add bool, pick ...int) *intent.Decision {
	return &intent.Decision{
		Intent: name, Confidence: intent.ConfidenceHigh, Args: map[string]string{},
		Reply: intent.ReplyAnswer, Pick: pick, Add: add,
	}
}

// prCard 先用 card 這個判定出反問卡，再把分類器換成 next.
func prCard(t *testing.T, text string, card, next *intent.Decision) *aiT3eFix {
	t.Helper()
	f := newAiT3eFix(t, card)
	f.say(t, text)
	if st := aiT3eState(t, f.h); st == nil {
		t.Fatalf("premise: %q produced no clarify card: %s", text, f.api.lastReply(t))
	}
	f.setDecision(next)
	return f
}

// prSend 送一則訊息並要求恰一次 Reply，回傳第一則文字.
func prSend(t *testing.T, f *aiT3eFix, text string) string {
	t.Helper()
	before := len(f.api.replies)
	f.tapButton(text)
	if got := len(f.api.replies) - before; got != 1 {
		t.Fatalf("replies to %q = %d, want 1", text, got)
	}
	s, _ := lastMessage(t, f.api)["text"].(string)
	return s
}

// prAllTexts 最後一次 Reply 的全部文字.
func prAllTexts(f *aiT3eFix) string {
	msgs, _ := f.api.replies[len(f.api.replies)-1]["messages"].([]any)
	var out []string
	for _, m := range msgs {
		s, _ := m.(map[string]any)["text"].(string)
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

// prLastQuick 最後一次 Reply 的最後一則訊息的快速回覆文字.
func prLastQuick(f *aiT3eFix) []string {
	msgs, _ := f.api.replies[len(f.api.replies)-1]["messages"].([]any)
	qr, _ := msgs[len(msgs)-1].(map[string]any)["quickReply"].(map[string]any)
	items, _ := qr["items"].([]any)
	var out []string
	for _, it := range items {
		action, _ := it.(map[string]any)["action"].(map[string]any)
		s, _ := action["text"].(string)
		out = append(out, s)
	}
	return out
}

// prQuoted 走 AI 路徑的卡片文字：原句（超過 20 字截斷加「…」）加問句.
func prQuoted(sentence, question string) string {
	if rs := []rune(sentence); len(rs) > 20 {
		sentence = string(rs[:20]) + "…"
	}
	return "「" + sentence + "」" + question
}

// prUnquoted 拿掉開頭的原句引號，用來判斷後面是哪一句問句.
func prUnquoted(text string) string {
	if strings.HasPrefix(text, "「") {
		if _, rest, ok := strings.Cut(text, "」"); ok {
			return rest
		}
	}
	return text
}

func prLogs(t *testing.T) *strings.Builder {
	t.Helper()
	buf := &strings.Builder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// TestPendingReplyPicksCandidate [F1225-80] 打字回答在同一次分類就執行所選候選、回覆帶原句.
func TestPendingReplyPicksCandidate(t *testing.T) {
	t.Run("second_option_writes_with_quote", func(t *testing.T) {
		logs := prLogs(t)
		f := prCard(t, "跑步 30分鐘", aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(intent.LogWorkout, false, 2))
		got := prSend(t, f, "記第二個")
		if f.cls.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 (one per message)", f.cls.count())
		}
		h := f.cls.hints[1].Pending
		if h == nil {
			t.Fatalf("hints.Pending = nil, want the sentence, question and options")
		}
		if h.Text != "跑步 30分鐘" || h.Question != "我不太確定你的意思，要我做哪一個？" || !slices.Equal(h.Options, []string{"記成一餐", "記成運動"}) {
			t.Errorf("hints.Pending = %+v", h)
		}
		if len(f.workouts.Items) != 1 || len(f.meals.Items) != 0 {
			t.Errorf("writes: workouts=%d meals=%d, want 1/0", len(f.workouts.Items), len(f.meals.Items))
		}
		if !strings.HasPrefix(got, "「跑步 30分鐘」\n") {
			t.Errorf("reply = %q, want it to start with the quoted sentence", got)
		}
		aiT3eWantNoState(t, f)
		if strings.Contains(logs.String(), "跑步 30分鐘") {
			t.Errorf("the sentence leaked into the log: %s", logs.String())
		}
	})

	t.Run("add_merges_the_supplement", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogMeal, true)
		f := prCard(t, "午餐吃了牛肉麵", aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(intent.LogMeal, true, 1))
		prSend(t, f, "記第一個 還有一杯豆漿")
		if want := []string{"午餐吃了牛肉麵（補充：記第一個 還有一杯豆漿）"}; !slices.Equal(spy.texts, want) {
			t.Errorf("route texts = %q, want %q", spy.texts, want)
		}
	})

	t.Run("profile_uses_the_original_sentence", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.UpdateProfile, true)
		f := prCard(t, "我最近瘦到 65公斤", aiT3eLow(intent.Chitchat, intent.UpdateProfile), prAnswer(intent.UpdateProfile, true, 1))
		prSend(t, f, "更新，謝謝")
		if want := []string{"我最近瘦到 65公斤"}; !slices.Equal(spy.texts, want) {
			t.Errorf("route texts = %q, want %q", spy.texts, want)
		}
	})

	t.Run("long_answer_is_truncated", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogMeal, true)
		f := prCard(t, "午餐吃了牛肉麵", aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(intent.LogMeal, true, 1))
		prSend(t, f, strings.Repeat("豆", maxInputRunes))
		if len(spy.texts) != 1 || len([]rune(spy.texts[0])) != maxInputRunes {
			t.Errorf("route texts = %d entries, want 1 of %d runes", len(spy.texts), maxInputRunes)
		}
	})

	t.Run("just_asking_goes_to_qa", func(t *testing.T) {
		f := prCard(t, "我最近瘦到 65公斤", aiT3eLow(intent.Chitchat, intent.UpdateProfile), prAnswer(intent.AskQuestion, false, 2))
		got := prSend(t, f, "我只是問一下")
		if len(f.qa.asked) != 1 || !strings.Contains(f.qa.asked[0], "我最近瘦到 65公斤") || strings.HasPrefix(got, "「") {
			t.Errorf("qa asked=%q reply=%q, want the original sentence asked and no quote", f.qa.asked, got)
		}
		aiT3eWantNoWrites(t, f)
	})

	t.Run("old_state_without_options_is_a_new_message", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.Chitchat))
		aiT3eSetCard(t, f.h, "跑步 30分鐘", nil, intent.LogMeal, intent.LogWorkout)
		prSend(t, f, "記第二個")
		if f.cls.count() != 1 || f.cls.hints[0].Pending != nil {
			t.Errorf("calls=%d hints=%+v, want 1 call without Pending", f.cls.count(), f.cls.hints)
		}
		aiT3eWantNoWrites(t, f)
	})
}

// TestPendingReplyNewTopic [F1225-81] 新話題照一般流程；分類失敗照退路.
func TestPendingReplyNewTopic(t *testing.T) {
	t.Run("new_message_runs_the_normal_flow", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.WeatherQuery, true)
		next := &intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{}, Reply: intent.ReplyNew, Pick: []int{1}}
		f := prCard(t, "午餐吃了牛肉麵", aiT3eLow(intent.LogMeal, intent.LogWorkout), next)
		got := prSend(t, f, "明天台北天氣")
		aiT3eWantNoWrites(t, f)
		if !slices.Equal(spy.texts, []string{"明天台北天氣"}) || f.cls.count() != 2 || got != aiT3eSpyMarker {
			t.Errorf("route texts=%q calls=%d reply=%q, want the new sentence, 2 calls", spy.texts, f.cls.count(), got)
		}
		aiT3eWantNoState(t, f)
	})

	t.Run("classify_failure_uses_the_fallback", func(t *testing.T) {
		f := prCard(t, "午餐吃了牛肉麵", aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(intent.LogMeal, false, 1))
		f.cls.mu.Lock()
		f.cls.err = errors.New("boom")
		f.cls.mu.Unlock()
		got := prSend(t, f, "記第一個")
		aiT3eWantNoWrites(t, f)
		if f.cls.count() != 2 || strings.HasPrefix(got, "「") {
			t.Errorf("calls=%d reply=%q, want 2 calls and the plain fallback", f.cls.count(), got)
		}
		aiT3eWantNoState(t, f)
	})
}

// TestPendingReplyNoPick [F1225-82] 在回答但沒選任何一項.
func TestPendingReplyNoPick(t *testing.T) {
	tests := []struct {
		name, answer, intent, want string
		qa                         int
	}{
		{"someone_elses_meal", "是我弟吃的", intent.LogMeal, prNotRecorded, 0},
		{"chitchat", "哈哈好喔", intent.Chitchat, prNotRecorded, 0},
		{"none", "嗯嗯那個", intent.None, prNotRecorded, 0},
		{"read_intent_is_asked", "熱量很高嗎", intent.AskQuestion, "問答的回答", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := prCard(t, "午餐吃了牛肉麵", aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(tt.intent, false))
			got := prSend(t, f, tt.answer)
			aiT3eWantNoWrites(t, f)
			if got != tt.want || len(f.qa.asked) != tt.qa {
				t.Errorf("reply=%q qa=%d, want %q and %d", got, len(f.qa.asked), tt.want, tt.qa)
			}
			if tt.qa == 1 && !strings.Contains(f.qa.asked[0], "午餐吃了牛肉麵（補充：熱量很高嗎）") {
				t.Errorf("qa asked = %q, want the merged sentence", f.qa.asked)
			}
		})
	}

	t.Run("two_picks_that_cannot_both_run", func(t *testing.T) {
		f := prCard(t, "我最近瘦到 65公斤", aiT3eLow(intent.Chitchat, intent.UpdateProfile), prAnswer(intent.UpdateProfile, false, 1, 2))
		if got := prSend(t, f, "兩個"); got != prOneAtATime {
			t.Errorf("reply = %q, want %q", got, prOneAtATime)
		}
		aiT3eWantNoWrites(t, f)
	})
}

// TestPendingReplySomeoneElses [F1226-40] 分類器選了記錄的項目，但回答說那是別人吃的、別人做的：0 筆、當作都不要；
// 只是和別人一起、或別人煮的，照舊併進原句.
func TestPendingReplySomeoneElses(t *testing.T) {
	const meal, run = "午餐吃了牛肉麵", "我剛剛去跑步了"
	card := aiT3eLow(intent.LogMeal, intent.LogWorkout)
	for _, tt := range []struct {
		text, answer string
		next         *intent.Decision
	}{
		{meal, "是我弟吃的", prAnswer(intent.LogMeal, false, 1)},
		{meal, "是我弟吃的", prAnswer(intent.LogMeal, true, 1)},
		{meal, "是我弟弟吃的", prAnswer(intent.LogMeal, true, 1)},
		{meal, "記第一個，是我同事自己吃的", prAnswer(intent.LogMeal, true, 1)},
		{meal, "那是他喝的", prAnswer(intent.LogMeal, true, 1)},
		{meal, "不是我吃的", prAnswer(intent.LogMeal, true, 1)},
		{meal, "是我弟吃的", prAnswer(intent.LogMeal, true, 1, 2)},
		{run, "是我弟跑的", prAnswer(intent.LogWorkout, true, 2)},
		{run, "不是我跑的", prAnswer(intent.LogWorkout, true, 2)},
	} {
		t.Run(tt.answer, func(t *testing.T) {
			f := prCard(t, tt.text, card, tt.next)
			if got := prSend(t, f, tt.answer); got != prNotRecorded {
				t.Errorf("reply = %q, want %q", got, prNotRecorded)
			}
			aiT3eWantNoWrites(t, f)
			aiT3eWantNoState(t, f)
		})
	}
	for _, answer := range []string{
		"跟我弟一起吃的", "和我弟弟吃的", "跟我女朋友吃的", "媽媽煮的", "其他吃的晚點說", "老闆多送一顆蛋",
	} {
		t.Run(answer, func(t *testing.T) {
			spy := aiT3eSpy(t, intent.LogMeal, true)
			f := prCard(t, meal, card, prAnswer(intent.LogMeal, true, 1))
			prSend(t, f, answer)
			if want := []string{meal + "（補充：" + answer + "）"}; !slices.Equal(spy.texts, want) {
				t.Errorf("route texts = %q, want %q", spy.texts, want)
			}
		})
	}
}

// TestPendingReplyDayCard [F1225-83] 日期卡接得上不是純日期的打字.
func TestPendingReplyDayCard(t *testing.T) {
	card := func(t *testing.T) (*aiT3eFix, *conversation.PendingDayClarify) {
		t.Helper()
		f := prCard(t, "上週跑步 30分鐘", aiT3eHigh(intent.LogWorkout), prAnswer(intent.LogWorkout, false, 2))
		st := aiT3eState(t, f.h)
		if st.Type != conversation.TypeDayClarify || st.DayClarify == nil {
			t.Fatalf("state = %+v, want day_clarify", st)
		}
		buttons := quickReplyTexts(t, f.api)
		if !slices.Equal(st.DayClarify.Days, buttons[:len(buttons)-1]) || len(st.DayClarify.Options) != len(st.DayClarify.Days) {
			t.Fatalf("state days=%q options=%q, want the buttons %q", st.DayClarify.Days, st.DayClarify.Options, buttons)
		}
		return f, st.DayClarify
	}

	t.Run("typed_sentence_picks_a_date", func(t *testing.T) {
		f, p := card(t)
		got := prSend(t, f, "應該是第二個那天吧")
		if len(f.workouts.Items) != 1 {
			t.Fatalf("workouts = %d, want 1: %q", len(f.workouts.Items), got)
		}
		if d := f.workouts.Items[0].DoneAt.In(f.now.Location()).Format("1/2"); d != p.Days[1] {
			t.Errorf("done at %s, want %s", d, p.Days[1])
		}
		if !strings.HasPrefix(got, "「上週跑步 30分鐘」\n") || f.cls.count() != 2 {
			t.Errorf("reply=%q calls=%d, want the quote and 2 calls", got, f.cls.count())
		}
	})

	t.Run("oldest_date_after_midnight", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = time.Date(2026, 12, 14, 23, 59, 0, 0, nutrition.Taipei)
		f.say(t, "上上週三跑步 30分鐘")
		n := slices.Index(aiT3eState(t, f.h).DayClarify.Days, "11/30") + 1
		if n == 0 {
			t.Fatalf("premise: the card must offer 11/30: %q", aiT3eState(t, f.h).DayClarify.Days)
		}
		f.setDecision(prAnswer(intent.LogWorkout, false, n))
		f.now = time.Date(2026, 12, 15, 0, 1, 0, 0, nutrition.Taipei)
		if got := prSend(t, f, "最早那天"); got != dayTooOldMessage {
			t.Errorf("reply = %q, want %q", got, dayTooOldMessage)
		}
		aiT3eWantNoWrites(t, f)
	})

	t.Run("two_dates", func(t *testing.T) {
		f, _ := card(t)
		f.setDecision(prAnswer(intent.LogWorkout, false, 1, 2))
		if got := prSend(t, f, "前兩個都是"); got != prOneAtATime {
			t.Errorf("reply = %q, want %q", got, prOneAtATime)
		}
		aiT3eWantNoWrites(t, f)
	})
}

// TestPendingReplySupplementClash [F1226-40] 打字回答帶了不同的數值、還沒到的或別天的事：0 筆，請使用者整句重傳.
func TestPendingReplySupplementClash(t *testing.T) {
	runCard, bodyCard := aiT3eLow(intent.LogMeal, intent.LogWorkout), aiT3eLow(intent.Chitchat, intent.UpdateProfile)
	workout, meal := aiT3eHigh(intent.LogWorkout), aiT3eHigh(intent.LogMeal)
	for _, tt := range []struct {
		name, text   string
		card, answer *intent.Decision
		reply        string
	}{
		{"corrected_minutes", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，不過是40分鐘才對"},
		{"correction_not_flagged_as_added", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, false, 2), "記運動，40分鐘"},
		{"day_card_corrected_minutes", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，不過是跑了45分鐘"},
		{"old_value_then_new", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，不是30分鐘是45分鐘"},
		{"new_value_without_unit", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，是45才對"},
		{"new_value_in_words", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，其實只跑了二十"},
		{"other_activity", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，不過我是騎車不是跑步"},
		{"plan_without_amount", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，明天還要跑步"},
		{"meal_plan", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, true, 1), "記第一個，明天要吃牛排"},
		{"day_card_old_value_then_new", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，不是30分鐘是45分鐘"},
		{"day_card_corrected_day", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，不對，是昨天跑的"},
		{"day_card_other_day_same_kind", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，昨天也跑了1小時"},
		{"day_card_sets_plan", "上週深蹲 5組10下", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，明天再做8組"},
		{"day_card_other_day_not_flagged", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, false, 2), "第二個，是昨天跑的"},
		{"mixed_card_corrected_day", prMixed, workout, prAnswer(intent.LogWorkout, true, 1), "第一個，是昨天跑的"},
		{"mixed_card_old_value_then_new", prMixed, workout, prAnswer(intent.LogWorkout, true, 1), "第一個，不是30分鐘是45分鐘"},
		{"one_digit", "跑步 8公里", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，打錯了是3"},
		{"other_unit", "跑步 8公里", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，是8分鐘不是公里"},
		{"unknown_unit", "跑步 8公里", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，是8英里"},
		{"same_number_other_unit", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，是30公里"},
		{"same_number_seconds", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，是30秒"},
		{"body_number_in_words", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, true, 1), "更新，不對，是一百二"},
		{"height_in_words", "我身高 175公分", bodyCard, prAnswer(intent.UpdateProfile, true, 1), "更新，身高不對，是一百七"},
		{"body_one_digit", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, true, 1), "更新，打錯了是6"},
		{"other_activity_not_flagged", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, false, 2), "記運動，是騎車"},
		{"ran_one_digit", "跑步 8公里", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，跑了2"},
		{"did_one_digit", "跑步 8公里", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，做了2"},
		{"ran_two_in_words", "跑步 8公里", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，就跑了兩"},
		{"day_card_one_digit", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，跑了2"},
		{"half_marathon", "跑了全馬", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，不對是半馬"},
		{"meal_day_card_not_that_day", "上週晚餐吃了牛肉麵", meal, prAnswer(intent.LogMeal, true, 2), "第二個，不是那天"},
		{"meal_day_card_wrong_day", "上週晚餐吃了牛肉麵", meal, prAnswer(intent.LogMeal, true, 2), "第二個，日期不對"},
		{"other_amount_negated", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, false, 2), "記運動，不是40分鐘是30分鐘"},
		{"did_not_reach_the_amount", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，沒跑到40分鐘"},
		{"under_the_amount", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，未滿40分鐘"},
		{"nearly_the_amount", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，差一點40分鐘"},
		{"asked_not_to_record_the_amount", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，別記40分鐘"},
		{"refused_with_a_symbol", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, false, 1), "更新❌"},
		{"workout_refused_with_a_symbol", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動40分鐘❌"},
		{"meal_refused_with_a_symbol", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, false, 1), "記第一個❌"},
		{"meal_told_not_to_record", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, false, 1), "記第一個，別記"},
		{"meal_picked_then_declined", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, false, 1), "記第一個，不要"},
		{"meal_asked_back", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, false, 1), "記第一個？"},
		{"workout_amount_canceled", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，取消40分鐘"},
		{"workout_told_not_to_record_yet", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，先別幫我記40分鐘"},
		{"meal_next_week_mentioned", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, false, 1), "記第一個，下週還要去吃牛排"},
		{"meal_other_day_other_food", "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, true, 1), "記第一個，昨天也吃了牛排"},
		{"body_not_right", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, true, 1), "更新，不對"},
		{"body_other_number_not_flagged", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, false, 1), "更新，不對是一百二"},
		{"body_not_right_not_flagged", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, false, 1), "更新，不對"},
		{"body_someone_else_not_flagged", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, false, 1), "更新，那是我朋友的"},
		{"did_not_run_not_flagged", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, false, 2), "記運動，沒跑啦"},
		{"about_to_run_not_flagged", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, false, 2), "記運動，我才要跑"},
		{"amount_only_the_value_pattern_sees", "游泳 20趟", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，40分鐘"},
		{"only_a_little", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2), "第二個，只跑了一下"},
		{"day_card_not_right_not_flagged", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, false, 2), "第二個，不對"},
		{"mixed_card_not_right_not_flagged", prMixed, workout, prAnswer(intent.LogWorkout, false, 1), "第一個，不對"},
		{"plan_not_flagged", "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, false, 2), "記運動，明天才要跑"},
		{"other_activity_without_amount", "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2), "記運動，是騎車 40分鐘"},
		{"day_card_two_days", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，不是上週二是上週三"},
		{"day_card_two_dates", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，不是12/1是11/30"},
		{"day_card_weekday", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，是禮拜天跑的"},
		{"day_card_week_before", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，是上上週"},
		{"day_card_last_month", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，是上個月"},
		{"meal_day_card_last_month", "上週晚餐吃了牛肉麵", meal, prAnswer(intent.LogMeal, true, 2), "第二個，是上個月"},
		{"day_card_plan", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，明天再跑1小時"},
		{"day_card_plan_other_amount", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個那天，明天還要跑10公里"},
		{"day_card_other_day_other_amount", "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2), "第二個，昨天也騎了5公里"},
		{"meal_day_card_plan", "上週晚餐吃了牛肉麵", meal, prAnswer(intent.LogMeal, true, 2), "第二個，明天要吃牛排"},
		{"meal_day_card_other_day", "上週晚餐吃了牛肉麵", meal, prAnswer(intent.LogMeal, true, 2), "第二個，昨天也吃了牛排"},
		{"corrected_weight", "我最近瘦到 65公斤", bodyCard, prAnswer(intent.UpdateProfile, true, 1), "更新，不對是66公斤"},
		{"mixed_card_minutes", prMixed, workout, prAnswer(intent.LogWorkout, true, 1), "第一個，不過是40分鐘"},
		{"mixed_card_height", prMixed, workout, prAnswer(intent.UpdateProfile, true, 2), "第二個，身高是176"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := prCard(t, tt.text, tt.card, tt.answer)
			if got := prSend(t, f, tt.reply); got != prClash {
				t.Errorf("reply = %q, want %q", got, prClash)
			}
			aiT3eWantNoWrites(t, f)
			aiT3eWantNoState(t, f)
		})
	}

	t.Run("both_options", func(t *testing.T) {
		f := prCard(t, prMealBody, aiT3eLow(intent.LogMeal, intent.UpdateProfile), prAnswer(intent.LogMeal, true, 1, 2))
		if got := prSend(t, f, "兩個都記，體重是51公斤"); got != prClash {
			t.Errorf("reply = %q, want %q", got, prClash)
		}
		aiT3eWantNoWrites(t, f)
	})

	t.Run("only_a_choice_is_recorded_even_when_flagged_as_added", func(t *testing.T) {
		for _, answer := range []string{"第二個", "2", "選2", "記運動 2", "第二個，謝謝", "第二個，幫我記一下", "就第二個那一個"} {
			f := prCard(t, "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2))
			prSend(t, f, answer)
			if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 30 {
				t.Errorf("%q: workouts = %+v, want one of 30 minutes", answer, f.workouts.Items)
			}
		}
		for _, answer := range []string{"第二個，就那天", "第二個，上週二那天", "第二個日期"} {
			f := prCard(t, "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, true, 2))
			prSend(t, f, answer)
			if len(f.workouts.Items) != 1 {
				t.Errorf("%q: workouts = %d, want 1", answer, len(f.workouts.Items))
			}
		}
	})

	t.Run("missing_amount_is_merged", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogWorkout, true)
		f := prCard(t, "我剛剛去跑步了", runCard, prAnswer(intent.LogWorkout, true, 2))
		prSend(t, f, "記運動，40分鐘")
		if want := []string{"我剛剛去跑步了（補充：記運動，40分鐘）"}; !slices.Equal(spy.texts, want) {
			t.Errorf("route texts = %q, want %q", spy.texts, want)
		}
	})

	t.Run("both_options_merge_what_was_not_flagged", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogMeal, true)
		f := prCard(t, "午餐吃了牛肉麵然後去跑步", runCard, prAnswer(intent.LogMeal, false, 1, 2))
		prSend(t, f, "兩個都記，還有一杯豆漿")
		if want := "午餐吃了牛肉麵然後去跑步（補充：兩個都記，還有一杯豆漿）"; !slices.Contains(spy.texts, want) {
			t.Errorf("route texts = %q, want one %q", spy.texts, want)
		}
	})

	t.Run("anything_else_said_about_a_meal_is_merged_even_when_not_flagged", func(t *testing.T) {
		for original, answer := range map[string]string{
			"午餐吃了2碗飯": "記第一個，還有3顆水餃", "午餐吃了牛肉麵": "記第一個，沒吃完啦",
			"午餐吃了雞排飯": "記第一個，不加辣", "午餐吃了米粉湯": "記第一個，不要香菜",
		} {
			spy := aiT3eSpy(t, intent.LogMeal, true)
			f := prCard(t, original, runCard, prAnswer(intent.LogMeal, false, 1))
			prSend(t, f, answer)
			if want := []string{original + "（補充：" + answer + "）"}; !slices.Equal(spy.texts, want) {
				t.Errorf("route texts = %q, want %q", spy.texts, want)
			}
		}
	})

	t.Run("other_day_on_the_generic_card_is_merged", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogWorkout, true)
		f := prCard(t, "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, true, 2))
		prSend(t, f, "記運動，是昨天跑的")
		if want := []string{"跑步 30分鐘（補充：記運動，是昨天跑的）"}; !slices.Equal(spy.texts, want) {
			t.Errorf("route texts = %q, want %q", spy.texts, want)
		}
	})

	t.Run("day_card_repeats_the_picked_day", func(t *testing.T) {
		f := prCard(t, "上週跑步 30分鐘", workout, prAnswer(intent.LogWorkout, false, 2))
		day := aiT3eState(t, f.h).DayClarify.Days[1]
		prSend(t, f, "第二個，"+day+"那天")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DoneAt.In(f.now.Location()).Format("1/2") != day {
			t.Errorf("workouts = %+v, want one on %s", f.workouts.Items, day)
		}
	})

	t.Run("only_the_day_is_corrected", func(t *testing.T) {
		for _, add := range []bool{true, false} { // 分類器漏標補充也要記在昨天
			f := prCard(t, "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, add, 2))
			prSend(t, f, "記運動，是昨天跑的")
			if len(f.workouts.Items) != 1 || f.workouts.Items[0].DoneAt.In(f.now.Location()).Format("1/2") != f.now.AddDate(0, 0, -1).Format("1/2") {
				t.Errorf("add=%v: workouts = %+v, want one yesterday", add, f.workouts.Items)
			}
		}
		spy := aiT3eSpy(t, intent.LogMeal, true)
		f := prCard(t, "午餐吃了牛肉麵", runCard, prAnswer(intent.LogMeal, false, 1))
		prSend(t, f, "記第一個，是昨天的")
		if want := []string{"午餐吃了牛肉麵（補充：記第一個，是昨天的）"}; !slices.Equal(spy.texts, want) {
			t.Errorf("route texts = %q, want %q", spy.texts, want)
		}
	})

	t.Run("both_options_apart", func(t *testing.T) {
		f := prCard(t, prMealBody, aiT3eLow(intent.LogMeal, intent.UpdateProfile), prAnswer(intent.LogMeal, false, 1, 2))
		if got := prSend(t, f, "兩個分開記"); got == prClash || f.profiles.Items["U1"].WeightKG != 50 {
			t.Errorf("reply = %q profile = %+v, want both recorded", got, f.profiles.Items["U1"])
		}
	})

	t.Run("same_amount_repeated_is_recorded", func(t *testing.T) {
		f := prCard(t, "跑步 30分鐘", runCard, prAnswer(intent.LogWorkout, false, 2))
		prSend(t, f, "記運動，就是那30分鐘")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 30 {
			t.Errorf("workouts = %+v, want one of 30 minutes", f.workouts.Items)
		}
	})
}

// TestPendingReplyMixedCard [F1225-84] 混合卡只在 AI 路徑存狀態.
func TestPendingReplyMixedCard(t *testing.T) {
	card := func(t *testing.T, next *intent.Decision) *aiT3eFix {
		t.Helper()
		f := prCard(t, prMixed, aiT3eHigh(intent.LogWorkout), next)
		p := aiT3eState(t, f.h).IntentClarify
		if p == nil || p.Kind != "mixed" || !slices.Equal(p.Options, []string{"記成運動", "更新身體資料"}) || len(p.ButtonTexts) != 2 {
			t.Fatalf("state = %+v, want a mixed card with two options", p)
		}
		return f
	}

	t.Run("erasure_blocks_state", func(t *testing.T) {
		fake := newHookRedis()
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.h.convManager = conversation.NewManager(fake.client(t))
		markErased(t, f.h.erased, context.Background(), "U1")
		f.h.handleTextMessage(sentMinuteAgo(), "U1", prMixed, "tok")
		if got := f.api.lastReply(t); !strings.Contains(replyTextOf(t, got), erasedMessage) {
			t.Errorf("reply = %s, want erasedMessage", got)
		}
		if n := fake.convSets(); n != 0 {
			t.Errorf("SET conv:* count = %d, want 0", n)
		}
	})

	t.Run("second_option", func(t *testing.T) {
		f := card(t, prAnswer(intent.UpdateProfile, true, 2))
		got := prSend(t, f, "第二個")
		if len(f.workouts.Items) != 0 || f.profiles.Items["U1"].HeightCM != 175 {
			t.Errorf("workouts=%d profile=%+v, want only the profile", len(f.workouts.Items), f.profiles.Items["U1"])
		}
		if !strings.HasPrefix(got, "「"+prMixed+"」\n") || f.cls.count() != 2 {
			t.Errorf("reply=%q calls=%d", got, f.cls.count())
		}
	})

	t.Run("first_option", func(t *testing.T) {
		f := card(t, prAnswer(intent.LogWorkout, false, 1))
		prSend(t, f, "第一個")
		if len(f.workouts.Items) != 1 || len(f.profiles.Items) != 0 {
			t.Errorf("writes: workouts=%d profiles=%d, want 1/0", len(f.workouts.Items), len(f.profiles.Items))
		}
	})

	t.Run("button_text_is_still_a_new_message", func(t *testing.T) {
		f := card(t, aiT3eHigh(intent.LogWorkout))
		button := aiT3eState(t, f.h).IntentClarify.ButtonTexts[0]
		got := prSend(t, f, button)
		if f.cls.count() != 2 || f.cls.hints[1].Pending != nil || len(f.workouts.Items) != 1 || strings.HasPrefix(got, "「") {
			t.Errorf("calls=%d workouts=%d reply=%q, want the button handled as before", f.cls.count(), len(f.workouts.Items), got)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		f := card(t, aiT3eHigh(intent.Chitchat))
		if got := prSend(t, f, "取消"); got != "已取消" {
			t.Errorf("reply = %q, want 已取消", got)
		}
		aiT3eWantNoWrites(t, f)
	})

	t.Run("fallback_path_keeps_no_state", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.cls.err = errors.New("boom")
		f.say(t, prMixed)
		if got := quickReplyTexts(t, f.api); len(got) != 3 {
			t.Fatalf("premise: mixed card buttons = %q", got)
		}
		aiT3eWantNoState(t, f)
	})
}

// prEditFix 兩筆餐點、規劃器回兩個候選、分類器先判 edit_record.
func prEditFix(t *testing.T) (*editFixture, *aiT2Classifier, []string) {
	t.Helper()
	f := newEditFixture(t)
	a := f.seedMeal(t, "U1", "蛋餅", 300, f.now)
	b := f.seedMeal(t, "U1", "滷肉飯", 500, f.now)
	ids := []string{a.ID, b.ID}
	f.planner.fn = func(context.Context, string, string) (*recordedit.Outcome, error) {
		return &recordedit.Outcome{
			Kind: recordedit.OutcomeClarify, RecordKind: recordedit.KindMeal,
			Plan:       &recordedit.Plan{Op: recordedit.OpDeleteMeal},
			Candidates: []recordedit.Candidate{{RecordID: ids[0], Label: "蛋餅"}, {RecordID: ids[1], Label: "滷肉飯"}},
		}, nil
	}
	cls := &aiT2Classifier{res: *aiT3eHigh(intent.EditRecord)}
	f.h.WithIntent(cls)
	f.sayAs(t, "U1", "把那餐刪掉")
	cls.res = *prAnswer(intent.EditRecord, false, 2)
	return f, cls, ids
}

// TestPendingReplyEditCandidates [F1225-85] 打字選改紀錄候選，仍要按確認.
func TestPendingReplyEditCandidates(t *testing.T) {
	text := func(f *editFixture) string {
		t.Helper()
		s, _ := lastMessage(t, f.api)["text"].(string)
		return s
	}
	wantNoState := func(f *editFixture) {
		t.Helper()
		if st := aiT3eState(t, f.h); st != nil {
			t.Errorf("state = %+v, want none", st)
		}
	}

	t.Run("second_candidate_gets_a_confirm_card", func(t *testing.T) {
		f, cls, ids := prEditFix(t)
		before := len(f.api.replies)
		f.sayAs(t, "U1", "第二個")
		p, err := f.store.PeekPending(context.Background(), "U1", f.now)
		if err != nil {
			t.Fatal(err)
		}
		if p.Proposal == nil || p.Proposal.RecordID != ids[1] {
			t.Errorf("pending = %+v, want a proposal for %s", p, ids[1])
		}
		if len(f.api.replies)-before != 1 || f.planner.calls.Load() != 1 || len(f.meals.Items) != 2 || cls.count() != 2 {
			t.Errorf("replies=%d planner=%d meals=%d calls=%d, want 1/1/2/2", len(f.api.replies)-before, f.planner.calls.Load(), len(f.meals.Items), cls.count())
		}
		if strings.HasPrefix(text(f), "「") {
			t.Errorf("confirm card must not be quoted: %q", text(f))
		}
		wantNoState(f)
	})

	t.Run("expired_store", func(t *testing.T) {
		f, _, _ := prEditFix(t)
		f.setNow(f.now.Add(recordedit.PendingTTL * 2))
		f.sayAs(t, "U1", "第二個")
		if text(f) != editExpiredMessage {
			t.Errorf("reply = %q, want %q", text(f), editExpiredMessage)
		}
	})

	// 說了不要之後，那張卡的按鈕不能再叫出確認卡.
	for answer, want := range map[string]string{"都不是啦": editCancelledMessage, "不用了": clarifyCancelled} {
		t.Run("declined_"+answer, func(t *testing.T) {
			f, cls, _ := prEditFix(t)
			data, _ := f.quickReplies(t)[0]["data"].(string)
			cls.res = *prAnswer(intent.EditRecord, false)
			f.sayAs(t, "U1", answer)
			if text(f) != want {
				t.Errorf("reply = %q, want %q", text(f), want)
			}
			f.tapReply(t, "U1", data)
			if text(f) != editExpiredMessage {
				t.Errorf("tap after declining = %q, want %q", text(f), editExpiredMessage)
			}
		})
	}

	t.Run("two_picks", func(t *testing.T) {
		f, cls, _ := prEditFix(t)
		cls.res = *prAnswer(intent.EditRecord, false, 1, 2)
		f.sayAs(t, "U1", "兩個都要")
		if text(f) != prOneAtATime || len(f.meals.Items) != 2 {
			t.Errorf("reply=%q meals=%d", text(f), len(f.meals.Items))
		}
	})

	t.Run("button_clears_the_state", func(t *testing.T) {
		f, _, _ := prEditFix(t)
		data, _ := f.quickReplies(t)[0]["data"].(string)
		if st := aiT3eState(t, f.h); st == nil {
			t.Fatal("premise: the candidate card saved no state")
		}
		f.tapReply(t, "U1", data)
		wantNoState(f)
	})

	t.Run("typed_cancel_still_cancels", func(t *testing.T) {
		f, cls, _ := prEditFix(t)
		f.sayAs(t, "U1", "取消")
		if text(f) != editCancelledMessage || cls.count() != 1 {
			t.Errorf("reply=%q calls=%d, want the existing typed cancel", text(f), cls.count())
		}
		wantNoState(f)
	})
}

// TestRecordBoth [F1225-86] 兩個都記：一次回覆、兩筆都寫.
func TestRecordBoth(t *testing.T) {
	mealBody := func(t *testing.T, next *intent.Decision) *aiT3eFix {
		t.Helper()
		f := prCard(t, prMealBody, aiT3eLow(intent.LogMeal, intent.UpdateProfile), next)
		if got, want := quickReplyTexts(t, f.api), []string{"記成一餐", "更新身體資料", "兩個都記", "取消"}; !slices.Equal(got, want) {
			t.Fatalf("buttons = %q, want %q", got, want)
		}
		return f
	}
	wantBoth := func(t *testing.T, f *aiT3eFix) {
		t.Helper()
		if len(f.meals.Items) != 1 || f.profiles.Items["U1"].WeightKG != 50 {
			t.Errorf("meals=%d profile=%+v, want 1 meal and weight 50", len(f.meals.Items), f.profiles.Items["U1"])
		}
		if all := prAllTexts(f); strings.Contains(all, "身體資料沒有更新") {
			t.Errorf("reply must not carry the not-updated note: %q", all)
		}
		if got := prLastQuick(f); !slices.Contains(got, "取消這筆") {
			t.Errorf("last quick replies = %q, want 取消這筆", got)
		}
	}

	t.Run("button", func(t *testing.T) {
		f := mealBody(t, aiT3eHigh(intent.Chitchat))
		got := prSend(t, f, "兩個都記")
		wantBoth(t, f)
		if f.cls.count() != 1 || strings.HasPrefix(got, "「") {
			t.Errorf("calls=%d reply=%q, want no AI call and no quote", f.cls.count(), got)
		}
	})

	t.Run("typed", func(t *testing.T) {
		f := mealBody(t, prAnswer(intent.LogMeal, false, 1, 2))
		got := prSend(t, f, "兩個都要")
		wantBoth(t, f)
		if !strings.HasPrefix(got, "「"+prMealBody+"」\n") {
			t.Errorf("reply = %q, want the quote", got)
		}
	})

	t.Run("mixed_card_typed_both", func(t *testing.T) {
		f := prCard(t, prMixed, aiT3eHigh(intent.LogWorkout), prAnswer(intent.LogWorkout, false, 1, 2))
		prSend(t, f, "兩個都要")
		if len(f.workouts.Items) != 1 || f.profiles.Items["U1"].HeightCM != 175 {
			t.Errorf("workouts=%d profile=%+v, want both written once", len(f.workouts.Items), f.profiles.Items["U1"])
		}
	})

	t.Run("meal_and_workout_keeps_the_meal_buttons", func(t *testing.T) {
		f := prCard(t, "跑步 30分鐘 便當", aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(intent.LogMeal, false, 1, 2))
		prSend(t, f, "兩個都要")
		if len(f.meals.Items) != 1 || len(f.workouts.Items) != 1 {
			t.Errorf("meals=%d workouts=%d, want 1/1: %q", len(f.meals.Items), len(f.workouts.Items), prAllTexts(f))
		}
		if got := prLastQuick(f); !slices.Contains(got, "取消這筆") {
			t.Errorf("last quick replies = %q, want 取消這筆", got)
		}
	})

	t.Run("one_part_declines", func(t *testing.T) {
		f := prCard(t, prMealBody, aiT3eLow(intent.LogMeal, intent.UpdateProfile), prAnswer(intent.LogMeal, false, 1, 2))
		f.h.mealRepo = nil
		prSend(t, f, "兩個都要")
		if f.profiles.Items["U1"].WeightKG != 50 || !strings.Contains(prAllTexts(f), prNoMeal) {
			t.Errorf("profile=%+v reply=%q, want the profile written and the fixed meal sentence", f.profiles.Items["U1"], prAllTexts(f))
		}
	})
}

// TestClarifyCardOmitsEmptyButtons [F1225-87] 缺內容的按鈕不上卡.
func TestClarifyCardOmitsEmptyButtons(t *testing.T) {
	withArgs := func(d *intent.Decision, k, v string) *intent.Decision {
		d.Args = map[string]string{k: v}
		return d
	}
	tests := []struct {
		name string
		card *intent.Decision
		want []string
	}{
		{"add_without_food", aiT3eLow(intent.LogMeal, intent.AddToMeal), []string{"記成一餐", "只是問問", "取消"}},
		{"portion_without_value", aiT3eLow(intent.LogMeal, intent.AdjustPortion), []string{"記成一餐", "只是問問", "取消"}},
		{"alt_never_has_args", withArgs(aiT3eLow(intent.LogMeal, intent.AddToMeal), "food", "蛋"), []string{"記成一餐", "只是問問", "取消"}},
		{"add_with_food", withArgs(aiT3eLow(intent.AddToMeal, intent.LogMeal), "food", "蛋"), []string{"加進上一餐", "記成一餐", "取消"}},
		{"portion_with_value", withArgs(aiT3eLow(intent.AdjustPortion, intent.LogMeal), "portion", "half"), []string{"調整份量", "記成一餐", "取消"}},
		{"add_first_but_no_food", aiT3eLow(intent.AddToMeal, intent.LogMeal), []string{"記成一餐", "只是問問", "取消"}},
		{"portion_first_but_no_value", aiT3eLow(intent.AdjustPortion, intent.LogMeal), []string{"記成一餐", "只是問問", "取消"}},
		{"nothing_left", aiT3eLow(intent.AdjustPortion, intent.AddToMeal), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAiT3eFix(t, tt.card)
			f.say(t, "那個再一份")
			if got := quickReplyTexts(t, f.api); tt.want != nil && !slices.Equal(got, tt.want) {
				t.Errorf("buttons = %q, want %q", got, tt.want)
			}
			if tt.want == nil && (len(f.qa.asked) != 1 || aiT3eState(t, f.h) != nil) {
				t.Errorf("qa=%d, want the question answered without a card", len(f.qa.asked))
			}
		})
	}
}

// TestClarifyTapNeverChats [F1225-88] 寫入按鈕做不到回固定句.
func TestClarifyTapNeverChats(t *testing.T) {
	tests := []struct {
		name, text, cand, tap, want string
		setup                       func(f *aiT3eFix)
	}{
		{"wish_as_workout", "想跑步30分鐘", intent.LogWorkout, "記成運動", prNoWorkout, nil},
		{"meal_disabled", "午餐吃了牛肉麵", intent.LogMeal, "記成一餐", prNoMeal, func(f *aiT3eFix) { f.h.mealRepo = nil }},
		{"edit_disabled", "那個不對", intent.EditRecord, "修改紀錄", editInvalidMessage, nil},
		{"add_without_food", "再一份", intent.AddToMeal, "加進上一餐", editUnavailableMessage, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAiT3eFix(t, aiT3eHigh(intent.Chitchat))
			if tt.setup != nil {
				tt.setup(f)
			}
			aiT3eSetCard(t, f.h, tt.text, nil, tt.cand)
			got := prSend(t, f, tt.tap)
			if got != tt.want || len(f.qa.asked) != 0 || f.cls.count() != 0 {
				t.Errorf("reply=%q qa=%d calls=%d, want %q without chat", got, len(f.qa.asked), f.cls.count(), tt.want)
			}
			aiT3eWantNoWrites(t, f)
		})
	}

	t.Run("day_card_button", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.Chitchat))
		f.h.mealRepo = nil
		st := &conversation.State{Type: conversation.TypeDayClarify, DayClarify: &conversation.PendingDayClarify{Text: "上週吃了牛肉麵", Intent: intent.LogMeal}}
		if err := f.h.convManager.Set(context.Background(), "U1", st); err != nil {
			t.Fatal(err)
		}
		if got := prSend(t, f, "12/1"); got != prNoMeal || len(f.qa.asked) != 0 {
			t.Errorf("reply=%q qa=%d, want %q without chat", got, len(f.qa.asked), prNoMeal)
		}
	})
}

// TestExpiredCardLabel [F1225-89] 過期的卡片標籤回固定句.
func TestExpiredCardLabel(t *testing.T) {
	labels := []string{"記成一餐", "記成運動", "更新身體資料", "修改紀錄", "調整份量", "加進上一餐", "兩個都記", "只是問問"}
	for _, label := range labels {
		t.Run(label, func(t *testing.T) {
			if isFixedCommand(label) {
				t.Fatalf("%q must not be a fixed command", label)
			}
			f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
			if got := prSend(t, f, label); got != prExpired || f.cls.count() != 0 {
				t.Errorf("reply=%q calls=%d, want the expired sentence and no AI", got, f.cls.count())
			}
			aiT3eWantNoWrites(t, f)
		})
	}

	t.Run("ai_not_configured", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
		f.h.WithIntent(nil)
		if got := prSend(t, f, "記成一餐"); got == prExpired {
			t.Errorf("reply = %q, want the unchanged behavior", got)
		}
	})
}

// TestCardsQuoteTheSentence [F1225-90] 卡片問句前引用原句，原句不進 log.
func TestCardsQuoteTheSentence(t *testing.T) {
	const long = "零一二三四五六七八九十甲乙丙丁戊己庚辛壬癸"
	wantQuoted := func(t *testing.T, got, sentence, question string) {
		t.Helper()
		rs := []rune(sentence)
		quote := sentence
		if len(rs) > 20 {
			quote = string(rs[:20]) + "…"
		}
		if !strings.HasPrefix(got, "「"+quote+"」"+question) {
			t.Errorf("card = %q, want it to start with %q", got, "「"+quote+"」"+question)
		}
	}
	tests := []struct {
		name, text, question string
		card                 *intent.Decision
	}{
		{"generic", long + "尾巴", "我不太確定你的意思，要我做哪一個？", aiT3eLow(intent.LogMeal, intent.LogWorkout)},
		{"day", "上週跑步 30分鐘 " + long, "是哪一天？", aiT3eHigh(intent.LogWorkout)},
		{"mixed", "跑步 30分鐘 身高 175 30歲 " + long, "這句同時有運動和身體資料", aiT3eHigh(intent.LogWorkout)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := prLogs(t)
			f := newAiT3eFix(t, tt.card)
			got := prSend(t, f, tt.text)
			wantQuoted(t, got, tt.text, tt.question)
			if strings.Contains(logs.String(), long) {
				t.Errorf("the sentence leaked into the log: %s", logs.String())
			}
		})
	}

	t.Run("edit_candidates", func(t *testing.T) {
		f, _, _ := prEditFix(t)
		s, _ := lastMessage(t, f.api)["text"].(string)
		wantQuoted(t, s, "把那餐刪掉", "要改哪一筆？")
	})

	t.Run("day_card_on_the_fallback_path", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.cls.err = errors.New("boom")
		if got := prSend(t, f, "上週跑步 30分鐘"); got != "是哪一天？" {
			t.Errorf("card = %q, want the unchanged question", got)
		}
	})
}

// TestQuoteFirst [F1225-80] 引號只加一次；第一則不是文字就插一則，總數不超過一次回覆的上限.
func TestQuoteFirst(t *testing.T) {
	const q = "「跑步30分鐘」"
	first := func(msgs []any) string {
		m, _ := msgs[0].(models.TextMessage)
		return m.Text
	}
	if got := first(quoteFirst([]any{models.NewText("已記錄")}, q)); got != q+"\n已記錄" {
		t.Errorf("plain = %q", got)
	}
	if got := first(quoteFirst([]any{models.NewText(q + "\n幾分鐘？")}, q)); got != q+"\n幾分鐘？" {
		t.Errorf("already quoted = %q, want it unchanged", got)
	}
	full := make([]any, alsoAskMaxMessages)
	if got := quoteFirst(full, q); len(got) != alsoAskMaxMessages || first(got) != q {
		t.Errorf("non-text first: len=%d first=%q", len(got), first(got))
	}
}
