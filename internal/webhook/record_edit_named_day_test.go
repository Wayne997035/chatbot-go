package webhook

import (
	"chatbot-go/internal/nutrition"
	"testing"
	"time"
)

// [F1214-29] 近 7 天全空、只有 12/3（11 天前）一筆運動：句子指名 12/3 才算有可改紀錄；沒指名、或指名的那天沒有紀錄 → 沒有.
func TestHasEditableRecordsNamedDay(t *testing.T) {
	f := newEditFixture(t)
	f.setNow(time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei))
	f.seedWorkout(t, time.Date(2026, 12, 3, 8, 0, 0, 0, nutrition.Taipei))

	tests := []struct {
		name string
		user string
		text string
		want bool
	}{
		{"named day with a record", "U1", "把 12/3 的跑步刪掉", true},
		{"no date keeps the seven-day window", "U1", "把跑步刪掉", false},
		{"empty text (fix-this keyword path)", "U1", "", false},
		{"named day without a record", "U1", "把 12/4 的跑步刪掉", false},
		{"older than 14 days is not read", "U1", "把 11/20 的跑步刪掉", false},
		{"another user's record does not count", "U2", "把 12/3 的跑步刪掉", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := f.h.hasEditableRecords(t.Context(), tt.user, tt.text); got != tt.want {
				t.Errorf("hasEditableRecords(%q, %q) = %v, want %v", tt.user, tt.text, got, tt.want)
			}
		})
	}
}
