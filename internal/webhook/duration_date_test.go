package webhook

import (
	"chatbot-go/internal/conversation"
	"encoding/json"
	"testing"
)

// [F1214-45] 「多久呢？」的回答裡有日期：原句沒講（DayOffset 0）用回答的；原句講了且不同天 → 一次只能記一天；太舊 / 未來 / 說不清楚各回固定句或反問卡.
func TestDurationAnswerDate(t *testing.T) {
	durationState := func(offset int) *conversation.State {
		return &conversation.State{
			Type: conversation.TypeWorkoutDuration, Workout: &conversation.PendingWorkout{Activity: "游泳", DayOffset: offset},
		}
	}
	tests := []struct {
		name     string
		offset   int
		answer   string
		wantDay  string // 空字串 = 不記
		wantText string // 非空 = 回覆要等於它
	}{
		{"stated nothing, answer says yesterday", 0, "昨天30分鐘", "2026-12-13", ""},
		{"stated yesterday, answer says today conflicts", -1, "今天30分鐘", "", dayConflictMessage},
		{"stated yesterday, answer says yesterday", -1, "昨天30分鐘", "2026-12-13", ""},
		{"stated yesterday, answer has no date", -1, "30分鐘", "2026-12-13", ""},
		{"answer too old", 0, "20天前30分鐘", "", dayTooOldMessage},
		{"answer in the future", 0, "明天30分鐘", "", dayFutureMessage},
		{"answer is vague", 0, "上週30分鐘", "", "是哪一天？"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := putWorkoutState(t, durationState(tt.offset))
			reply := f.send(t, tt.answer)
			checkDurationOutcome(t, f, reply, tt.wantDay, tt.wantText)
		})
	}
	t.Run("old state without dayOffset", func(t *testing.T) {
		var st conversation.State
		if err := json.Unmarshal([]byte(`{"type":"workout_duration","regions":null,"workout":{"activity":"游泳"}}`), &st); err != nil {
			t.Fatal(err)
		}
		f := putWorkoutState(t, &st)
		reply := f.send(t, "昨天30分鐘")
		checkDurationOutcome(t, f, reply, "2026-12-13", "")
	})
	t.Run("real flow: activity only then yesterday", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		if reply := f.send(t, "游泳"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		reply := f.send(t, "昨天30分鐘")
		checkDurationOutcome(t, f, reply, "2026-12-13", "")
	})
	t.Run("real flow: stated yesterday then answer today conflicts", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		if reply := f.send(t, "昨天游泳 1公里"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		reply := f.send(t, "今天30分鐘")
		checkDurationOutcome(t, f, reply, "", dayConflictMessage)
	})
}

// checkDurationOutcome wantDay 非空 → 恰 1 筆記在那天；空 → 0 筆且回覆等於 wantText.
func checkDurationOutcome(t *testing.T, f *strengthFixture, reply, wantDay, wantText string) {
	t.Helper()
	if wantDay != "" {
		w := f.oneWorkout(t)
		if taipeiDay(&w) != wantDay || w.Activity != "游泳" || w.DurationMin != 30 {
			t.Errorf("workout = %+v (day %s), want 游泳 30 分 on %s", w, taipeiDay(&w), wantDay)
		}
		return
	}
	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %+v, want 0", f.workouts.Items)
	}
	if reply != wantText {
		t.Errorf("reply = %q, want %q", reply, wantText)
	}
}

// [F1214-48] 原句講了日期（含「今天」）後，「多久呢？」的回答講了不同天 → 一次只能記一天、不記；回答沒講或同一天 → 照原句的日期；舊狀態（沒有 dayStated）以 DayOffset != 0 判.
func TestDurationAnswerStatedToday(t *testing.T) {
	t.Run("rule path: stated today then answer yesterday conflicts", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		if reply := f.send(t, "今天游泳 1公里"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		reply := f.send(t, "昨天30分鐘")
		checkDurationOutcome(t, f, reply, "", dayConflictMessage)
	})
	t.Run("rule path: stated today then answer today", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		if reply := f.send(t, "今天游泳 1公里"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		reply := f.send(t, "今天30分鐘")
		checkDurationOutcome(t, f, reply, "2026-12-14", "")
	})
	t.Run("rule path: stated today then answer without date", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		if reply := f.send(t, "今天游泳 1公里"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		reply := f.send(t, "30分鐘")
		checkDurationOutcome(t, f, reply, "2026-12-14", "")
	})
	t.Run("ai path: stated today then answer yesterday conflicts", func(t *testing.T) {
		f := aiT3bFixture(t, "log_workout", false, "")
		f.now = workoutDateNow
		if got := aiT3bLastText(aiT3bSend(t, f, "今天游泳 1公里")); got != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", got)
		}
		got := aiT3bLastText(aiT3bSend(t, f, "昨天30分鐘"))
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want 0", f.workouts.Items)
		}
		if got != dayConflictMessage {
			t.Errorf("reply = %q, want %q", got, dayConflictMessage)
		}
	})
	t.Run("state with dayStated true and offset 0 conflicts", func(t *testing.T) {
		var st conversation.State
		if err := json.Unmarshal([]byte(`{"type":"workout_duration","regions":null,"workout":{"activity":"游泳","dayStated":true}}`), &st); err != nil {
			t.Fatal(err)
		}
		f := putWorkoutState(t, &st)
		reply := f.send(t, "昨天30分鐘")
		checkDurationOutcome(t, f, reply, "", dayConflictMessage)
	})
	t.Run("old state without dayStated takes the answer day", func(t *testing.T) {
		var st conversation.State
		if err := json.Unmarshal([]byte(`{"type":"workout_duration","regions":null,"workout":{"activity":"游泳"}}`), &st); err != nil {
			t.Fatal(err)
		}
		f := putWorkoutState(t, &st)
		reply := f.send(t, "昨天30分鐘")
		checkDurationOutcome(t, f, reply, "2026-12-13", "")
	})
}
