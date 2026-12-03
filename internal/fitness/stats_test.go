package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"strings"
	"testing"
)

// [F1203-34] FormatRecordedAt：日期字接在「已記錄：」之後；空字串與 FormatRecorded 逐字相同；FormatStrengthReply 帶 DayLabel.
func TestFormatRecordedAtDayLabel(t *testing.T) {
	w := &workout.Workout{Activity: "跑步", DurationMin: 30, Calories: 249}
	if got, want := FormatRecordedAt(w, 60, 249, false, ""), FormatRecorded(w, 60, 249, false); got != want {
		t.Errorf("empty label must equal FormatRecorded:\n got: %q\nwant: %q", got, want)
	}
	got := FormatRecordedAt(w, 60, 249, false, "昨天的")
	if first, _, _ := strings.Cut(got, "\n"); first != "✅ 已記錄：昨天的跑步 30 分鐘" {
		t.Errorf("first line = %q, want 昨天的 label after the colon", first)
	}

	sw := &workout.Workout{Activity: "重訓", DurationMin: 9.5, Calories: 48}
	reply := FormatStrengthReply(StrengthReply{Workout: sw, WeightKG: 60, TodayBurned: 0, DayLabel: "前天的"})
	if first, _, _ := strings.Cut(reply, "\n"); first != "✅ 已記錄：前天的重訓 9.5 分鐘" {
		t.Errorf("strength first line = %q, want 前天的 label", first)
	}
	if plain := FormatStrengthReply(StrengthReply{Workout: sw, WeightKG: 60}); strings.Contains(plain, "的重訓") {
		t.Errorf("today's reply must not carry a day label: %q", plain)
	}
}
