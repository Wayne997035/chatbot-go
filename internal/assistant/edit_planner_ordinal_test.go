package assistant

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/meal"
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ordinalNow 今天釘 2026-12-24 20:00 台北.
func ordinalNow() time.Time { return time.Date(2026, 12, 24, 20, 0, 0, 0, nutrition.Taipei) }

// ordinalAt 2026-12-<day> <hour>:00 台北.
func ordinalAt(day, hour int) time.Time {
	return time.Date(2026, 12, day, hour, 0, 0, 0, nutrition.Taipei)
}

// ordinalMeal 只有一個品項的餐；品名在每個案例裡不重複，用來在提示詞與問答區塊找到同一餐.
func ordinalMeal(id, uid, mealType, item string, at time.Time) meal.Meal {
	return meal.Meal{
		ID: id, UserID: uid, MealType: mealType, EatenAt: at, CreateTime: at,
		Items: []meal.FoodItem{{Name: item, Nutrients: meal.Nutrients{Calories: 100}}},
		Total: meal.Nutrients{Calories: 100},
	}
}

// ordinalPrompt 用規劃器自己的讀取與組字產生提示詞；讀取端不比對 userID.
func ordinalPrompt(t *testing.T, meals []meal.Meal) (recs *editRecords, prompt string) {
	t.Helper()
	a, _ := plannerAssistant(&fakeCompleter{}, meals, nil, true)
	a.now = ordinalNow
	recs, err := a.editRecords(context.Background(), "U1", ordinalNow(), "第二餐拿掉")
	if err != nil {
		t.Fatalf("editRecords: %v", err)
	}
	return recs, editPrompt(recs, ordinalNow(), "", "第二餐拿掉")
}

// lineWith 回傳唯一含 sub 的那一行.
func lineWith(t *testing.T, text, sub string) string {
	t.Helper()
	var found []string
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, sub) {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Fatalf("lines containing %q = %d, want 1:\n%s", sub, len(found), text)
	}
	return found[0]
}

var ordinalRe = regexp.MustCompile(`第 (\d+) 餐`)

func ordinalOf(t *testing.T, line string) string {
	t.Helper()
	m := ordinalRe.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("line has no meal ordinal: %q", line)
	}
	return m[1]
}

// [F1225-10] 規劃器編號表的「今天第 N 餐」與問答的分餐區塊是同一套編號.
func TestEditPromptUsesTodayOrdinals(t *testing.T) {
	t.Run("four meals out of order", func(t *testing.T) {
		meals := []meal.Meal{
			ordinalMeal("tea", "U1", "snack", "紅豆湯", ordinalAt(24, 15)),
			ordinalMeal("breakfast", "U1", "breakfast", "蛋餅", ordinalAt(24, 8)),
			ordinalMeal("dinner", "U1", "dinner", "火鍋", ordinalAt(24, 18)),
			ordinalMeal("lunch", "U1", "", "便當", ordinalAt(24, 12)), // 餐別空：由時間推
		}
		recs, prompt := ordinalPrompt(t, meals)
		if line := lineWith(t, prompt, "便當"); !strings.Contains(line, "｜今天第 2 餐 午餐 12:00｜品項1「便當」") {
			t.Errorf("lunch line = %q, want 今天第 2 餐 午餐 12:00 before the items", line)
		}
		block := todayMealsBlock(meals, ordinalAt(24, 0))
		if len(recs.meals) != len(meals) {
			t.Fatalf("table rows = %d, want %d", len(recs.meals), len(meals))
		}
		for i := range recs.meals {
			item := recs.meals[i].Items[0].Name
			row := lineWith(t, prompt, fmt.Sprintf("M%d ", i+1))
			if got, want := ordinalOf(t, row), ordinalOf(t, lineWith(t, block, item)); got != want {
				t.Errorf("meal %s: planner ordinal %s, question block ordinal %s", recs.meals[i].ID, got, want)
			}
		}
	})

	t.Run("two meals at the same time", func(t *testing.T) {
		later := ordinalMeal("later", "U1", "lunch", "後記的湯", ordinalAt(24, 12))
		later.CreateTime = ordinalAt(24, 14)
		earlier := ordinalMeal("earlier", "U1", "lunch", "先記的飯", ordinalAt(24, 12))
		earlier.CreateTime = ordinalAt(24, 13)
		_, prompt := ordinalPrompt(t, []meal.Meal{later, earlier})
		for item, want := range map[string]string{"先記的飯": "今天第 1 餐", "後記的湯": "今天第 2 餐"} {
			if line := lineWith(t, prompt, item); !strings.Contains(line, want) {
				t.Errorf("same-time meal %s: line = %q, want %s", item, line, want)
			}
		}
	})

	t.Run("meal without ID still takes a number", func(t *testing.T) {
		_, prompt := ordinalPrompt(t, []meal.Meal{
			ordinalMeal("", "U1", "breakfast", "蛋餅", ordinalAt(24, 8)),
			ordinalMeal("lunch", "U1", "lunch", "便當", ordinalAt(24, 12)),
		})
		if line := lineWith(t, prompt, "蛋餅"); strings.Contains(line, "第") {
			t.Errorf("meal without ID must not be tagged: %q", line)
		}
		if line := lineWith(t, prompt, "便當"); !strings.Contains(line, "今天第 2 餐") {
			t.Errorf("lunch line = %q, want 今天第 2 餐", line)
		}
	})
}

// [F1225-11] 今天超過編號表的 12 筆時，編號仍用今天全部的餐算，不位移.
func TestEditPromptOrdinalSurvivesTruncation(t *testing.T) {
	var meals []meal.Meal
	for n := 1; n <= 14; n++ {
		meals = append(meals, ordinalMeal(fmt.Sprintf("m%d", n), "U1", "snack", fmt.Sprintf("餅乾%02d", n), ordinalAt(24, 4+n)))
	}
	recs, prompt := ordinalPrompt(t, meals)
	if len(recs.meals) != editMealRows {
		t.Fatalf("table rows = %d, want %d", len(recs.meals), editMealRows)
	}
	for item, want := range map[string]string{"餅乾14": "今天第 14 餐", "餅乾03": "今天第 3 餐"} {
		if line := lineWith(t, prompt, item); !strings.Contains(line, want) {
			t.Errorf("%s: line = %q, want %s", item, line, want)
		}
	}
}

// [F1225-12] 只有今天的餐行有第幾餐；別人的紀錄不佔編號.
func TestEditPromptOrdinalOnlyForToday(t *testing.T) {
	t.Run("yesterday has no ordinal", func(t *testing.T) {
		_, prompt := ordinalPrompt(t, []meal.Meal{
			ordinalMeal("old", "U1", "dinner", "牛肉麵", ordinalAt(23, 19)),
			ordinalMeal("breakfast", "U1", "breakfast", "蛋餅", ordinalAt(24, 8)),
		})
		if line := lineWith(t, prompt, "牛肉麵"); strings.Contains(line, "第") {
			t.Errorf("yesterday line must not carry an ordinal: %q", line)
		}
		if line := lineWith(t, prompt, "蛋餅"); !strings.Contains(line, "今天第 1 餐") {
			t.Errorf("breakfast line = %q, want 今天第 1 餐", line)
		}
	})

	t.Run("another user's record", func(t *testing.T) {
		_, prompt := ordinalPrompt(t, []meal.Meal{
			ordinalMeal("theirs", "U2", "breakfast", "別人的粥", ordinalAt(24, 6)),
			ordinalMeal("mine", "U1", "breakfast", "蛋餅", ordinalAt(24, 8)),
		})
		if line := lineWith(t, prompt, "蛋餅"); !strings.Contains(line, "今天第 1 餐") {
			t.Errorf("own earliest meal line = %q, want 今天第 1 餐", line)
		}
		if strings.Contains(prompt, "別人的粥") {
			t.Errorf("another user's record leaked into the prompt:\n%s", prompt)
		}
	})
}

// [F1225-13] 規劃器說明：「第 N 餐」指今天第 N 餐而不是 M 代號；今天沒有那一餐就列候選.
func TestEditSystemPromptExplainsOrdinals(t *testing.T) {
	const want = "客人說「第二餐」「第 2 餐」時，沒有另外說是哪一天，就指編號表裡標「今天第 2 餐」的那一筆，不是 M 後面的數字；" +
		"今天沒有那一餐時 target 留空，把今天的餐列進 candidates。說的是別天的第幾餐時照那天由早到晚數。"
	if !strings.Contains(editSystemPrompt, want) {
		t.Errorf("editSystemPrompt is missing the meal ordinal rule %q", want)
	}
}
