package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"strings"
	"testing"
)

// [F1203-21] FormatRecorded 約定：todayBurned < 0 = 今日合計讀不到，整行「今日運動共消耗」不印；>= 0 照印（含 0）.
func TestRecordedOmitsTodayLineWhenUnknown(t *testing.T) {
	w := &workout.Workout{Activity: "跑步", DurationMin: 30, Calories: 249}
	cases := []struct {
		name      string
		today     float64
		wantLine  bool
		wantExact string
	}{
		{"讀不到(-1)不印", -1, false, ""},
		{"負的小數也不印", -0.5, false, ""},
		{"0 照印", 0, true, "今日運動共消耗 0 大卡"},
		{"300 照印", 300, true, "今日運動共消耗 300 大卡"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatRecorded(w, 60, tc.today, false)
			if has := strings.Contains(got, "今日運動共消耗"); has != tc.wantLine {
				t.Errorf("line present = %v, want %v: %q", has, tc.wantLine, got)
			}
			if tc.wantExact != "" && !strings.Contains(got, tc.wantExact) {
				t.Errorf("missing %q in %q", tc.wantExact, got)
			}
			if !strings.HasPrefix(got, "✅ 已記錄：跑步 30 分鐘\n消耗約 249 大卡（以體重 60 公斤計算）") {
				t.Errorf("head changed: %q", got)
			}
			if !tc.wantLine && strings.HasSuffix(got, "\n") {
				t.Errorf("unknown total must not leave a trailing newline: %q", got)
			}
		})
	}
}
