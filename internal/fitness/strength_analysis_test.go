package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"strings"
	"testing"
	"unicode/utf8"
)

// [F1203-45] 分析用明細帶重量：「名稱 N組×R下 @W 公斤」，單邊維持「左右各」，括號內超過 120 字以「…」收尾且不切半字.
func TestDescribeForAnalysisIncludesWeight(t *testing.T) {
	long := make([]workout.Exercise, 0, 30)
	for range 30 {
		long = append(long, workout.Exercise{Name: "啞鈴上舉過肩", Sets: 3, Reps: 10, WeightKG: 12.5})
	}
	tests := []struct {
		name    string
		w       *workout.Workout
		want    []string
		notWant []string
		exact   string
	}{
		{
			name: "weight and each side",
			w: &workout.Workout{Activity: "重訓", DurationMin: 10, Details: []workout.Exercise{
				{Name: "深蹲", Sets: 3, Reps: 10, WeightKG: 40},
				{Name: "弓步", Sets: 2, EachSide: true},
			}},
			want: []string{"重訓 10 分鐘", "深蹲 3組×10下 @40 公斤", "弓步 左右各2組"},
			// 沒有重量的動作不能印出 @0 公斤.
			notWant: []string{"@0", "弓步 左右各2組 @"},
		},
		{
			name:  "decimal weight",
			w:     &workout.Workout{Activity: "重訓", DurationMin: 5, Details: []workout.Exercise{{Name: "臥推", Sets: 4, Reps: 8, WeightKG: 22.5}}},
			want:  []string{"臥推 4組×8下 @22.5 公斤"},
			exact: "重訓 5 分鐘（臥推 4組×8下 @22.5 公斤）",
		},
		{
			name:  "no details is the plain description",
			w:     &workout.Workout{Activity: "跑步", DurationMin: 30, DistanceKM: 5},
			exact: "跑步 30 分鐘・5 公里",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DescribeForAnalysis(tt.w)
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in %q", want, got)
				}
			}
			for _, bad := range tt.notWant {
				if strings.Contains(got, bad) {
					t.Errorf("must not contain %q: %q", bad, got)
				}
			}
			if tt.exact != "" && got != tt.exact {
				t.Errorf("got %q, want %q", got, tt.exact)
			}
		})
	}

	t.Run("truncates at 120 runes with an ellipsis and never splits a rune", func(t *testing.T) {
		got := DescribeForAnalysis(&workout.Workout{Activity: "重訓", DurationMin: 30, Details: long})
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8 after truncation: %q", got)
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(got, "重訓 30 分鐘（"), "）")
		if n := utf8.RuneCountInString(inner); n != maxDetailRunes {
			t.Errorf("inner = %d runes, want exactly %d", n, maxDetailRunes)
		}
		if !strings.HasSuffix(inner, "…") {
			t.Errorf("truncated detail must end with an ellipsis: %q", inner)
		}
	})
}
