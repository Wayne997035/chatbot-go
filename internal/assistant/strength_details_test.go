package assistant

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/storage/database/workout"
	"strings"
	"testing"
	"time"
)

// [F1203-09] 問答讀今天的運動時帶出重訓動作明細；沒有明細的舊資料與 fitness.Describe 的輸出相同.
func TestTodayWorkoutsIncludesDetails(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	withDetails := workout.Workout{
		ID: "w1", UserID: "U1", Activity: "重訓", DurationMin: 9.5, Calories: 48, Source: workout.SourceAI, DoneAt: now,
		Details: []workout.Exercise{{Name: "上舉過肩", Sets: 2, Reps: 10, WeightKG: 5}},
	}
	legacy := workout.Workout{ID: "w2", UserID: "U1", Activity: "跑步", DurationMin: 30, DistanceKM: 5, Calories: 300, Source: workout.SourceText, DoneAt: now}
	old := workout.Workout{ID: "w3", UserID: "U1", Activity: "游泳", DurationMin: 20, Calories: 200, Source: workout.SourceText, DoneAt: now.Add(-48 * time.Hour)}

	got := todayWorkouts([]workout.Workout{withDetails, legacy, old}, now.Add(-time.Hour))

	if !strings.Contains(got, "上舉過肩 2組×10下") {
		t.Errorf("todayWorkouts must carry the exercise details, got %q", got)
	}
	if want := fitness.Describe(&legacy); !strings.Contains(got, want) {
		t.Errorf("a workout without details must read exactly like fitness.Describe (%q), got %q", want, got)
	}
	if strings.Contains(got, "游泳") {
		t.Errorf("a workout before the cutoff must not be listed, got %q", got)
	}
}
