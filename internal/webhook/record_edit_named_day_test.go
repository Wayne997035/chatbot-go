package webhook

import (
	"chatbot-go/internal/nutrition"
	"strings"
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

// [F1214-46] 找指名日前先 CleanQuestion（與 PlanEdit 同一個函式）：500 字截斷之後的日期不算、控制字元拆開的日期算.
func TestHasEditableRecordsCleanedText(t *testing.T) {
	f := newEditFixture(t)
	f.setNow(time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei))
	f.seedWorkout(t, time.Date(2026, 12, 1, 8, 0, 0, 0, nutrition.Taipei))

	tests := []struct {
		name string
		text string
		want bool
	}{
		{"date after the 500-rune cut is not seen by the planner", "把" + strings.Repeat("字", 500) + "12/1 的晚餐刪掉", false},
		{"control char split date is read after cleaning", "把 12/\x01" + "1 的晚餐刪掉", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := f.h.hasEditableRecords(t.Context(), "U1", tt.text); got != tt.want {
				t.Errorf("hasEditableRecords = %v, want %v", got, tt.want)
			}
		})
	}
}
