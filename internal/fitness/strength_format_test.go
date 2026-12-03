package fitness

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func strengthSampleWorkout() *workout.Workout {
	return &workout.Workout{
		Activity: "重訓", DurationMin: 9.5, Calories: 48, Source: workout.SourceAI,
		Details: strengthSampleExercises(),
	}
}

// [F1203-07] 回覆格式：樣本逐字、退路、使用者寫了總時間、5000 字上限、只有秒數.
func TestStrengthReplyFitsLineLimitAndSampleVerbatim(t *testing.T) {
	const comment = "這次練到肩膀與背部，整體量中等，下次可以把重量慢慢加上去。"
	est := &StrengthEstimate{Sets: 9, Seconds: 30, DurationMin: 9.5}

	t.Run("sample", func(t *testing.T) {
		got := FormatStrengthReply(StrengthReply{Workout: strengthSampleWorkout(), TodayBurned: 48, Estimate: est, Comment: comment})
		want := "✅ 已記錄：重訓 9.5 分鐘\n" +
			"・啞鈴上舉過肩 2 組 × 10 下（5 公斤）\n" +
			"・啞鈴過肩推舉 3 組 × 10 下（5 公斤）\n" +
			"・划船 左右各 2 組 × 10 下\n" +
			"・棒式 30 秒\n" +
			"依組數估算：9 組 × 1 分鐘（每組含休息）＋ 30 秒 ＝ 9.5 分鐘\n" +
			"消耗約 48 大卡（以 60 公斤估算，輸入「體重 70」可更準確）\n" +
			"今日運動共消耗 48 大卡\n\n" +
			"💬 " + comment
		if got != want {
			t.Errorf("sample reply mismatch\n got: %q\nwant: %q", got, want)
		}
	})

	t.Run("sample with weight", func(t *testing.T) {
		w := strengthSampleWorkout()
		w.Calories = 55
		got := FormatStrengthReply(StrengthReply{Workout: w, WeightKG: 70, TodayBurned: 55, Estimate: est})
		if !strings.Contains(got, "消耗約 55 大卡（以體重 70 公斤計算）") || strings.Contains(got, "💬") {
			t.Errorf("weighted reply unexpected: %q", got)
		}
	})

	t.Run("fallback", func(t *testing.T) {
		w := strengthSampleWorkout()
		w.Details = nil
		got := FormatStrengthReply(StrengthReply{Workout: w, TodayBurned: 48, Estimate: est, Fallback: true, Comment: comment})
		for _, want := range []string{"AI 暫時無法分析，先依組數記 9.5 分鐘", "依組數估算：9 組", "今日運動共消耗 48 大卡"} {
			if !strings.Contains(got, want) {
				t.Errorf("fallback reply lacks %q: %q", want, got)
			}
		}
		if strings.Contains(got, "💬") || strings.Contains(got, "・") {
			t.Errorf("fallback reply must have no comment or exercise lines: %q", got)
		}
		lines := strings.Split(got, "\n")
		if len(lines) < 3 || lines[1] != "AI 暫時無法分析，先依組數記 9.5 分鐘" {
			t.Errorf("fallback line 2 = %q", lines[1])
		}
	})

	t.Run("fallback even with details present", func(t *testing.T) {
		got := FormatStrengthReply(StrengthReply{Workout: strengthSampleWorkout(), TodayBurned: 48, Estimate: est, Fallback: true})
		if strings.Contains(got, "・") {
			t.Errorf("fallback must not list exercises: %q", got)
		}
	})

	t.Run("total-minutes", func(t *testing.T) {
		got := FormatStrengthReply(StrengthReply{Workout: strengthSampleWorkout(), TodayBurned: 48, Estimate: nil, Comment: comment})
		if strings.Contains(got, "依組數估算") || strings.Contains(got, "依秒數估算") {
			t.Errorf("total-minutes reply must not carry the estimate line: %q", got)
		}
		if !strings.Contains(got, "・棒式 30 秒") || !strings.Contains(got, "💬 "+comment) {
			t.Errorf("total-minutes reply lacks exercise lines or comment: %q", got)
		}
	})

	t.Run("seconds-only", func(t *testing.T) {
		w := &workout.Workout{Activity: "重訓", DurationMin: 1.5, Calories: 8, Details: []workout.Exercise{{Name: "棒式", Seconds: 90}}}
		got := FormatStrengthReply(StrengthReply{Workout: w, TodayBurned: 8, Estimate: &StrengthEstimate{Sets: 0, Seconds: 90, DurationMin: 1.5}})
		if !strings.Contains(got, "依秒數估算：90 秒 ＝ 1.5 分鐘") || strings.Contains(got, "0 組") {
			t.Errorf("seconds-only reply unexpected: %q", got)
		}
	})

	t.Run("limit", func(t *testing.T) {
		const total = 200
		longComment := strings.Repeat("評", 150)
		details := make([]workout.Exercise, total)
		for i := range details {
			details[i] = workout.Exercise{Name: strings.Repeat("😀", 20), Sets: 1, Reps: 10}
		}
		w := &workout.Workout{Activity: "重訓", DurationMin: 30, Calories: 150, Details: details}
		got := FormatStrengthReply(StrengthReply{Workout: w, TodayBurned: 150, Estimate: &StrengthEstimate{Sets: 100, DurationMin: 100}, Comment: longComment})
		if n := nutrition.LineTextLen(got); n > 5000 {
			t.Errorf("LineTextLen(reply) = %d, want <= 5000", n)
		}
		if !strings.Contains(got, "💬 "+longComment) {
			t.Error("comment line was cut off")
		}
		m := regexp.MustCompile(`…還有 (\d+) 個動作未列出`).FindStringSubmatch(got)
		if m == nil {
			t.Fatal("reply lacks the omitted-exercises line")
		}
		omitted, err := strconv.Atoi(m[1])
		if err != nil || omitted < 1 {
			t.Fatalf("omitted = %q", m[1])
		}
		if listed := strings.Count(got, "・"); listed+omitted != total {
			t.Errorf("listed %d + omitted %d != %d", listed, omitted, total)
		}
	})

	t.Run("under limit lists all", func(t *testing.T) {
		details := make([]workout.Exercise, 20)
		for i := range details {
			details[i] = workout.Exercise{Name: strings.Repeat("😀", 20), Sets: 1, Reps: 10}
		}
		w := &workout.Workout{Activity: "重訓", DurationMin: 20, Calories: 100, Details: details}
		got := FormatStrengthReply(StrengthReply{Workout: w, TodayBurned: 100, Estimate: &StrengthEstimate{Sets: 20, DurationMin: 20}})
		if strings.Contains(got, "…還有") || strings.Count(got, "・") != 20 {
			t.Errorf("expected all 20 lines and no omitted marker, got %d lines: %q", strings.Count(got, "・"), got)
		}
	})
}

func detailsWorkout(ex ...workout.Exercise) *workout.Workout {
	return &workout.Workout{Activity: "重訓", DurationMin: 9.5, Details: ex}
}

// detailsInner 取出 DescribeWithDetails 括號內的字串.
func detailsInner(w *workout.Workout) string {
	got := DescribeWithDetails(w)
	return strings.TrimSuffix(strings.TrimPrefix(got, Describe(w)+"（"), "）")
}

// [F1203-09] 問答用的明細描述.
func TestDescribeWithDetailsOutput(t *testing.T) {
	t.Run("sets and reps without weight", func(t *testing.T) {
		got := DescribeWithDetails(detailsWorkout(workout.Exercise{Name: "上舉過肩", Sets: 2, Reps: 10, WeightKG: 5}))
		if want := "重訓 9.5 分鐘（上舉過肩 2組×10下）"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("each side", func(t *testing.T) {
		got := DescribeWithDetails(detailsWorkout(workout.Exercise{Name: "划船", Sets: 2, Reps: 10, EachSide: true}))
		if !strings.Contains(got, "划船 左右各2組×10下") {
			t.Errorf("got %q", got)
		}
	})
	t.Run("seconds only and joined", func(t *testing.T) {
		got := DescribeWithDetails(detailsWorkout(workout.Exercise{Name: "深蹲", Sets: 3, Reps: 8}, workout.Exercise{Name: "棒式", Seconds: 30}))
		if want := "重訓 9.5 分鐘（深蹲 3組×8下、棒式 30秒）"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("no details equals Describe", func(t *testing.T) {
		for _, w := range []*workout.Workout{detailsWorkout(), {Activity: "跑步", DurationMin: 30, DistanceKM: 5}} {
			if got, want := DescribeWithDetails(w), Describe(w); got != want {
				t.Errorf("got %q, want Describe %q", got, want)
			}
		}
	})
	t.Run("over 120 runes truncated with ellipsis", func(t *testing.T) {
		ex := make([]workout.Exercise, 30)
		for i := range ex {
			ex[i] = workout.Exercise{Name: fmt.Sprintf("動作%02d", i), Sets: 3, Reps: 10}
		}
		inner := detailsInner(detailsWorkout(ex...))
		if n := len([]rune(inner)); n != 120 {
			t.Errorf("inner rune len = %d, want exactly 120 (truncated)", n)
		}
		if !strings.HasSuffix(inner, "…") {
			t.Errorf("inner %q must end with …", inner)
		}
	})
	t.Run("exactly 120 runes kept as is", func(t *testing.T) {
		// 名稱 117 字 + 「 3組」3 字 = 120 字，不截斷.
		inner := detailsInner(detailsWorkout(workout.Exercise{Name: strings.Repeat("字", 117), Sets: 3}))
		if n := len([]rune(inner)); n != 120 || strings.HasSuffix(inner, "…") {
			t.Errorf("inner = %q (%d runes), want 120 runes untouched", inner, n)
		}
	})
}

// [F1203-30] 回覆動作行：計時動作只印每組秒數（含組數與左右各），不再出現「1 組」或「＋ N 秒」.
func TestExerciseLineTimed(t *testing.T) {
	cases := []struct {
		name string
		e    workout.Exercise
		want string
	}{
		{"沒寫組數", workout.Exercise{Name: "棒式", Seconds: 30}, "・棒式 30 秒"},
		{"AI 回 1 組", workout.Exercise{Name: "棒式", Sets: 1, Seconds: 30}, "・棒式 30 秒"},
		{"左右各單組", workout.Exercise{Name: "單腳站立", Sets: 1, Seconds: 30, EachSide: true}, "・單腳站立 左右各 30 秒"},
		{"3 組", workout.Exercise{Name: "棒式", Sets: 3, Seconds: 30}, "・棒式 3 組 × 30 秒"},
		{"左右各 3 組", workout.Exercise{Name: "單腳站立", Sets: 3, Seconds: 30, EachSide: true}, "・單腳站立 左右各 3 組 × 30 秒"},
		{"計時加重量保留重量", workout.Exercise{Name: "負重棒式", Sets: 2, Seconds: 30, WeightKG: 10}, "・負重棒式 2 組 × 30 秒（10 公斤）"},
		{"計次加秒數維持現行格式", workout.Exercise{Name: "x", Sets: 3, Reps: 10, Seconds: 5}, "・x 3 組 × 10 下 ＋ 5 秒"},
		{"計次不受影響", workout.Exercise{Name: "深蹲", Sets: 3, Reps: 10, WeightKG: 20}, "・深蹲 3 組 × 10 下（20 公斤）"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := exerciseLine(&tc.e); got != tc.want {
				t.Errorf("exerciseLine(%+v) = %q, want %q", tc.e, got, tc.want)
			}
		})
	}
}

// [F1203-30] 問答明細：計時動作「棒式 30秒」「棒式 3組×30秒」，不得「3組＋30秒」.
func TestDetailItemTimed(t *testing.T) {
	cases := []struct {
		name string
		e    workout.Exercise
		want string
	}{
		{"沒寫組數", workout.Exercise{Name: "棒式", Seconds: 30}, "棒式 30秒"},
		{"AI 回 1 組", workout.Exercise{Name: "棒式", Sets: 1, Seconds: 30}, "棒式 30秒"},
		{"3 組", workout.Exercise{Name: "棒式", Sets: 3, Seconds: 30}, "棒式 3組×30秒"},
		{"左右各 3 組", workout.Exercise{Name: "單腳站立", Sets: 3, Seconds: 30, EachSide: true}, "單腳站立 左右各3組×30秒"},
		{"左右各單組", workout.Exercise{Name: "單腳站立", Seconds: 30, EachSide: true}, "單腳站立 左右各30秒"},
		{"計次加秒數維持現行", workout.Exercise{Name: "x", Sets: 3, Reps: 10, Seconds: 5}, "x 3組×10下＋5秒"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detailItem(&tc.e); got != tc.want {
				t.Errorf("detailItem(%+v) = %q, want %q", tc.e, got, tc.want)
			}
		})
	}
	w := &workout.Workout{Activity: "重訓", DurationMin: 1.5, Details: []workout.Exercise{{Name: "棒式", Sets: 3, Seconds: 30}}}
	if got := DescribeWithDetails(w); !strings.Contains(got, "（棒式 3組×30秒）") || strings.Contains(got, "＋30秒") {
		t.Errorf("DescribeWithDetails = %q, want it to contain （棒式 3組×30秒） and no ＋30秒", got)
	}
}
