package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"testing"
)

// [F1203-41] TestFinalMinutes 使用者寫了總時間照寫（四捨五入到 0.1）；沒寫才用依組數估算.
// 「無總時間」列只用純計次動作（3 組 10 下 → 3 組 × 1 分鐘 = 3.0）.
func TestFinalMinutes(t *testing.T) {
	tests := []struct {
		name string
		res  StrengthResult
		est  StrengthEstimate
		want float64
	}{
		{"user total minutes wins over estimate", StrengthResult{TotalMinutes: 30}, StrengthEstimate{DurationMin: 3}, 30},
		{"user total rounded to one decimal", StrengthResult{TotalMinutes: 12.34}, StrengthEstimate{DurationMin: 3}, 12.3},
		{"user total rounds half up", StrengthResult{TotalMinutes: 12.35}, StrengthEstimate{DurationMin: 3}, 12.4},
		{"no total uses estimate", StrengthResult{}, StrengthEstimate{Sets: 3, DurationMin: 3}, 3},
		{"zero total uses estimate", StrengthResult{TotalMinutes: 0}, StrengthEstimate{Sets: 9, DurationMin: 9.5}, 9.5},
		{"negative total is not a user total", StrengthResult{TotalMinutes: -5}, StrengthEstimate{DurationMin: 4}, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FinalMinutes(&tt.res, tt.est); got != tt.want {
				t.Errorf("FinalMinutes() = %v, want %v", got, tt.want)
			}
		})
	}
}

// [F1203-41] 無總時間列用真的估算函式推：純計次 {Sets:3,Reps:10} → 3.0，與 FinalMinutes 串起來.
func TestFinalMinutesWithRealEstimate(t *testing.T) {
	est, ok := EstimateFromExercises([]workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}})
	if !ok {
		t.Fatal("estimate must succeed")
	}
	if got := FinalMinutes(&StrengthResult{}, est); got != 3.0 {
		t.Errorf("FinalMinutes() = %v, want 3.0", got)
	}
}
