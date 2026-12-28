package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"fmt"
	"strings"
	"testing"
	"time"
)

// 今天釘 2026-12-14（週一）12:00 台北.
var dayRestNow = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)

// dayRestNote 漏記提醒的逐字文案.
const dayRestNote = "後面今天做的那段沒有記，請另外傳"

func newDayRestFix(t *testing.T) *strengthFixture {
	t.Helper()
	f := newStrengthFixture(t, strengthSampleAnswer)
	f.setNow(dayRestNow)
	return f
}

func newDayRestAIFix(t *testing.T) *aiT3eFix {
	t.Helper()
	f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
	f.now = dayRestNow
	return f
}

// dayRestFirstButton 最後一則回覆第一顆快速回覆送出的字.
func dayRestFirstButton(t *testing.T, f *aiT3eFix) string {
	t.Helper()
	quick, _ := lastMessage(t, f.api)["quickReply"].(map[string]any)
	items, _ := quick["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("no quick reply buttons: %q", lastReplyText(t, f.api))
	}
	item, _ := items[0].(map[string]any)
	action, _ := item["action"].(map[string]any)
	text, _ := action["text"].(string)
	return text
}

// TestWeekPlanIsNotRecorded [F1225-60] 發語詞後面緊接「下週…」是計畫，不記.
func TestWeekPlanIsNotRecorded(t *testing.T) {
	for _, text := range []string{
		"預計下週六日跑步30分鐘", "我想下週六日跑步30分鐘", "打算下週三跑步30分鐘", "那下週三跑5公里",
		"然後下週三跑5公里", "準備下週三跑步30分鐘", "那 我們 打算 下週三跑步30分鐘",
	} {
		t.Run("plan/"+text, func(t *testing.T) {
			f := newDayRestFix(t)
			reply := f.send(t, text)
			if len(f.workouts.Items) != 0 || f.fake.calls != 0 || reply != dayFutureMessage {
				t.Errorf("workouts = %d, AI calls = %d, reply %q; want 0, 0, dayFutureMessage", len(f.workouts.Items), f.fake.calls, reply)
			}
		})
	}
	for _, tt := range []struct{ text, wantDay string }{
		{"預計成績不好 下週三比賽 跑步30分鐘", "2026-12-14"},
		{"為了下週六的比賽跑步30分鐘", "2026-12-14"},
		{"昨天跑步30分鐘 下週三跑5公里", "2026-12-13"},
		{"跑步30分鐘 下週要比賽", "2026-12-14"},
	} {
		t.Run("record/"+tt.text, func(t *testing.T) {
			f := newDayRestFix(t)
			reply := f.send(t, tt.text)
			w := f.oneWorkout(t)
			if taipeiDay(&w) != tt.wantDay || w.DurationMin != 30 || w.DistanceKM != 0 {
				t.Errorf("workout = %+v (day %s, reply %q), want 30 minutes on %s", w, taipeiDay(&w), reply, tt.wantDay)
			}
		})
	}
	t.Run("ask/前幾天 下週要比賽 跑步 30分鐘", func(t *testing.T) {
		f := newDayRestAIFix(t)
		f.say(t, "前幾天 下週要比賽 跑步 30分鐘")
		if got := dayCardCount(f.api); got != 1 || len(f.workouts.Items) != 0 {
			t.Fatalf("cards = %d, workouts = %d, want 1 and 0", got, len(f.workouts.Items))
		}
		f.tapButton("12/10")
		if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-10" {
			t.Errorf("workouts = %+v, want 1 on 2026-12-10", f.workouts.Items)
		}
	})
}

// TestMealNextWeekPlanIsNotRecorded [F1225-61] 記餐同型句當計畫，不叫 AI、不記.
func TestMealNextWeekPlanIsNotRecorded(t *testing.T) {
	for i, text := range []string{"午餐 下週吃牛肉麵", "今天晚餐 下週六想喝珍奶", "午餐 下週 要吃火鍋"} {
		t.Run("plan/"+text, func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
			reply := f.sayAs(t, fmt.Sprintf("U-next-%d", i), text)
			if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || reply != planReply {
				t.Errorf("meals = %d, AI calls = %d, reply %q; want 0, 0, planReply", len(f.meals.Items), len(f.ai.reqs), reply)
			}
		})
	}
	t.Run("wish/想吃下週限定的漢堡", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
		reply := f.say(t, "想吃下週限定的漢堡")
		if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
			t.Errorf("meals = %d, AI calls = %d, reply %q; want 0, 0", len(f.meals.Items), len(f.ai.reqs), reply)
		}
	})
	for _, text := range []string{"午餐吃下週限定漢堡", "午餐吃牛肉麵 下週要比賽", "午餐 下週限定漢堡吃了"} {
		t.Run("record/"+text, func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
			reply := f.say(t, text)
			if len(f.meals.Items) != 1 || len(f.ai.reqs) != 1 {
				t.Errorf("meals = %d, AI calls = %d, reply %q; want 1, 1", len(f.meals.Items), len(f.ai.reqs), reply)
			}
		})
	}
}

// TestRestAfterTomorrowIsMentioned [F1225-63] 「明天」之後又寫了今天做的事而且有量，回覆尾端提醒.
func TestRestAfterTomorrowIsMentioned(t *testing.T) {
	for _, tt := range []struct {
		text string
		note bool
	}{
		{"今天跑步30分鐘 明天休息 今天還游泳20分鐘", true},
		{"今天跑步30分鐘 明天休息 今早還游泳20分鐘", true},
		{"今天跑步30分鐘 明天休息", false},
		{"今天跑步30分鐘 明天游泳1公里", false},
		{"今天跑步30分鐘 明天休息 今天天氣很好", false},
	} {
		check := func(t *testing.T, items int, minutes float64, reply string) {
			t.Helper()
			if items != 1 || minutes != 30 {
				t.Fatalf("workouts = %d, minutes = %v (reply %q), want one 30-minute run", items, minutes, reply)
			}
			if got := strings.Contains(reply, "\n"+dayRestNote); got != tt.note {
				t.Errorf("note present = %v, want %v: %q", got, tt.note, reply)
			}
		}
		t.Run("rule/"+tt.text, func(t *testing.T) {
			f := newDayRestFix(t)
			reply := f.send(t, tt.text)
			w := f.oneWorkout(t)
			check(t, len(f.workouts.Items), float64(w.DurationMin), reply)
		})
		t.Run("intent/"+tt.text, func(t *testing.T) {
			f := newDayRestAIFix(t)
			f.say(t, tt.text)
			if len(f.workouts.Items) != 1 || f.cls.count() != 1 {
				t.Fatalf("workouts = %d, classifier calls = %d, want 1 and 1", len(f.workouts.Items), f.cls.count())
			}
			check(t, 1, float64(f.workouts.Items[0].DurationMin), lastReplyText(t, f.api))
		})
	}
}

// TestThisWeekAsksWhichDay [F1225-62] 「這週 / 本週 / 這個月 + 量」沒說哪一天就反問.
func TestThisWeekAsksWhichDay(t *testing.T) {
	for _, text := range []string{"這週跑步 30分鐘", "本週跑步 30分鐘", "這禮拜跑步 30分鐘", "這個月跑步 30分鐘"} {
		for _, pick := range []struct{ button, wantDay string }{{"", "2026-12-14"}, {"12/10", "2026-12-10"}} {
			t.Run("ask/"+text+"/"+pick.wantDay, func(t *testing.T) {
				f := newDayRestAIFix(t)
				f.say(t, text)
				if got := dayCardCount(f.api); got != 1 || len(f.workouts.Items) != 0 {
					t.Fatalf("cards = %d, workouts = %d, want 1 and 0", got, len(f.workouts.Items))
				}
				first := dayRestFirstButton(t, f)
				if first != "12/14" {
					t.Errorf("first button = %q, want today 12/14", first)
				}
				button := pick.button
				if button == "" {
					button = first
				}
				f.tapButton(button)
				if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != pick.wantDay {
					t.Fatalf("workouts = %+v, want 1 on %s", f.workouts.Items, pick.wantDay)
				}
				if got := dayCardCount(f.api); got != 1 {
					t.Errorf("cards = %d, want exactly 1", got)
				}
			})
		}
	}
	for _, text := range []string{"這週第 3 次跑步30分鐘", "今天跑步30分鐘 這週很累", "這週期訓練跑步30分鐘"} {
		t.Run("today/"+text, func(t *testing.T) {
			f := newDayRestFix(t)
			reply := f.send(t, text)
			w := f.oneWorkout(t)
			if taipeiDay(&w) != "2026-12-14" {
				t.Errorf("day = %s (reply %q), want 2026-12-14", taipeiDay(&w), reply)
			}
		})
	}
	for _, text := range []string{
		"這週三跑步30分鐘", "這週休息 明天跑步30分鐘", "明天跑步30分鐘 這週加油",
		"這週跑步30分鐘 明天游泳1公里", "這週跑步30分鐘 比賽在下週三",
	} {
		t.Run("plan/"+text, func(t *testing.T) {
			f := newDayRestAIFix(t)
			f.say(t, text)
			if got := dayCardCount(f.api); got != 0 || len(f.workouts.Items) != 0 {
				t.Fatalf("cards = %d, workouts = %d, want 0 and 0", got, len(f.workouts.Items))
			}
			if reply := lastReplyText(t, f.api); reply != dayFutureMessage {
				t.Errorf("reply = %q, want dayFutureMessage", reply)
			}
		})
	}
	t.Run("meal/這週吃了牛肉麵", func(t *testing.T) {
		f := newMealDateIntentFixture(t, oneMealAnswer("lunch", 0))
		reply := f.sayAs(t, "U-week-meal", "這週吃了牛肉麵")
		if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || reply != "「這週吃了牛肉麵」"+dayClarifyPrompt {
			t.Errorf("meals = %d, AI calls = %d, reply %q; want 0, 0, the day card", len(f.meals.Items), len(f.ai.reqs), reply)
		}
	})
	t.Run("meal/這週第一次吃拉麵", func(t *testing.T) {
		f := newMealDateIntentFixture(t, oneMealAnswer("lunch", 0))
		reply := f.sayAs(t, "U-week-first", "這週第一次吃拉麵")
		if strings.HasPrefix(prUnquoted(reply), dayClarifyPrompt) || len(f.meals.Items) != 1 {
			t.Errorf("meals = %d, reply %q; want 1 record and no day card", len(f.meals.Items), reply)
		}
	})
}
