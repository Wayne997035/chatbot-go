package nutrition

import (
	"testing"
	"time"
)

// [F1203-34][F1214-17] DayPrefix：今天空、不是今天的一律寫日期「M/D 的」、未來空；以台灣日期的差判斷，跨午夜也對.
func TestDayPrefix(t *testing.T) {
	now := time.Date(2026, 12, 3, 18, 10, 0, 0, Taipei)
	tests := []struct {
		name string
		at   time.Time
		want string
	}{
		{"same moment", now, ""},
		{"today morning", time.Date(2026, 12, 3, 0, 0, 0, 0, Taipei), ""},
		{"yesterday late night", time.Date(2026, 12, 2, 23, 59, 59, 0, Taipei), "12/2 的"},
		{"yesterday same clock", now.AddDate(0, 0, -1), "12/2 的"},
		{"day before yesterday", now.AddDate(0, 0, -2), "12/1 的"},
		{"three days ago", now.AddDate(0, 0, -3), "11/30 的"},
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

// [F1214-17] 不是今天的紀錄一律寫日期（昨天、前天也是），今天與未來空字串；單位數月份不補零.
func TestDayPrefixWritesDate(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, Taipei)
	tests := []struct {
		name string
		now  time.Time
		at   time.Time
		want string
	}{
		{"yesterday", now, now.AddDate(0, 0, -1), "12/13 的"},
		{"two days ago", now, now.AddDate(0, 0, -2), "12/12 的"},
		{"five days ago", now, now.AddDate(0, 0, -5), "12/9 的"},
		{"today", now, now, ""},
		{"tomorrow", now, now.AddDate(0, 0, 1), ""},
		{"single digit month is not zero padded", time.Date(2026, 3, 3, 12, 0, 0, 0, Taipei), time.Date(2026, 3, 2, 8, 0, 0, 0, Taipei), "3/2 的"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DayPrefix(tt.at, tt.now); got != tt.want {
				t.Errorf("DayPrefix() = %q, want %q", got, tt.want)
			}
		})
	}
}
