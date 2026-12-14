package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// [F1214-19] 「是哪一天？」反問卡的測試；夾具同 ai_t3e_clarify_test.go，今天釘 2026-12-14（週一）12:00 台北.

const dayClarifyWorkoutText = "上週跑步 30分鐘"

func newDayClarifyFix(t *testing.T) *aiT3eFix {
	t.Helper()
	f := newAiT3eFix(t, aiT3eHigh(intent.AskQuestion))
	f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
	return f
}

// dayClarifyAsk 直接出卡（呼叫端接線在運動/飲食單）.
func dayClarifyAsk(f *aiT3eFix, text string) bool {
	return f.h.askDayClarify(context.Background(), &textMessage{userID: "U1", text: text, replyToken: "tok"}, intent.LogWorkout)
}

func dayClarifyWantNoState(t *testing.T, f *aiT3eFix) {
	t.Helper()
	if st := aiT3eState(t, f.h); st != nil {
		t.Errorf("state = %+v, want none", st)
	}
}

func TestDayClarifyCardWeek(t *testing.T) {
	f := newDayClarifyFix(t)
	if !dayClarifyAsk(f, dayClarifyWorkoutText) {
		t.Fatal("askDayClarify = false, want true (message handled)")
	}
	if text, _ := lastMessage(t, f.api)["text"].(string); text != "是哪一天？" {
		t.Errorf("card text = %q, want 是哪一天？", text)
	}
	wantLabels := []string{"12/7(一)", "12/8(二)", "12/9(三)", "12/10(四)", "12/11(五)", "12/12(六)", "12/13(日)", "取消"}
	if got := quickReplyLabels(t, f.api); !slices.Equal(got, wantLabels) {
		t.Errorf("labels = %v, want %v", got, wantLabels)
	}
	wantTexts := []string{"12/7", "12/8", "12/9", "12/10", "12/11", "12/12", "12/13", "取消"}
	if got := quickReplyTexts(t, f.api); !slices.Equal(got, wantTexts) {
		t.Errorf("texts = %v, want %v", got, wantTexts)
	}
	st := aiT3eState(t, f.h)
	if st == nil || st.Type != conversation.TypeDayClarify || st.DayClarify == nil ||
		st.DayClarify.Text != dayClarifyWorkoutText || st.DayClarify.Intent != intent.LogWorkout {
		t.Errorf("state = %+v, want day_clarify with the original text and log_workout", st)
	}
	aiT3eWantNoWrites(t, f)
}

func TestDayClarifyCardCapsAt13(t *testing.T) {
	f := newDayClarifyFix(t)
	dayClarifyAsk(f, "前幾天跑步 30分鐘")
	labels := quickReplyLabels(t, f.api)
	if len(labels) != 13 {
		t.Fatalf("buttons = %d (%v), want 13 (12 dates + cancel)", len(labels), labels)
	}
	texts := quickReplyTexts(t, f.api)
	if texts[0] != "12/13" || texts[11] != "12/2" || texts[12] != "取消" {
		t.Errorf("texts = %v, want 12/13 first, 12/2 last date, 取消 last", texts)
	}
	for _, bad := range []string{"12/14", "12/1"} {
		if slices.Contains(texts, bad) {
			t.Errorf("texts = %v, must not contain %s", texts, bad)
		}
	}
}

func TestDayClarifyCardBareWeekday(t *testing.T) {
	f := newDayClarifyFix(t)
	dayClarifyAsk(f, "週一跑步 30分鐘")
	want := []string{"12/14(一)", "12/7(一)", "11/30(一)", "取消"}
	if got := quickReplyLabels(t, f.api); !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}

func TestDayClarifyTooOldWhenNoCandidate(t *testing.T) {
	f := newDayClarifyFix(t)
	dayClarifyAsk(f, "11/20 跑步 30分鐘")
	if text, _ := lastMessage(t, f.api)["text"].(string); text != dayTooOldMessage || dayTooOldMessage != "只能補記今天起往前 14 天內的紀錄" {
		t.Errorf("reply = %q, want the too-old fixed sentence", text)
	}
	dayClarifyWantNoState(t, f)
	aiT3eWantNoWrites(t, f)
}

func TestDayClarifyUserTypesInstead(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		f := newDayClarifyFix(t)
		dayClarifyAsk(f, dayClarifyWorkoutText)
		f.tapButton("取消")
		if text, _ := lastMessage(t, f.api)["text"].(string); text != "已取消" {
			t.Errorf("reply = %q, want 已取消", text)
		}
		dayClarifyWantNoState(t, f)
		aiT3eWantNoWrites(t, f)
	})
	t.Run("new topic is a new message", func(t *testing.T) {
		f := newDayClarifyFix(t)
		dayClarifyAsk(f, dayClarifyWorkoutText)
		st := aiT3eState(t, f.h)
		got := f.h.answerDayClarify(context.Background(), &textMessage{userID: "U1", text: "今天吃什麼", replyToken: "tok", state: st})
		if got {
			t.Error("answerDayClarify = true for a new topic, want false")
		}
		dayClarifyWantNoState(t, f)
		aiT3eWantNoWrites(t, f)
	})
	for _, c := range []struct{ reply, day string }{{"昨天", "2026-12-13"}, {"今天", "2026-12-14"}} {
		t.Run("types "+c.reply, func(t *testing.T) {
			f := newDayClarifyFix(t)
			dayClarifyAsk(f, dayClarifyWorkoutText)
			before := len(f.api.replies)
			f.tapButton(c.reply)
			if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != c.day {
				t.Fatalf("workouts = %+v, want 1 workout on %s", f.workouts.Items, c.day)
			}
			if text, _ := lastMessage(t, f.api)["text"].(string); len(f.api.replies) != before+1 || text == "是哪一天？" {
				t.Errorf("replies = %d (before %d), want exactly one more and no second card", len(f.api.replies), before)
			}
			if f.cls.count() != 0 {
				t.Errorf("classifier calls = %d, want 0", f.cls.count())
			}
			dayClarifyWantNoState(t, f)
		})
	}
}

func TestDayClarifyPickReplaysJoinedText(t *testing.T) {
	t.Run("pick a date", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogWorkout, true)
		f := newDayClarifyFix(t)
		dayClarifyAsk(f, dayClarifyWorkoutText)
		f.tapButton("12/10")
		if spy.n() != 1 || spy.texts[0] != "上週跑步 30分鐘 12/10" || spy.decisions[0].Intent != intent.LogWorkout {
			t.Fatalf("spy calls = %d texts = %q decisions = %+v, want 1 call with the joined text and log_workout", spy.n(), spy.texts, spy.decisions)
		}
		if f.cls.count() != 0 {
			t.Errorf("classifier calls = %d, want 0", f.cls.count())
		}
		dayClarifyWantNoState(t, f)
	})
	t.Run("new topic does not replay", func(t *testing.T) {
		spy := aiT3eSpy(t, intent.LogWorkout, true)
		f := newDayClarifyFix(t)
		dayClarifyAsk(f, dayClarifyWorkoutText)
		st := aiT3eState(t, f.h)
		if f.h.answerDayClarify(context.Background(), &textMessage{userID: "U1", text: "今天吃什麼", replyToken: "tok", state: st}) {
			t.Error("answerDayClarify = true for a new topic, want false")
		}
		if spy.n() != 0 {
			t.Errorf("spy calls = %d, want 0", spy.n())
		}
	})
}

func TestDayClarifyClearedByNonText(t *testing.T) {
	f := newDayClarifyFix(t)
	dayClarifyAsk(f, dayClarifyWorkoutText)
	f.h.handleMessage(context.Background(), nonTextEvent("sticker"))
	dayClarifyWantNoState(t, f)
	f.tapButton("12/10")
	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %d, want 0 after the card was cleared", len(f.workouts.Items))
	}
}

func TestDayClarifyExpired(t *testing.T) {
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var elapsed atomic.Int64
	spy := aiT3eSpy(t, intent.LogWorkout, true)
	f := newDayClarifyFix(t)
	f.h.convManager = conversation.NewMemoryManagerWithClock(func() time.Time { return start.Add(time.Duration(elapsed.Load())) })
	dayClarifyAsk(f, dayClarifyWorkoutText)
	elapsed.Store(int64(5*time.Minute + time.Second))
	f.tapButton("12/10")
	if len(f.workouts.Items) != 0 || spy.n() != 0 {
		t.Errorf("workouts = %d, log_workout route calls = %d, want 0/0 for an expired card", len(f.workouts.Items), spy.n())
	}
}

func TestDayClarifyNoStateBackend(t *testing.T) {
	f := newDayClarifyFix(t)
	f.h.convManager = nil
	dayClarifyAsk(f, dayClarifyWorkoutText)
	want := "是哪一天？請把日期寫進句子，例如「12/10 跑步 30 分鐘」"
	if text, _ := lastMessage(t, f.api)["text"].(string); text != want {
		t.Errorf("reply = %q, want %q", text, want)
	}
	if len(f.api.replies) != 1 {
		t.Errorf("replies = %d, want 1", len(f.api.replies))
	}
	aiT3eWantNoWrites(t, f)
}

// [F1214-42] 亂打日期寫法：不記、問句加提示、按鈕從今天排；按了日期才記；其他反問照舊只問「是哪一天？」.
func TestDayClarifyBadFormatHint(t *testing.T) {
	f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
	f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
	f.say(t, "12-10 跑步30分鐘")
	if len(f.workouts.Items) != 0 {
		t.Fatalf("workouts = %+v, want 0 before a day is picked", f.workouts.Items)
	}
	if text, _ := lastMessage(t, f.api)["text"].(string); text != "是哪一天？日期請寫成 12/10 這樣" {
		t.Fatalf("card text = %q, want the bad-format hint", text)
	}
	if texts := quickReplyTexts(t, f.api); len(texts) != 13 || texts[0] != "12/14" || texts[12] != "取消" {
		t.Errorf("texts = %v, want 12/14 first and 取消 last (13 buttons)", texts)
	}
	f.tapButton("12/10")
	if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-10" {
		t.Fatalf("workouts = %+v, want 1 on 2026-12-10", f.workouts.Items)
	}

	g := newDayClarifyFix(t)
	dayClarifyAsk(g, "上週跑步30分鐘")
	if text, _ := lastMessage(t, g.api)["text"].(string); text != "是哪一天？" {
		t.Errorf("last-week card text = %q, want plain 是哪一天？", text)
	}
}

// [F1214-44] 單獨「10號」不猜：不記、問句加日期寫法提示、按鈕從今天排；按了 12/10 才記那天.
func TestDayClarifyBareDayNumberHint(t *testing.T) {
	f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
	f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
	f.say(t, "10號跑步30分鐘")
	if len(f.workouts.Items) != 0 {
		t.Fatalf("workouts = %+v, want 0 before a day is picked", f.workouts.Items)
	}
	if text, _ := lastMessage(t, f.api)["text"].(string); text != "是哪一天？日期請寫成 12/10 這樣" {
		t.Fatalf("card text = %q, want the bad-format hint", text)
	}
	if texts := quickReplyTexts(t, f.api); len(texts) == 0 || texts[0] != "12/14" {
		t.Errorf("texts = %v, want 12/14 first", texts)
	}
	f.tapButton("12/10")
	if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-10" {
		t.Fatalf("workouts = %+v, want 1 on 2026-12-10", f.workouts.Items)
	}
}
