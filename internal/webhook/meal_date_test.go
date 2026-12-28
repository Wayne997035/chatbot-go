package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/meal"
	"context"
	"fmt"
	"strings"
	"testing"
)

// [F1214-23][F1214-24][F1214-25] 飲食的日期由程式決定（59f65aa5）；今天釘 2026-12-14（週一）12:00 台北.

const mealDateNow = "2026-12-14 12:00"

func newMealDateFixture(t *testing.T, texts ...string) *mealFixture {
	t.Helper()
	f := newMealFixture(t, texts...)
	f.setNow(t, mealDateNow)
	return f
}

// sayAs 以指定 userID 送一則文字（replyIfResend 會攔同人 10 分鐘內的同一句，所以同句要換人）.
func (f *mealFixture) sayAs(t *testing.T, userID, text string) string {
	t.Helper()
	f.h.handleTextMessage(context.Background(), userID, text, "tok")
	f.checked(t, text)
	return f.replyText(t)
}

func dayOfMeal(m *meal.Meal) string { return m.EatenAt.In(nutrition.Taipei).Format("2006-01-02") }

func (f *mealFixture) stateOf(t *testing.T, userID string) *conversation.State {
	t.Helper()
	st, err := f.h.convManager.Get(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// newMealDateIntentFixture 意圖分類器固定判 log_meal：沒有「吃了」「午餐」開頭等規則訊號的句子（「前幾天吃火鍋」）靠 AI 路徑進 handleTextMeal.
func newMealDateIntentFixture(t *testing.T, texts ...string) *mealFixture {
	t.Helper()
	f, _ := newMealIntentFixture(t, answerJSON("log_meal", "", "high"), texts...)
	f.setNow(t, mealDateNow)
	return f
}

func oneMealAnswer(typ string, day int) string {
	return multiJ(mealJ(typ, day, foodJ("牛肉麵", 650)))
}

// [F1214-24] AC-14b：句中有明確日期時，程式算的日子覆蓋 AI 給的 day_offset（AI 回 0 與回 -1 兩種都要）.
func TestMealDateOverridesAI(t *testing.T) {
	sentences := []struct {
		text, typ, wantDay string
		wantReply          string
	}{
		{"上週三午餐吃了牛肉麵", "lunch", "2026-12-09", "已記錄 12/9 的午餐"},
		{"12/10 早餐吃了蛋餅", "breakfast", "2026-12-10", ""},
		{"三天前晚餐吃了火鍋", "dinner", "2026-12-11", ""},
	}
	for i, s := range sentences {
		for _, aiDay := range []int{0, -1} {
			t.Run(fmt.Sprintf("%s/ai%d", s.text, aiDay), func(t *testing.T) {
				f := newMealDateFixture(t, oneMealAnswer(s.typ, aiDay))
				reply := f.sayAs(t, fmt.Sprintf("U-ov-%d-%d", i, -aiDay), s.text)

				if len(f.ai.reqs) != 1 {
					t.Fatalf("AI calls = %d, want 1 (this combination must really go through the override)", len(f.ai.reqs))
				}
				if len(f.meals.Items) != 1 {
					t.Fatalf("meals = %+v, want 1; reply %q", f.meals.Items, reply)
				}
				if got := dayOfMeal(&f.meals.Items[0]); got != s.wantDay {
					t.Errorf("EatenAt day = %s, want %s (AI said %d)", got, s.wantDay, aiDay)
				}
				if s.wantReply != "" && !strings.Contains(strings.Split(reply, "\n")[0], s.wantReply) {
					t.Errorf("first line = %q, want it to contain %q", strings.Split(reply, "\n")[0], s.wantReply)
				}
			})
		}
	}
	t.Run("no date in the sentence keeps the AI fallback", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", -1))
		f.sayAs(t, "U-fallback", "午餐吃了牛肉麵")
		if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-13" {
			t.Fatalf("meals = %+v, want 1 record on 12/13", f.meals.Items)
		}
	})
}

// [F1214-23] AC-14c：兩個不同日期 → 固定句、不叫 AI、不記；同一天寫兩次照記.
func TestMealDayConflictNotRecorded(t *testing.T) {
	for i, text := range []string{"昨天早餐蛋餅 今天午餐便當", "12/10 午餐便當 12/11 晚餐火鍋"} {
		t.Run(text, func(t *testing.T) {
			f := newMealDateIntentFixture(t, oneMealAnswer("lunch", 0))
			reply := f.sayAs(t, fmt.Sprintf("U-conf-%d", i), text)
			if reply != mealDayConflictMessage || mealDayConflictMessage != "一次只能記一天的飲食，請分開傳，例如「昨天 午餐吃了便當」" {
				t.Errorf("reply = %q, want the conflict fixed sentence", reply)
			}
			if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
				t.Errorf("meals = %d, AI calls = %d, want 0 and 0", len(f.meals.Items), len(f.ai.reqs))
			}
		})
	}
	t.Run("same day written twice is recorded", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
		f.sayAs(t, "U-conf-same", "昨天 12/13 午餐吃了便當")
		if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-13" {
			t.Fatalf("meals = %+v, want 1 record on 12/13", f.meals.Items)
		}
	})
}

// AC-14：太舊不得被記成今天；程式判太舊、AI 後備判太舊、多餐其中一餐太舊三種路徑.
func TestMealTooOldNotRecordedAsToday(t *testing.T) {
	t.Run("program", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
		reply := f.sayAs(t, "U-old-p", "11/29 午餐吃了便當")
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
			t.Errorf("reply = %q, meals = %d, AI calls = %d, want the too-old sentence, 0, 0", reply, len(f.meals.Items), len(f.ai.reqs))
		}
	})
	t.Run("ai", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("dinner", -15))
		reply := f.sayAs(t, "U-old-a", "那次聚餐吃了火鍋")
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 {
			t.Errorf("reply = %q, meals = %+v, want the too-old sentence and no record", reply, f.meals.Items)
		}
		if len(f.ai.reqs) != 1 {
			t.Errorf("AI calls = %d, want 1", len(f.ai.reqs))
		}
	})
	t.Run("multi", func(t *testing.T) {
		f := newMealDateFixture(t, multiJ(mealJ("breakfast", -1, foodJ("蛋餅", 300)), mealJ("dinner", -20, foodJ("拉麵", 600))))
		reply := f.sayAs(t, "U-old-m", "聚餐早餐吃了蛋餅，晚餐吃了拉麵")
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 {
			t.Errorf("reply = %q, meals = %+v, want the whole message dropped", reply, f.meals.Items)
		}
	})
}

// [F1214-23] 沒說清楚是哪天 → 不叫 AI、出「是哪一天？」卡，狀態是 log_meal.
func TestMealVagueAsksDay(t *testing.T) {
	for i, text := range []string{"前幾天吃火鍋", "上週吃了火鍋"} {
		t.Run(text, func(t *testing.T) {
			f := newMealDateIntentFixture(t, oneMealAnswer("dinner", 0))
			user := fmt.Sprintf("U-vague-%d", i)
			reply := f.sayAs(t, user, text)
			if reply != "「"+text+"」"+dayClarifyPrompt || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
				t.Errorf("reply = %q, meals = %d, AI calls = %d, want 是哪一天？, 0, 0", reply, len(f.meals.Items), len(f.ai.reqs))
			}
			st := f.stateOf(t, user)
			if st == nil || st.Type != conversation.TypeDayClarify || st.DayClarify == nil || st.DayClarify.Intent != intent.LogMeal {
				t.Errorf("state = %+v, want day_clarify with log_meal", st)
			}
		})
	}
}

// AC-12 飲食：卡 → 按日期 → 記到那天，狀態清、不再出卡.
func TestMealDayClarifyPickWritesThatDay(t *testing.T) {
	f := newMealDateIntentFixture(t, oneMealAnswer("dinner", 0))
	f.sayAs(t, "U1", "前幾天吃火鍋")
	reply := f.sayAs(t, "U1", "12/12")

	if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-12" {
		t.Fatalf("meals = %+v, want 1 record on 12/12; reply %q", f.meals.Items, reply)
	}
	if prUnquoted(reply) == dayClarifyPrompt {
		t.Error("asked the day a second time")
	}
	if st := f.stateOf(t, "U1"); st != nil && st.Type == conversation.TypeDayClarify {
		t.Errorf("state = %+v, want the card state cleared", st)
	}
}

// [F1214-24] AC-17：覆蓋在讀快取之後套用；第二個人命中快取（不叫 AI）也記到 12/9.
func TestMealDateOverrideAppliesAfterCache(t *testing.T) {
	f, p := newMealCacheFixture(t)
	f.setNow(t, mealDateNow)
	const text = "上週三午餐吃了牛肉麵"

	f.sayAs(t, "U1", text)
	if p.count() != 1 || len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-09" {
		t.Fatalf("first: completer calls = %d, meals = %+v, want 1 call and a 12/9 record", p.count(), f.meals.Items)
	}
	f.sayAs(t, "U2", text)
	if p.count() != 1 {
		t.Fatalf("completer calls = %d, want still 1 (the second sentence must hit the cache)", p.count())
	}
	if len(f.meals.Items) != 2 || dayOfMeal(&f.meals.Items[1]) != "2026-12-09" || f.meals.Items[1].UserID != "U2" {
		t.Fatalf("second: meals = %+v, want U2's record on 12/9", f.meals.Items)
	}
}

const bentoClarifyDay0 = `{"is_food":true,"meal_type":"dinner","day_offset":0,` +
	`"clarify":{"question":"便當差很多，是哪一種？","options":["雞腿便當","排骨便當"]},"foods":[]}`

const bentoClarifyDayYesterday = `{"is_food":true,"meal_type":"dinner","day_offset":-1,` +
	`"clarify":{"question":"便當差很多，是哪一種？","options":["雞腿便當","排骨便當"]},"foods":[]}`

// 追問路徑：原句的程式日期在追問重估後仍然有效（不靠 PendingMeal.DayOffset）.
func TestMealClarifyKeepsProgramDay(t *testing.T) {
	t.Run("single meal", func(t *testing.T) {
		f := newMealDateFixture(t, bentoClarifyDay0, oneMealAnswer("dinner", -1))
		f.sayAs(t, "U1", "上週三 吃了便當")
		f.sayAs(t, "U1", "雞腿便當")
		if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-09" {
			t.Fatalf("meals = %+v, want 1 record on 12/9", f.meals.Items)
		}
	})
	t.Run("two meals both follow the program day", func(t *testing.T) {
		f := newMealDateFixture(t, bentoClarifyDay0,
			multiJ(mealJ("lunch", 0, foodJ("雞腿便當", 700)), mealJ("dinner", -1, foodJ("排骨便當", 800))))
		f.sayAs(t, "U1", "上週三 吃了便當")
		f.sayAs(t, "U1", "雞腿便當")
		if len(f.meals.Items) != 2 {
			t.Fatalf("meals = %+v, want 2", f.meals.Items)
		}
		for i := range f.meals.Items {
			if got := dayOfMeal(&f.meals.Items[i]); got != "2026-12-09" {
				t.Errorf("meal %d on %s, want 2026-12-09", i, got)
			}
		}
	})
}

// 追問收答的三條路徑：沒日期 → AI 後備不被覆蓋；答案帶日期 → 程式日期；答案後 AI 太舊 → 不記.
func TestMealClarifyAnswerPaths(t *testing.T) {
	t.Run("no date anywhere keeps AI days per meal", func(t *testing.T) {
		f := newMealDateFixture(t, bentoClarifyDayYesterday,
			multiJ(mealJ("breakfast", -2, foodJ("蛋餅", 300)), mealJ("dinner", 0, foodJ("雞腿便當", 700))))
		f.sayAs(t, "U-path-1", "吃了便當")
		f.sayAs(t, "U-path-1", "雞腿便當")
		if len(f.meals.Items) != 2 {
			t.Fatalf("meals = %+v, want 2", f.meals.Items)
		}
		got := []string{dayOfMeal(&f.meals.Items[0]), dayOfMeal(&f.meals.Items[1])}
		if got[0] != "2026-12-12" || got[1] != "2026-12-14" {
			t.Errorf("days = %v, want [2026-12-12 2026-12-14]", got)
		}
	})
	t.Run("the answer names the day", func(t *testing.T) {
		f := newMealDateFixture(t, bentoClarifyDay0, oneMealAnswer("dinner", 0))
		f.sayAs(t, "U-path-2", "吃了便當")
		f.sayAs(t, "U-path-2", "昨天的雞腿便當")
		if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-13" {
			t.Fatalf("meals = %+v, want 1 record on 12/13", f.meals.Items)
		}
	})
	t.Run("AI fallback too old after the answer", func(t *testing.T) {
		f := newMealDateFixture(t, bentoClarifyDay0, oneMealAnswer("dinner", -20))
		f.sayAs(t, "U-path-3", "吃了便當")
		reply := f.sayAs(t, "U-path-3", "雞腿便當")
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 {
			t.Errorf("reply = %q, meals = %+v, want the too-old sentence and no record", reply, f.meals.Items)
		}
	})
}

// 程式說得出日期時忽略 AI 的太舊旗標，照記程式的日子.
func TestMealDayOKIgnoresAITooOld(t *testing.T) {
	f := newMealDateFixture(t, oneMealAnswer("breakfast", -30))
	reply := f.sayAs(t, "U-ok-old", "12/10 早餐吃了蛋餅")
	if reply == dayTooOldMessage {
		t.Fatalf("a program-decided day must not be rejected by the AI's too-old flag: %q", reply)
	}
	if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-10" {
		t.Fatalf("meals = %+v, want 1 record on 12/10", f.meals.Items)
	}
}

// TestMealMultiMealTooOldWithProgramDay [F1214-39] 決策 42151119：程式認得出日期時，AI 原始回 ≥2 餐且任一餐太舊 → 整則不記；
// 判別式用合併前的原始餐數（TextEstimate.RawMeals），合併後只剩 1 餐也算；單餐照舊讓程式日期覆蓋.
func TestMealMultiMealTooOldWithProgramDay(t *testing.T) {
	tooOld := func(t *testing.T, f *mealFixture, reply string) {
		t.Helper()
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 {
			t.Errorf("reply = %q, meals = %+v, want the too-old sentence and 0 records", reply, f.meals.Items)
		}
	}
	t.Run("distinct_meals", func(t *testing.T) {
		f := newMealDateFixture(t, multiJ(mealJ("lunch", -1, foodJ("牛肉麵", 650)), mealJ("dinner", -20, foodJ("火鍋", 900))))
		// [F1215-06] 10c4920c A1：句中不能有「上個月」這種線索，否則先出反問卡、不會走到 AI 的太舊判斷.
		tooOld(t, f, f.sayAs(t, "U-mm-1", "昨天午餐吃了牛肉麵，那次聚餐吃了火鍋"))
	})
	t.Run("merged_same_meal", func(t *testing.T) {
		f := newMealDateFixture(t, multiJ(mealJ("lunch", 0, foodJ("牛肉麵", 650)), mealJ("lunch", -20, foodJ("火鍋", 900))))
		tooOld(t, f, f.sayAs(t, "U-mm-2", "昨天午餐吃了牛肉麵，那次聚餐午餐吃了火鍋"))
	})
	t.Run("clarify_answer", func(t *testing.T) {
		f := newMealDateFixture(t, bentoClarifyDay0, multiJ(mealJ("lunch", -1, foodJ("雞腿便當", 700)), mealJ("dinner", -20, foodJ("火鍋", 900))))
		f.sayAs(t, "U-mm-3", "昨天 吃了便當")
		tooOld(t, f, f.sayAs(t, "U-mm-3", "雞腿便當，那次聚餐吃了火鍋"))
	})
	t.Run("single_meal_control", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("breakfast", -30))
		f.sayAs(t, "U-mm-4", "12/10 早餐吃了蛋餅")
		if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-10" {
			t.Fatalf("meals = %+v, want 1 record on 12/10", f.meals.Items)
		}
	})
}

// [F1215-08] 一句多日期：飲食回現有固定句（決策 10c4920c A6：常數值不改），不叫 AI、不記.
func TestMealConflictKeepsMessage(t *testing.T) {
	const want = "一次只能記一天的飲食，請分開傳，例如「昨天 午餐吃了便當」"
	if mealDayConflictMessage != want {
		t.Fatalf("mealDayConflictMessage = %q, want the unchanged sentence %q", mealDayConflictMessage, want)
	}
	for i, text := range []string{"昨天早餐蛋餅 12/10 午餐便當", "上週三午餐吃了便當 昨天晚餐吃了火鍋"} {
		t.Run(text, func(t *testing.T) {
			f := newMealDateIntentFixture(t, oneMealAnswer("lunch", 0))
			reply := f.sayAs(t, fmt.Sprintf("U-keep-%d", i), text)
			if reply != want {
				t.Errorf("reply = %q, want %q", reply, want)
			}
			if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
				t.Errorf("meals = %d, AI calls = %d, want 0 and 0", len(f.meals.Items), len(f.ai.reqs))
			}
		})
	}
}

// [F1215-13] 飲食走同一套日期判讀：標準寫法覆蓋 AI 給的日期；說不清楚出卡；太舊回固定句；沒日期仍用 AI 後備.
func TestMealStandardPhrasesOverrideAI(t *testing.T) {
	for i, aiDay := range []int{0, -1} {
		t.Run(fmt.Sprintf("上禮拜三午餐吃了牛肉麵/ai%d", aiDay), func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", aiDay))
			f.sayAs(t, fmt.Sprintf("U-std-%d", i), "上禮拜三午餐吃了牛肉麵")
			if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-09" {
				t.Fatalf("meals = %+v, want 1 on 2026-12-09 (AI said %d)", f.meals.Items, aiDay)
			}
		})
	}
	t.Run("前些週吃了火鍋 asks, AI not called", func(t *testing.T) {
		f := newMealDateIntentFixture(t, oneMealAnswer("dinner", 0))
		reply := f.sayAs(t, "U-std-card", "前些週吃了火鍋")
		if reply != "「前些週吃了火鍋」"+dayClarifyPrompt || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
			t.Errorf("reply = %q, meals = %d, AI calls = %d, want the card, 0, 0", reply, len(f.meals.Items), len(f.ai.reqs))
		}
	})
	t.Run("11/29 too old", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
		reply := f.sayAs(t, "U-std-old", "11/29 午餐吃了便當")
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
			t.Errorf("reply = %q, meals = %d, AI calls = %d, want the too-old sentence, 0, 0", reply, len(f.meals.Items), len(f.ai.reqs))
		}
	})
	t.Run("AI fallback too old", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("dinner", -15))
		reply := f.sayAs(t, "U-std-ai-old", "那次聚餐吃了火鍋")
		if reply != dayTooOldMessage || len(f.meals.Items) != 0 {
			t.Errorf("reply = %q, meals = %d, want the too-old sentence and no record", reply, len(f.meals.Items))
		}
	})
	t.Run("no date keeps the AI fallback", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", -1))
		f.sayAs(t, "U-std-fallback", "午餐吃了牛肉麵")
		if len(f.meals.Items) != 1 || dayOfMeal(&f.meals.Items[0]) != "2026-12-13" {
			t.Fatalf("meals = %+v, want 1 on 2026-12-13", f.meals.Items)
		}
	})
}
