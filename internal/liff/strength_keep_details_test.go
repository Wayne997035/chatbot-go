package liff

import (
	"chatbot-go/internal/storage/database/workout"
	"context"
	"net/http"
	"slices"
	"testing"
)

// [F1203-08] 守衛（只驗不改）：LIFF PUT 改運動分鐘後，重訓動作明細原封不動（A4：改分鐘後保留明細）.
// 它守的是 handler 的「next := *w 整筆複製」：誰改成只複製部分欄位，明細就會被洗掉，這支轉紅.
func TestPutWorkoutKeepsDetails(t *testing.T) {
	f := putWorkoutFixture(t)
	details := []workout.Exercise{
		{Name: "上舉過肩", Sets: 2, Reps: 10, WeightKG: 5},
		{Name: "划船", Sets: 2, Reps: 10, EachSide: true},
		{Name: "棒式", Seconds: 30},
	}
	f.workouts.Items[0].Details = slices.Clone(details)

	res := f.do(http.MethodPut, "/api/v1/me/workouts/w1", "good-U1", putWorkoutBody(t, 0, map[string]any{"durationMin": 45}))
	if res.Code != http.StatusOK {
		t.Fatalf("status %d: %s", res.Code, res.Body.String())
	}

	stored, err := f.workouts.FindByID(context.Background(), "U1", "w1")
	if err != nil || stored == nil {
		t.Fatalf("FindByID: %v %v", stored, err)
	}
	if stored.DurationMin != 45 {
		t.Errorf("duration = %v, want 45 (the edit must have been applied)", stored.DurationMin)
	}
	if !slices.Equal(stored.Details, details) {
		t.Errorf("Details = %+v, want them unchanged: %+v", stored.Details, details)
	}
}
