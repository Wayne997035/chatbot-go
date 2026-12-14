package assistant

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/meal"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// capDayRecords 台北 2026-12-<day> 的 editMealRows 餐 + editWorkoutRows 運動（本人）.
func capDayRecords(day int) ([]meal.Meal, []workout.Workout) {
	var ms []meal.Meal
	for i := range editMealRows {
		ms = append(ms, meal.Meal{
			ID: fmt.Sprintf("m%d-%d", day, i), UserID: "U1", MealType: "lunch",
			EatenAt: time.Date(2026, 12, day, 8, i, 0, 0, nutrition.Taipei),
			Items:   []meal.FoodItem{{Name: "便當", Nutrients: meal.Nutrients{Calories: 600}}}, Total: meal.Nutrients{Calories: 600},
		})
	}
	var ws []workout.Workout
	for i := range editWorkoutRows {
		ws = append(ws, workout.Workout{
			ID: fmt.Sprintf("w%d-%d", day, i), UserID: "U1", Activity: "跑步", DurationMin: 30, DistanceKM: 5, Calories: 343,
			DoneAt: time.Date(2026, 12, day, 8, i, 0, 0, nutrition.Taipei),
		})
	}
	return ms, ws
}

var (
	capMealRow    = regexp.MustCompile(`(?m)^M\d+ (\d\d/\d\d) `)
	capWorkoutRow = regexp.MustCompile(`(?m)^W\d+ (\d\d/\d\d) `)
)

// capPrompt 放進這些天的紀錄、送出 text，回規劃器看到的 prompt.
func capPrompt(t *testing.T, days []int, text string) string {
	t.Helper()
	var ms []meal.Meal
	var ws []workout.Workout
	for _, d := range days {
		m, w := capDayRecords(d)
		ms, ws = append(ms, m...), append(ws, w...)
	}
	c := &fakeCompleter{answers: []string{`{"op":"none"}`}}
	a, _ := plannerAssistant(c, ms, ws, false)
	a.now = namedDayNow
	if _, err := a.PlanEdit(context.Background(), "U1", text); err != nil {
		t.Fatal(err)
	}
	if len(c.reqs) != 1 {
		t.Fatalf("planner calls = %d, want 1", len(c.reqs))
	}
	return c.reqs[0].Prompt
}

// [F1214-47] 指名日加讀的總額度：餐最多再加 editMealRows、運動最多再加 editWorkoutRows（不與近 7 天窗口共用），由新到舊補讀用完就停.
func TestEditPlannerNamedDayCap(t *testing.T) {
	t.Run("three named days stop at the quota newest first", func(t *testing.T) {
		p := capPrompt(t, []int{1, 2, 3}, "把 12/1、12/2、12/3 的紀錄都刪掉")
		meals, works := capMealRow.FindAllStringSubmatch(p, -1), capWorkoutRow.FindAllStringSubmatch(p, -1)
		if len(meals) != editMealRows || len(works) != editWorkoutRows {
			t.Fatalf("meal rows = %d workout rows = %d, want %d / %d", len(meals), len(works), editMealRows, editWorkoutRows)
		}
		for _, m := range append(meals, works...) {
			if m[1] != "12/03" {
				t.Errorf("row day = %s, want only 12/03 (newest day uses up the quota)", m[1])
			}
		}
	})
	t.Run("one named day", func(t *testing.T) {
		p := capPrompt(t, []int{3}, "把 12/3 的紀錄都刪掉")
		if n, w := len(capMealRow.FindAllString(p, -1)), len(capWorkoutRow.FindAllString(p, -1)); n != editMealRows || w != editWorkoutRows {
			t.Errorf("meal rows = %d workout rows = %d, want %d / %d", n, w, editMealRows, editWorkoutRows)
		}
	})
	t.Run("quota is on top of a full seven-day window", func(t *testing.T) {
		p := capPrompt(t, []int{14, 1, 2, 3}, "把 12/1、12/2、12/3 的紀錄都刪掉")
		n, w := len(capMealRow.FindAllString(p, -1)), len(capWorkoutRow.FindAllString(p, -1))
		if n != 2*editMealRows || w != 2*editWorkoutRows {
			t.Errorf("meal rows = %d workout rows = %d, want %d / %d (window + extra quota)", n, w, 2*editMealRows, 2*editWorkoutRows)
		}
		if !strings.Contains(p, "12/03 ") {
			t.Errorf("12/03 rows missing:\n%s", p)
		}
	})
}
