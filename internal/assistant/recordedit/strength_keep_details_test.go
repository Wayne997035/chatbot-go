package recordedit

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"slices"
	"testing"
	"time"
)

// [F1203-08] 守衛（只驗不改）：聊天改紀錄（ApplyWorkout）改分鐘後，重訓動作明細原封不動（A4）.
// 它守的是 ApplyWorkout 只逐欄位寫時長、距離、熱量、DoneAt：改成整筆覆寫，明細就會被洗掉，這支轉紅.
func TestApplyWorkoutKeepsDetails(t *testing.T) {
	details := []workout.Exercise{
		{Name: "上舉過肩", Sets: 2, Reps: 10, WeightKG: 5},
		{Name: "划船", Sets: 2, Reps: 10, EachSide: true},
		{Name: "棒式", Seconds: 30},
	}
	w := run20()
	w.Details = slices.Clone(details)
	at := time.Date(2026, 11, 16, 19, 0, 0, 0, nutrition.Taipei)
	p := &Proposal{Kind: KindWorkout, Op: OpSetWorkout, Workout: &WorkoutResult{DurationMin: 45, DistanceKM: 0, Calories: 400, DoneAt: at}}

	if err := p.ApplyWorkout(w); err != nil {
		t.Fatal(err)
	}

	if w.DurationMin != 45 {
		t.Errorf("duration = %v, want 45 (the edit must have been applied)", w.DurationMin)
	}
	if !slices.Equal(w.Details, details) {
		t.Errorf("Details = %+v, want them unchanged: %+v", w.Details, details)
	}
}
