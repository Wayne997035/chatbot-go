package recordedit

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"slices"
	"testing"
	"time"
)

// [F1203-25] 25e 聊天改分鐘（ApplyWorkout）：分鐘改了來源變 user；分鐘沒變（只改時間點）來源不動；明細皆不變.
func TestApplyWorkoutSetsUserBasisWhenDurationChanges(t *testing.T) {
	details := []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}, {Name: "棒式", Seconds: 30}}
	newDoneAt := time.Date(2026, 11, 18, 19, 0, 0, 0, nutrition.Taipei)
	cases := []struct {
		name      string
		proposal  WorkoutResult
		wantMin   float64
		wantBasis string
	}{
		{"分鐘 9.5 改 45 → user", WorkoutResult{DurationMin: 45, Calories: 400, DoneAt: newDoneAt}, 45, workout.DurationBasisUser},
		{"只改 DoneAt 分鐘仍 9.5 → 仍 estimate", WorkoutResult{DurationMin: 9.5, Calories: 48, DoneAt: newDoneAt}, 9.5, workout.DurationBasisEstimate},
		{"分鐘改小 9.5 改 5 → user", WorkoutResult{DurationMin: 5, Calories: 25, DoneAt: newDoneAt}, 5, workout.DurationBasisUser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &workout.Workout{
				ID: "w-1", UserID: "U1", Activity: "重訓", DurationMin: 9.5, Calories: 48, Source: workout.SourceAI,
				Details: slices.Clone(details), DurationBasis: workout.DurationBasisEstimate,
				DoneAt: time.Date(2026, 11, 17, 7, 30, 0, 0, nutrition.Taipei),
			}
			res := tc.proposal
			p := &Proposal{Kind: KindWorkout, Op: OpSetWorkout, Workout: &res}
			if err := p.ApplyWorkout(w); err != nil {
				t.Fatal(err)
			}
			if w.DurationMin != tc.wantMin {
				t.Errorf("DurationMin = %v, want %v (the edit must have been applied)", w.DurationMin, tc.wantMin)
			}
			if w.DurationBasis != tc.wantBasis {
				t.Errorf("DurationBasis = %q, want %q", w.DurationBasis, tc.wantBasis)
			}
			if !slices.Equal(w.Details, details) {
				t.Errorf("Details = %+v, want unchanged %+v", w.Details, details)
			}
		})
	}
}
