package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"math"
)

// MinutesPerSet [F1203-04] 每組算幾分鐘（含休息）.
const MinutesPerSet = 1.0

// StrengthEstimate [F1203-04] 依組數估算的結果.
// Sets 是已乘過單邊 ×2 的有效組數總和；Seconds 是秒數總和；DurationMin 是四捨五入到 0.1 的分鐘.
type StrengthEstimate struct {
	Sets        int
	Seconds     float64
	DurationMin float64
}

// maxStrengthMinutes 一次重訓紀錄分鐘數上限（組數估算與 AI 的 total_minutes 共用）.
const maxStrengthMinutes = 300

// 範圍常數（SA 設定的保守值）：超出任一個 = 整份結果作廢，不 clamp.
const (
	maxStrengthExercises = 20
	maxExerciseReps      = 500
	maxExerciseSeconds   = 3600
	maxExerciseWeightKG  = 500
	maxStrengthTotalSets = 100
)

// round1 四捨五入到 0.1.
func round1(x float64) float64 { return math.Round(x*10) / 10 }

// estimateMinutes 由有效總組數與總秒數算分鐘，並檢查分鐘與熱量範圍.
func estimateMinutes(sets int, seconds float64) (StrengthEstimate, bool) {
	if sets < 0 || sets > maxStrengthTotalSets || seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return StrengthEstimate{}, false
	}
	if sets == 0 && seconds == 0 {
		return StrengthEstimate{}, false
	}
	d := round1(float64(sets)*MinutesPerSet + seconds/60)
	if d <= 0 || d > maxStrengthMinutes || !Plausible(d, 0, StrengthCalories(d, 0)) {
		return StrengthEstimate{}, false
	}
	return StrengthEstimate{Sets: sets, Seconds: seconds, DurationMin: d}, true
}

// EstimateFromExercises [F1203-04] 由動作明細估算組數與分鐘。
// 每個動作的有效組數 = Sets（單邊 ×2）；沒寫組數只寫次數算 1 組；其餘 0 組。
// 範圍：動作數 1–20、Sets 0–30、Reps 0–500、Seconds 0–3600、WeightKG 0–500、總組數 ≤100、
// 分鐘 ≤300；任一超出、或組數與秒數全為 0 → ok=false.
// 只看動作，不看使用者寫的總時間（那由 StrengthResult.TotalMinutes 處理）.
func EstimateFromExercises(ex []workout.Exercise) (StrengthEstimate, bool) {
	if len(ex) < 1 || len(ex) > maxStrengthExercises {
		return StrengthEstimate{}, false
	}
	sets := 0
	seconds := 0.0
	for i := range ex {
		e := &ex[i]
		if !exerciseInRange(e) {
			return StrengthEstimate{}, false
		}
		sets += effectiveSets(e)
		seconds += float64(e.Seconds)
	}
	return estimateMinutes(sets, seconds)
}

// exerciseInRange 單一動作的數值都在範圍內（負數、NaN 都不算）.
func exerciseInRange(e *workout.Exercise) bool {
	return e.Sets >= 0 && e.Sets <= maxExerciseSets &&
		e.Reps >= 0 && e.Reps <= maxExerciseReps &&
		e.Seconds >= 0 && e.Seconds <= maxExerciseSeconds &&
		e.WeightKG >= 0 && e.WeightKG <= maxExerciseWeightKG
}

// effectiveSets 單一動作的有效組數：Sets（單邊 ×2）；沒寫組數只寫次數（沒有秒數）算 1 組.
func effectiveSets(e *workout.Exercise) int {
	eff := e.Sets
	if eff == 0 && e.Reps > 0 && e.Seconds == 0 {
		eff = 1
	}
	if e.EachSide {
		eff *= 2
	}
	return eff
}

// EstimateFromCount [F1203-04] 由規則退路數出的組數估算分鐘；Sets<=0、Sets>100、分鐘 >300 回 ok=false.
func EstimateFromCount(c SetCount) (StrengthEstimate, bool) {
	if c.Sets <= 0 {
		return StrengthEstimate{}, false
	}
	return estimateMinutes(c.Sets, c.Seconds)
}

// StrengthCalories [F1203-04] 重訓熱量（MET 5.0）；回傳值已四捨五入到整數，
// webhook 組直接填 Workout.Calories。weightKG<=0 用預設體重.
func StrengthCalories(durationMin, weightKG float64) float64 {
	return Burned(ActivityByName("重訓"), durationMin, 0, weightKG)
}
