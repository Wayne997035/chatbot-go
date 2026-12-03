package liff

import (
	"chatbot-go/internal/storage/database/workout"
	"context"
	"net/http"
	"slices"
	"testing"
)

// [F1203-25] 25f LIFF PUT：分鐘改了來源變 user；只改熱量（分鐘同）來源不動；明細皆不變.
func TestPutWorkoutSetsUserBasisWhenDurationChanges(t *testing.T) {
	details := []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}, {Name: "棒式", Seconds: 30}}
	cases := []struct {
		name      string
		over      map[string]any
		wantMin   float64
		wantBasis string
	}{
		{"分鐘 30 改 45 → user", map[string]any{"durationMin": 45}, 45, workout.DurationBasisUser},
		{"只改熱量 分鐘同 → 仍 estimate", map[string]any{"calories": 400}, 30, workout.DurationBasisEstimate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := putWorkoutFixture(t)
			f.workouts.Items[0].Details = slices.Clone(details)
			f.workouts.Items[0].DurationBasis = workout.DurationBasisEstimate

			res := f.do(http.MethodPut, "/api/v1/me/workouts/w1", "good-U1", putWorkoutBody(t, 0, tc.over))
			if res.Code != http.StatusOK {
				t.Fatalf("status %d: %s", res.Code, res.Body.String())
			}
			stored, err := f.workouts.FindByID(context.Background(), "U1", "w1")
			if err != nil || stored == nil {
				t.Fatalf("FindByID: %v %v", stored, err)
			}
			if stored.DurationMin != tc.wantMin {
				t.Errorf("DurationMin = %v, want %v (the edit must have been applied)", stored.DurationMin, tc.wantMin)
			}
			if stored.DurationBasis != tc.wantBasis {
				t.Errorf("DurationBasis = %q, want %q", stored.DurationBasis, tc.wantBasis)
			}
			if !slices.Equal(stored.Details, details) {
				t.Errorf("Details = %+v, want unchanged %+v", stored.Details, details)
			}
		})
	}
}
