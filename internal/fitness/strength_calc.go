package fitness

import "chatbot-go/internal/storage/database/workout"

// MinutesPerSet [F1203-04] 每組算幾分鐘（含休息）.
const MinutesPerSet = 1.0

// StrengthEstimate [F1203-04] 依組數估算的結果.
// Sets 是已乘過單邊 ×2 的有效組數總和；Seconds 是秒數總和；DurationMin 是四捨五入到 0.1 的分鐘.
type StrengthEstimate struct {
	Sets        int
	Seconds     float64
	DurationMin float64
}

// EstimateFromExercises [F1203-04] 由動作明細估算組數與分鐘；契約批 stub，回 ok=false.
func EstimateFromExercises(ex []workout.Exercise) (StrengthEstimate, bool) {
	return StrengthEstimate{}, false
}

// EstimateFromCount [F1203-04] 由規則退路數出的組數估算分鐘；契約批 stub，回 ok=false.
func EstimateFromCount(c SetCount) (StrengthEstimate, bool) { return StrengthEstimate{}, false }

// StrengthCalories [F1203-04] 重訓熱量（MET 5.0）；回傳值 MUST 已四捨五入到整數，
// webhook 組直接填 Workout.Calories。契約批 stub，回 0.
func StrengthCalories(durationMin, weightKG float64) float64 { return 0 }
