package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"context"
	"fmt"
	"slices"
	"strings"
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
			if text, _ := lastMessage(t, f.api)["text"].(string); len(f.api.replies) != before+1 || prUnquoted(text) == "是哪一天？" {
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
		// [F1215-10] 接回句由 ReplaceDateWords 產生：原句的「上週」換成按下的日期（不再是原句 + 空白 + 日期）.
		if spy.n() != 1 || spy.texts[0] != "12/10 跑步 30分鐘" || spy.decisions[0].Intent != intent.LogWorkout {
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
	if text, _ := lastMessage(t, f.api)["text"].(string); text != "「12-10 跑步30分鐘」是哪一天？日期請寫成 12/10 這樣" {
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
// [F1215-05] 87d0b240：「10號」是 C1 線索，照樣不記、出卡、按了才記；但 C4 只認亂打的四型，所以問句不再附「日期請寫成 12/10 這樣」、按鈕從 -1 排.
func TestDayClarifyBareDayNumberHint(t *testing.T) {
	f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
	f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
	f.say(t, "10號跑步30分鐘")
	if len(f.workouts.Items) != 0 {
		t.Fatalf("workouts = %+v, want 0 before a day is picked", f.workouts.Items)
	}
	if text, _ := lastMessage(t, f.api)["text"].(string); text != "「10號跑步30分鐘」是哪一天？" {
		t.Fatalf("card text = %q, want the plain question (no bad-format hint)", text)
	}
	if texts := quickReplyTexts(t, f.api); len(texts) == 0 || texts[0] != "12/13" {
		t.Errorf("texts = %v, want 12/13 first", texts)
	}
	f.tapButton("12/10")
	if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-10" {
		t.Fatalf("workouts = %+v, want 1 on 2026-12-10", f.workouts.Items)
	}
}

// dayCardCount 這個假 LINE API 收過幾張「是哪一天？」卡（含附提示的）.
func dayCardCount(api *lineAPI) int {
	n := 0
	for _, r := range api.replies {
		msgs, _ := r["messages"].([]any)
		if len(msgs) == 0 {
			continue
		}
		m, _ := msgs[0].(map[string]any)
		if text, _ := m["text"].(string); strings.HasPrefix(prUnquoted(text), dayClarifyPrompt) {
			n++
		}
	}
	return n
}

// lastReplyText 最後一則回覆的文字.
func lastReplyText(t *testing.T, api *lineAPI) string {
	t.Helper()
	text, _ := lastMessage(t, api)["text"].(string)
	return text
}

// TestDayClarifyJoinDropsPlans 接回日期時切掉「明天…」那段；前段記不起來，或後段另有過去的日子，就照整句接.
func TestDayClarifyJoinDropsPlans(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
	for _, tt := range []struct{ intent, text, want string }{
		{intent.LogWorkout, "上週跑步30分鐘 明天跑步1小時", "12/12 跑步30分鐘"},
		{intent.LogWorkout, "前幾天跑步30分鐘，明天休息", "12/12 跑步30分鐘"},
		{intent.LogWorkout, "上週跑步30分鐘 明天跑步1小時（補充：應該是40分鐘）", "12/12 跑步30分鐘（補充：應該是40分鐘）"},
		{intent.LogWorkout, "前幾天 明天要比賽 跑步30分鐘", "12/12 要比賽 跑步30分鐘"},
		{intent.LogWorkout, "明天跑步 前幾天 30分鐘", "12/12 跑步 30分鐘"},
		{intent.LogWorkout, "上週跑步30分鐘 明天休息 前幾天跑步1小時", ""},
		{intent.LogWorkout, "上週跑步30分鐘 明早要出差所以晚上先游泳500公尺", ""},
		{intent.LogWorkout, "前幾天跑步30分鐘 為了明天比賽又做深蹲60公斤5下", ""},
		{intent.LogWorkout, "上週跑步30分鐘 怕明天下雨", "12/12 跑步30分鐘 怕"},
		{intent.LogWorkout, "前幾天跑步，明天跑30分鐘", "12/12 跑步"},
		{intent.LogWorkout, "上週有重訓 明天深蹲60公斤 5下 3組", "12/12 有重訓"},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 怕明天胖 晚餐只吃了沙拉", ""},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 晚餐因為明天健檢只喝了粥", ""},
		{intent.LogWorkout, "前幾天跑步30分鐘 明天要比賽 還游了泳", ""},
		{intent.LogWorkout, "前幾天有空，明天跑步，跑30分鐘", ""},
		{intent.LogWorkout, "前幾天跑步30分鐘 明天要比賽 還打太極1小時", ""},
		{intent.LogWorkout, "上週跑步30分鐘 明天跑步 1小時", "12/12 跑步30分鐘"},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 明天要量體重 還有一杯珍奶", ""},
		{intent.LogMeal, "前幾天晚餐吃了火鍋 明天要量體重所以只配了一杯拿鐵", ""},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 明天要減肥了晚上只有一顆蘋果", ""},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 明天要量體重還有一杯珍奶", ""},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 明天要量體重只喝一杯拿鐵", ""},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 明天要減肥了晚上一顆蘋果", ""},
		{intent.LogWorkout, "前幾天跑步30分鐘明天跑步1小時", ""},
		{intent.LogMeal, "前幾天晚餐吃了火鍋，明天要減肥了", "12/12 晚餐吃了火鍋"},
		{intent.LogMeal, "前幾天 明天要出國 午餐吃牛肉麵", "12/12 要出國 午餐吃牛肉麵"},
		{intent.LogMeal, "前幾天午餐吃雞腿飯 明天吃牛肉麵", "12/12 午餐吃雞腿飯"},
		{intent.LogMeal, "前幾天午餐 明天吃牛肉麵", "12/12 午餐"},
	} {
		if got, ok := joinClarifiedDate(tt.intent, tt.text, "12/12", now); got != tt.want || ok != (tt.want != "") {
			t.Errorf("join(%q) = %q %v, want %q", tt.text, got, ok, tt.want)
		}
	}

	for _, text := range []string{"前幾天跑步30分鐘 明天跑步1小時", "上週跑步30分鐘 明天跑步1小時", "上週跑步30分鐘 下週跑步1小時", "前幾天跑步30分鐘 明早跑1小時"} {
		t.Run(text, func(t *testing.T) {
			f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
			f.now = now
			f.say(t, text)
			if dayCardCount(f.api) != 1 {
				t.Fatalf("premise: want one card, reply %q", lastReplyText(t, f.api))
			}
			f.tapButton("12/12")
			if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-12" || int(f.workouts.Items[0].DurationMin) != 30 {
				t.Errorf("workouts = %+v, want one 30-minute workout on 12/12", f.workouts.Items)
			}
		})
	}
}

// TestMealTomorrowPartIsPlan 「明早、明晚」和「明天」一樣是還沒吃；人名與店名裡的「明」不算.
func TestMealTomorrowPartIsPlan(t *testing.T) {
	for text, want := range map[string]int{
		"明早吃蛋餅": 0, "所以明早吃蛋餅": 0, "晚餐吃沙拉 明早吃蛋餅": 0, "晚餐吃了沙拉 明早吃蛋餅": 1, "昨天聰明早午餐吃蛋餅": 1, "跟小明晚餐吃火鍋": 1,
	} {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
		f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
		f.say(t, text)
		if got := len(f.meals.Items); got != want {
			t.Errorf("%q: meals = %d, want %d (reply %q)", text, got, want, lastReplyText(t, f.api))
		}
	}
}

// TestDayClarifyMixedPlanAsksToSplit 做過的事和之後的計畫分不開時，按了日期也不寫，請使用者分開傳.
func TestDayClarifyMixedPlanAsksToSplit(t *testing.T) {
	for _, tt := range []struct{ intent, text, want string }{
		{intent.LogWorkout, "上週跑步30分鐘 明早要出差所以晚上先游泳500公尺", dayConflictMessage},
		{intent.LogMeal, "前幾天午餐吃了雞腿飯 晚餐因為明天健檢只喝了粥", mealDayConflictMessage},
	} {
		f := newAiT3eFix(t, aiT3eHigh(tt.intent))
		f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
		f.say(t, tt.text)
		if dayCardCount(f.api) != 1 {
			t.Fatalf("premise: %q must open a card, reply %q", tt.text, lastReplyText(t, f.api))
		}
		f.tapButton("12/12")
		if got := lastReplyText(t, f.api); got != tt.want {
			t.Errorf("reply to %q = %q, want %q", tt.text, got, tt.want)
		}
		aiT3eWantNoWrites(t, f)
	}
}

// TestDayClarifyUnclearDayBefore 「前天天…」分不出是前天還是每天：只講這一段就出卡、按哪天記哪天；
// 同一句還講了明天或下週的計畫就請使用者分開傳，一筆都不寫（出卡再接回日期會把計畫記成做完）.
func TestDayClarifyUnclearDayBefore(t *testing.T) {
	for _, tt := range []struct {
		text, button, wantDay string
		wantMin               int
	}{
		{"雖然前天天超熱還是跑步30分鐘 明天跑步1小時", "", "", 0},
		{"雖然前天天超熱還是游泳500公尺 明天跑步5公里", "", "", 0},
		{"今天跑步30分鐘 出國前天天伸展 明天跑步1小時", "", "", 0},
		{"下週比賽10公里 雖然前天天超熱還是跑步30分鐘", "", "", 0},
		{"下週 10K 前天天到公園跑步5公里", "", "", 0},
		{"下週比賽10公里 我昨天跑步30分鐘", "", "", 0},
		{"雖然前天天超熱還是跑步30分鐘", "12/12", "2026-12-12", 30},
		{"下週比賽 雖然前天天超熱還是跑步30分鐘", "12/12", "2026-12-12", 30},
		{"前天休息 比賽前天天到公園跑步30分鐘", "12/14", "2026-12-14", 30},
	} {
		t.Run(tt.text, func(t *testing.T) {
			f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
			f.now = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
			f.say(t, tt.text)
			if len(f.workouts.Items) != 0 {
				t.Fatalf("workouts = %+v before any answer, want none", f.workouts.Items)
			}
			if tt.button == "" {
				if got := dayCardCount(f.api); got != 0 || lastReplyText(t, f.api) != dayConflictMessage {
					t.Fatalf("cards = %d reply = %q, want no card and the split-it message", got, lastReplyText(t, f.api))
				}
				return
			}
			if got := dayCardCount(f.api); got != 1 {
				t.Fatalf("cards = %d, want 1 (reply %q)", got, lastReplyText(t, f.api))
			}
			f.tapButton(tt.button)
			if len(f.workouts.Items) != 1 {
				t.Fatalf("workouts = %+v, want 1 (reply %q)", f.workouts.Items, lastReplyText(t, f.api))
			}
			if w := &f.workouts.Items[0]; taipeiDay(w) != tt.wantDay || int(w.DurationMin) != tt.wantMin {
				t.Errorf("workout = %s %v min, want %s %d min", taipeiDay(w), w.DurationMin, tt.wantDay, tt.wantMin)
			}
		})
	}
}

// [F1215-10] 反問卡迴圈（SE1214-R3-01）：按了日期按鈕，那筆記到按下的那天、全程只出一張卡、不回「一次只能記一天」「未來」固定句.
// 運動 / 飲食 / 重訓各一組；每句的原句都含日期線索，接回句由 fitness.ReplaceDateWords 產生.
func TestDayClarifyPickNeverReasks(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)
	t.Run("workout", func(t *testing.T) {
		for _, tt := range []struct{ text, button, wantDay string }{
			{"十來天前跑步 30分鐘", "12/10", "2026-12-10"},
			{"昨天跑步 30分鐘 前些週也有", "12/13", "2026-12-13"},
			{"今天跑步 30分鐘 幾年前也跑過", "12/14", "2026-12-14"},
			{"明天跑步 前幾天 30分鐘", "12/10", "2026-12-10"},
			{"這週五跑步 前幾天 30分鐘", "12/10", "2026-12-10"},
			{"前幾天 下週要比賽 跑步 30分鐘", "12/10", "2026-12-10"},
		} {
			t.Run(tt.text, func(t *testing.T) {
				f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
				f.now = now
				f.say(t, tt.text)
				if got := dayCardCount(f.api); got != 1 || len(f.workouts.Items) != 0 {
					t.Fatalf("before the tap: cards = %d, workouts = %d, want 1 card and 0 workouts (reply %q)", got, len(f.workouts.Items), lastReplyText(t, f.api))
				}
				f.tapButton(tt.button)
				if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != tt.wantDay {
					t.Fatalf("workouts = %+v, want 1 workout on %s (reply %q)", f.workouts.Items, tt.wantDay, lastReplyText(t, f.api))
				}
				if got := dayCardCount(f.api); got != 1 {
					t.Errorf("cards = %d, want exactly 1 across the whole flow", got)
				}
				if reply := lastReplyText(t, f.api); reply == dayConflictMessage || reply == dayFutureMessage {
					t.Errorf("reply = %q, want a record confirmation, not a fixed rejection", reply)
				}
				if f.cls.count() != 1 {
					t.Errorf("classifier calls = %d, want 1 (only the original sentence)", f.cls.count())
				}
				// 第二次按舊按鈕：狀態已清，當新訊息，不再寫入.
				f.tapButton("12/9")
				if len(f.workouts.Items) != 1 {
					t.Errorf("workouts = %d after tapping an old button again, want still 1", len(f.workouts.Items))
				}
			})
		}
	})
	t.Run("workout duration answer", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(now)
		if reply := f.send(t, "游泳"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		f.send(t, "十來天前30分鐘")
		if got := dayCardCount(f.api); got != 1 {
			t.Fatalf("cards = %d after the duration answer, want 1", got)
		}
		f.send(t, "12/10")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-10" {
			t.Fatalf("workout day = %s, want 2026-12-10 (reply %q)", taipeiDay(&w), lastReplyText(t, f.api))
		}
		if got := dayCardCount(f.api); got != 1 {
			t.Errorf("cards = %d, want exactly 1", got)
		}
	})
	t.Run("meal", func(t *testing.T) {
		for i, tt := range []struct{ text, button, wantDay string }{
			{"前些週吃了火鍋", "12/10", "2026-12-10"},
			{"今天晚餐吃了幾年前買的泡麵", "12/14", "2026-12-14"},
		} {
			t.Run(tt.text, func(t *testing.T) {
				f := newMealDateIntentFixture(t, oneMealAnswer("dinner", 0))
				user := fmt.Sprintf("U-never-%d", i)
				f.sayAs(t, user, tt.text)
				if st := f.stateOf(t, user); st == nil || st.Type != conversation.TypeDayClarify {
					t.Fatalf("state = %+v, want the day card", st)
				}
				reply := f.sayAs(t, user, tt.button)
				if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != tt.wantDay {
					t.Fatalf("meals = %+v, want 1 on %s; reply %q", f.meals.Items, tt.wantDay, reply)
				}
				if strings.HasPrefix(prUnquoted(reply), dayClarifyPrompt) || reply == mealDayConflictMessage {
					t.Errorf("reply = %q, want a record confirmation, no second card", reply)
				}
			})
		}
	})
	// 重訓：「深蹲 60公斤」沒有紀錄訊號（strengthStep 先問組數、dayRoute 不出卡），所以卡出現在答完組數之後；
	// 帶組數的句子則第一則就出卡。兩條路都要記到按下的那天、只出一張卡.
	t.Run("strength sets asked first", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(now)
		f.send(t, "前些週深蹲 60公斤")
		if got := dayCardCount(f.api); got != 0 {
			t.Fatalf("cards = %d after the first message, want 0 (the sets question comes first)", got)
		}
		f.send(t, "5下3組")
		if got := dayCardCount(f.api); got != 1 {
			t.Fatalf("cards = %d after the sets answer, want 1 (reply %q)", got, lastReplyText(t, f.api))
		}
		reply := f.send(t, "12/12")
		if strings.HasPrefix(prUnquoted(reply), dayClarifyPrompt) {
			t.Fatalf("reply = %q, want the record confirmation, not a second card", reply)
		}
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-12" {
			t.Errorf("workout day = %s, want 2026-12-12", taipeiDay(&w))
		}
		if got := dayCardCount(f.api); got != 1 {
			t.Errorf("cards = %d, want exactly 1 across the whole flow", got)
		}
	})
	t.Run("strength with sets", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(now)
		f.send(t, "前些週深蹲 60公斤 5下3組")
		if got := dayCardCount(f.api); got != 1 {
			t.Fatalf("cards = %d, want 1 (reply %q)", got, lastReplyText(t, f.api))
		}
		f.send(t, "12/12")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-12" {
			t.Errorf("workout day = %s, want 2026-12-12", taipeiDay(&w))
		}
		if got := dayCardCount(f.api); got != 1 {
			t.Errorf("cards = %d, want exactly 1 across the whole flow", got)
		}
	})
}

// [F1215-39] 卡片最舊那顆跨過午夜才按（-14 變 -15）：回太舊固定句、不寫入、不把日期字當新訊息送問答；別顆照記.
func TestDayClarifyMidnightOldButton(t *testing.T) {
	night := time.Date(2026, 12, 14, 23, 59, 0, 0, nutrition.Taipei)
	after := time.Date(2026, 12, 15, 0, 1, 0, 0, nutrition.Taipei)
	t.Run("oldest button after midnight", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = night
		f.say(t, "上上週三跑步 30分鐘")
		if got := dayCardCount(f.api); got != 1 {
			t.Fatalf("cards = %d, want 1 (reply %q)", got, lastReplyText(t, f.api))
		}
		f.now = after
		f.tapButton("11/30")
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
		if reply := lastReplyText(t, f.api); reply != dayTooOldMessage {
			t.Errorf("reply = %q, want %q", reply, dayTooOldMessage)
		}
		if f.cls.count() != 1 {
			t.Errorf("classifier calls = %d, want 1 (the button must not go to Q&A)", f.cls.count())
		}
	})
	t.Run("other button after midnight still records", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = night
		f.say(t, "上上週三跑步 30分鐘")
		f.now = after
		f.tapButton("12/2")
		if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-02" {
			t.Errorf("workouts = %+v, want 1 on 2026-12-02 (reply %q)", f.workouts.Items, lastReplyText(t, f.api))
		}
	})
}
