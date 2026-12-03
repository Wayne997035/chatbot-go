package webhook

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"strings"
	"testing"
)

// [F1203-25] 25c 重訓三條寫入來源：AI 依組數估算 → estimate；使用者寫了總時間 → user；AI 失敗走組數退路 → estimate（Source=text）.
func TestStrengthDurationBasis(t *testing.T) {
	cases := []struct {
		name       string
		answers    []string
		wantBasis  string
		wantSource string
	}{
		{"AI 成功無 total_minutes", []string{strengthSampleAnswer}, workout.DurationBasisEstimate, workout.SourceAI},
		{
			"AI 成功帶 total_minutes:30",
			[]string{strings.Replace(strengthSampleAnswer, `"total_minutes":0`, `"total_minutes":30`, 1)},
			workout.DurationBasisUser, workout.SourceAI,
		},
		{"AI 失敗走組數退路", nil, workout.DurationBasisEstimate, workout.SourceText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStrengthFixture(t, tc.answers...)
			f.send(t, strengthSample)
			w := f.oneWorkout(t)
			if w.DurationBasis != tc.wantBasis {
				t.Errorf("DurationBasis = %q, want %q", w.DurationBasis, tc.wantBasis)
			}
			if w.Source != tc.wantSource {
				t.Errorf("Source = %q, want %q", w.Source, tc.wantSource)
			}
		})
	}
}

// [F1203-25] 25d 規則路徑與截圖：分鐘是使用者／App 給的 → user；距離換算出來的 → estimate；只有熱量 → 空.
func TestRuleWorkoutDurationBasis(t *testing.T) {
	cases := []struct {
		name      string
		act       func(t *testing.T, f *fitnessFixture)
		wantBasis string
	}{
		{"跑步 30 分鐘", func(t *testing.T, f *fitnessFixture) { f.say(t, "跑步 30 分鐘") }, workout.DurationBasisUser},
		{"跑步 5公里 距離推算分鐘", func(t *testing.T, f *fitnessFixture) { f.say(t, "跑步 5公里") }, workout.DurationBasisEstimate},
		{"截圖 DurationMin=40", func(_ *testing.T, f *fitnessFixture) {
			f.h.recordScreenshot(context.Background(), "U1", "tok", &nutrition.ExerciseReading{Activity: "跑步", DurationMin: 40, Calories: 300})
		}, workout.DurationBasisUser},
		{"截圖只有熱量", func(_ *testing.T, f *fitnessFixture) {
			f.h.recordScreenshot(context.Background(), "U1", "tok", &nutrition.ExerciseReading{Activity: "跑步", Calories: 300})
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFitnessFixture(t)
			tc.act(t, f)
			if len(f.workouts.Items) != 1 {
				t.Fatalf("workouts = %+v, want exactly 1", f.workouts.Items)
			}
			if got := f.workouts.Items[0].DurationBasis; got != tc.wantBasis {
				t.Errorf("DurationBasis = %q, want %q (workout %+v)", got, tc.wantBasis, f.workouts.Items[0])
			}
		})
	}
}
