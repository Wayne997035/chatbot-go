package nutrition

import (
	"testing"
	"time"
)

// [F1203-34] DayPrefix：今天空、昨天「昨天的」、前天「前天的」、更早與未來空；以台灣日期的差判斷，跨午夜也對.
func TestDayPrefix(t *testing.T) {
	now := time.Date(2026, 12, 3, 18, 10, 0, 0, Taipei)
	tests := []struct {
		name string
		at   time.Time
		want string
	}{
		{"same moment", now, ""},
		{"today morning", time.Date(2026, 12, 3, 0, 0, 0, 0, Taipei), ""},
		{"yesterday late night", time.Date(2026, 12, 2, 23, 59, 59, 0, Taipei), "昨天的"},
		{"yesterday same clock", now.AddDate(0, 0, -1), "昨天的"},
		{"day before yesterday", now.AddDate(0, 0, -2), "前天的"},
		{"three days ago", now.AddDate(0, 0, -3), ""},
		{"tomorrow", now.AddDate(0, 0, 1), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DayPrefix(tt.at, now); got != tt.want {
				t.Errorf("DayPrefix() = %q, want %q", got, tt.want)
			}
		})
	}
}
