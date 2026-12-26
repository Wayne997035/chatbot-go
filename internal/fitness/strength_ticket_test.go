package fitness

import "testing"

// [F1225-42] 「是不是重訓活動」先正規化再比對，與 NeedsStrengthAI 同一份判準.
func TestIsStrengthActivityNormalizes(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"ｒｏｗｉｎｇ 3組", true},
		{"rowing 3組", true},
		{"重訓 3組", true},
		{"跑步 3組", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := IsStrengthActivity(tt.text); got != tt.want {
			t.Errorf("IsStrengthActivity(%q) = %v, want %v", tt.text, got, tt.want)
		}
		if got := NeedsStrengthAI(tt.text); got != tt.want {
			t.Errorf("NeedsStrengthAI(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

// [F1225-43] 動作名去掉控制字元與隱形方向字元；換行與 Tab 照舊收成一格.
func TestExerciseNameStripsFormat(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"bidi override and NUL", "深\u202e蹲\x00 ", "深蹲"},
		{"newline and tab collapse", "深蹲\n\t硬舉", "深蹲 硬舉"},
		{"plain name unchanged", "臥推(上胸)", "臥推(上胸)"},
		{"only invisible characters", "\u200b\u202e\x01", fallbackExerciseName},
		{"hidden character inside a URL", "evil.\u200bcom", fallbackExerciseName},
		{"stripped before truncation", "\u200b一二三四五六七八九十一二三四五六七八九十", "一二三四五六七八九十一二三四五六七八九十"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanExerciseName(tt.in); got != tt.want {
				t.Errorf("cleanExerciseName(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// [F1225-44] AI 回的分鐘四捨五入為 0 時改用組數估算，不記 0 分鐘.
func TestTinyTotalMinutes(t *testing.T) {
	tests := []struct {
		name      string
		total     float64
		wantTotal float64
		wantFinal float64 // 0 = 用組數估算
	}{
		{"rounds to zero", 0.04, 0, 0},
		{"rounds up to 0.1", 0.05, 0.05, 0.1},
		{"normal value kept", 30, 30, 30},
		{"not stated", 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := parseStrengthAnswer(strengthAnswerJSON(t, map[string]any{
				"kind": "strength", "exercises": oneExercise(3), "total_minutes": tt.total,
			}))
			if res == nil {
				t.Fatal("answer rejected, want accepted")
			}
			if res.TotalMinutes != tt.wantTotal {
				t.Errorf("TotalMinutes = %v, want %v", res.TotalMinutes, tt.wantTotal)
			}
			est, ok := EstimateFromExercises(res.Exercises)
			if !ok || est.DurationMin <= 0 {
				t.Fatalf("precondition: estimate = %+v ok=%v", est, ok)
			}
			want := tt.wantFinal
			if want == 0 {
				want = est.DurationMin
			}
			if got := FinalMinutes(res, est); got != want {
				t.Errorf("FinalMinutes() = %v, want %v", got, want)
			}
		})
	}
}
