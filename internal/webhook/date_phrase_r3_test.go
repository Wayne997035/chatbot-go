package webhook

import (
	"chatbot-go/internal/nutrition"
	"strings"
	"testing"
	"time"
)

// [F1214-51][F1214-52][F1214-53] 真流程：「三天以前」「上上個月30號」「幾日前晚上」問是哪一天.
// [F1215-03][F1215-05] 87d0b240 + 59231199 ①：標準寫法只有「N天前」「上個月N號」，「三天以前」與「上上個月30號」不再記日期 / 回太舊，改問是哪一天.
func TestWorkoutR3DatePhrases(t *testing.T) {
	t.Run("three days before asks which day", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		reply := f.send(t, "三天以前跑步30分鐘")
		if len(f.workouts.Items) != 0 || !strings.HasPrefix(reply, "是哪一天？") {
			t.Errorf("workouts = %d reply = %q, want 0 / a reply starting with 是哪一天？", len(f.workouts.Items), reply)
		}
	})
	t.Run("two months back by month word asks which day", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(time.Date(2026, 12, 3, 12, 0, 0, 0, nutrition.Taipei))
		reply := f.send(t, "上上個月30號跑步30分鐘")
		if len(f.workouts.Items) != 0 || !strings.HasPrefix(reply, "是哪一天？") {
			t.Errorf("workouts = %d reply = %q, want 0 / a reply starting with 是哪一天？", len(f.workouts.Items), reply)
		}
	})
	t.Run("a few days ago with evening asks which day", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		reply := f.send(t, "幾日前晚上跑步 30分鐘")
		if len(f.workouts.Items) != 0 || !strings.HasPrefix(reply, "是哪一天？") {
			t.Errorf("workouts = %d reply = %q, want 0 / a reply starting with 是哪一天？", len(f.workouts.Items), reply)
		}
	})
}

// [F1214-58] 「多久呢？」原句講了日期、回答說不清楚的日期 → 一次只能記一天；原句沒講日期照反問卡.
func TestDurationAnswerVagueAfterStatedDay(t *testing.T) {
	for _, tc := range []struct {
		name, first, answer string
		wantConflict        bool
	}{
		{"stated yesterday then vague last week", "昨天游泳 1公里", "上週30分鐘", true},
		{"stated today then bare day number", "今天游泳 1公里", "10號 30分鐘", true},
		{"stated nothing then vague last week asks", "游泳", "上週30分鐘", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStrengthFixture(t)
			f.setNow(workoutDateNow)
			if reply := f.send(t, tc.first); reply != "游泳多久呢？" {
				t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
			}
			reply := f.send(t, tc.answer)
			if len(f.workouts.Items) != 0 {
				t.Errorf("workouts = %+v, want 0", f.workouts.Items)
			}
			if tc.wantConflict && reply != dayConflictMessage {
				t.Errorf("reply = %q, want %q", reply, dayConflictMessage)
			}
			if !tc.wantConflict && !strings.HasPrefix(reply, "是哪一天？") {
				t.Errorf("reply = %q, want a reply starting with 是哪一天？", reply)
			}
		})
	}
}
