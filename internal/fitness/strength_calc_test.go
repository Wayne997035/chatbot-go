package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"math"
	"testing"
)

// strengthSampleExercises 樣本句的四個動作：2 + 3 + 2×2（每側）= 9 組、30 秒.
func strengthSampleExercises() []workout.Exercise {
	return []workout.Exercise{
		{Name: "啞鈴上舉過肩", Sets: 2, Reps: 10, WeightKG: 5},
		{Name: "啞鈴過肩推舉", Sets: 3, Reps: 10, WeightKG: 5},
		{Name: "划船", Sets: 2, Reps: 10, EachSide: true},
		{Name: "棒式", Seconds: 30},
	}
}

// [F1203-04] 期望值來自決策 fcc94bee / c23eebd0：9 組 × 1 分鐘 + 30 秒 = 9.5 分；5.0×60×9.5/60 = 47.5 → 48；70 公斤 55.4 → 55.
func TestStrengthMinutesAndCalories(t *testing.T) {
	est, ok := EstimateFromExercises(strengthSampleExercises())
	if !ok {
		t.Fatal("sample exercises rejected")
	}
	want := StrengthEstimate{Sets: 9, Seconds: 30, DurationMin: 9.5}
	if est != want {
		t.Errorf("EstimateFromExercises(sample) = %+v, want %+v", est, want)
	}
	if got := StrengthCalories(9.5, 0); got != 48 {
		t.Errorf("StrengthCalories(9.5, 0) = %v, want 48", got)
	}
	if got := StrengthCalories(9.5, 70); got != 55 {
		t.Errorf("StrengthCalories(9.5, 70) = %v, want 55", got)
	}
	fromCount, ok := EstimateFromCount(SetCount{Sets: 9, Seconds: 30})
	if !ok || fromCount != want {
		t.Errorf("EstimateFromCount({9,30}) = %+v, %v; want %+v, true", fromCount, ok, want)
	}
	// 非整除的秒數要四捨五入到 0.1：3 組 + 45 秒 = 3.75 → 3.8.
	if e, ok := EstimateFromCount(SetCount{Sets: 3, Seconds: 45}); !ok || e.DurationMin != 3.8 {
		t.Errorf("EstimateFromCount({3,45}) = %+v, %v; want DurationMin 3.8", e, ok)
	}
}

// [F1203-04] 預設值與範圍.
func TestStrengthDefaultsAndBounds(t *testing.T) {
	// 湊出分鐘剛好 300 / 301：100 組 + 秒數.
	edge := func(lastSeconds int) []workout.Exercise {
		return []workout.Exercise{
			{Name: "a", Sets: 30, Seconds: 3600},
			{Name: "b", Sets: 30, Seconds: 3600},
			{Name: "c", Sets: 30, Seconds: 3600},
			{Name: "d", Sets: 10, Seconds: lastSeconds},
		}
	}
	tooManyExercises := make([]workout.Exercise, 21)
	for i := range tooManyExercises {
		tooManyExercises[i] = workout.Exercise{Name: "x", Sets: 1}
	}

	cases := []struct {
		name     string
		ex       []workout.Exercise
		wantOK   bool
		wantSets int
		wantMin  float64
	}{
		{"只寫次數算 1 組", []workout.Exercise{{Name: "伏地挺身", Reps: 20}}, true, 1, 1},
		{"只有秒數 0 組", []workout.Exercise{{Name: "棒式", Seconds: 90}}, true, 0, 1.5},
		{"單邊 3 組算 6 組", []workout.Exercise{{Name: "划船", Sets: 3, EachSide: true}}, true, 6, 6},
		{"分鐘剛好 300 收", edge(1200), true, 100, 300},
		{"空切片", nil, false, 0, 0},
		{"全 0 的動作", []workout.Exercise{{Name: "x"}}, false, 0, 0},
		{"總組數 101", []workout.Exercise{{Name: "a", Sets: 30}, {Name: "b", Sets: 30}, {Name: "c", Sets: 30}, {Name: "d", Sets: 11}}, false, 0, 0},
		{"分鐘 301", edge(1260), false, 0, 0},
		{"動作數 21", tooManyExercises, false, 0, 0},
		{"單動作組數 31", []workout.Exercise{{Name: "a", Sets: 31}}, false, 0, 0},
		{"次數 501", []workout.Exercise{{Name: "a", Sets: 1, Reps: 501}}, false, 0, 0},
		{"秒數 3601", []workout.Exercise{{Name: "a", Seconds: 3601}}, false, 0, 0},
		{"重量 501", []workout.Exercise{{Name: "a", Sets: 1, WeightKG: 501}}, false, 0, 0},
		{"負的組數", []workout.Exercise{{Name: "a", Sets: -1, Reps: 5}}, false, 0, 0},
		{"重量 NaN", []workout.Exercise{{Name: "a", Sets: 1, WeightKG: math.NaN()}}, false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			est, ok := EstimateFromExercises(tc.ex)
			if ok != tc.wantOK {
				t.Fatalf("EstimateFromExercises ok = %v (%+v), want %v", ok, est, tc.wantOK)
			}
			if ok && (est.Sets != tc.wantSets || est.DurationMin != tc.wantMin) {
				t.Errorf("EstimateFromExercises = %+v, want sets %d, minutes %v", est, tc.wantSets, tc.wantMin)
			}
		})
	}

	countCases := []struct {
		name   string
		c      SetCount
		wantOK bool
	}{
		{"0 組", SetCount{Sets: 0}, false},
		{"101 組", SetCount{Sets: 101}, false},
		{"100 組 + 12000 秒 = 300 分", SetCount{Sets: 100, Seconds: 12000}, true},
		{"100 組 + 12060 秒 = 301 分", SetCount{Sets: 100, Seconds: 12060}, false},
		{"負秒數", SetCount{Sets: 3, Seconds: -5}, false},
	}
	for _, tc := range countCases {
		t.Run("count "+tc.name, func(t *testing.T) {
			if _, ok := EstimateFromCount(tc.c); ok != tc.wantOK {
				t.Errorf("EstimateFromCount(%+v) ok = %v, want %v", tc.c, ok, tc.wantOK)
			}
		})
	}
}
