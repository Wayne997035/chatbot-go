package webhook

import (
	"chatbot-go/internal/intent"
	"reflect"
	"testing"
)

// [F1204-25][F1204-26] 超限重訓句兩路都拒收（決策 506208d7）：0 筆、回 implausibleWorkoutMessage、不落問答.
// 全部經 aiT3bSend 走 processEvents 全管線；本檔頂層識別字一律 aiT3f 開頭（Test 函式除外）.

// 重訓 AI 的假回答：C30 / C32 的超限明細、C31 的合格計時組、「每組 2 小時」只有 AI 讀得出的超限.
const (
	aiT3fC30Answer   = `{"kind":"strength","exercises":[{"name":"硬舉","sets":1,"reps":5,"weight_kg":1000}],"total_minutes":0,"comment":"超限"}`
	aiT3fC32Answer   = `{"kind":"strength","exercises":[{"name":"棒式","sets":1,"seconds":7200}],"total_minutes":0,"comment":"超限"}`
	aiT3fC31Answer   = `{"kind":"strength","exercises":[{"name":"棒式","sets":1,"seconds":3600}],"total_minutes":0,"comment":"好"}`
	aiT3fPerSetHours = `{"kind":"strength","exercises":[{"name":"棒式","sets":2,"seconds":7200}],"total_minutes":0,"comment":"超限"}`
)

// aiT3fRun 送一句並取這一輪的「像運動卻沒記」log 行（先 captureSlog 再送）.
func aiT3fRun(t *testing.T, f *legacyGoldenFixture, text string) (turn legacyGoldenTurn, logs []map[string]any) {
	t.Helper()
	buf := captureSlog(t)
	turn = aiT3bSend(t, f, text)
	return turn, recordsByMsg(t, buf, notRecordedMsg)
}

// aiT3fExpectRejected 斷言拒收：0 筆、最後一則是 implausibleWorkoutMessage、問答 0 次、log 恰 1 行 exit=implausible 且 ai 欄為 wantAI.
func aiT3fExpectRejected(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn, logs []map[string]any, wantAI string) {
	t.Helper()
	if len(f.workouts.Items) != 0 || aiT3bLastText(turn) != implausibleWorkoutMessage || f.qa.count() != 0 {
		t.Errorf("workouts=%+v reply=%q qa=%d, want 0, implausibleWorkoutMessage, 0", f.workouts.Items, aiT3bLastText(turn), f.qa.count())
	}
	if len(logs) != 1 {
		t.Fatalf("not-recorded log lines = %d, want exactly 1: %v", len(logs), logs)
	}
	if logs[0]["exit"] != exitImplausible || logs[0]["ai"] != wantAI {
		t.Errorf("log exit/ai = %v/%v, want %s/%s", logs[0]["exit"], logs[0]["ai"], exitImplausible, wantAI)
	}
}

// [F1204-25][F1204-26] 超限拒收的四種情境、正對照（合法句不得被擋）與負對照.
func TestOverLimitStrengthRejected(t *testing.T) {
	rejectCases := []struct {
		name   string
		off    bool   // 意圖 AI 停用
		id     string // 語料 id
		answer string // 重訓 AI 的假回答；空 = 一律失敗
		wantAI string
	}{
		{name: "ai_on_C30", id: "C30", answer: aiT3fC30Answer, wantAI: aiOutOfRange},
		{name: "ai_on_C32", id: "C32", answer: aiT3fC32Answer, wantAI: aiOutOfRange},
		{name: "ai_on_strength_failed_C30", id: "C30", wantAI: aiFailed},
		{name: "ai_on_strength_failed_C32", id: "C32", wantAI: aiFailed},
		{name: "ai_off_C30", off: true, id: "C30", wantAI: aiFailed},
		{name: "ai_off_C32", off: true, id: "C32", wantAI: aiFailed},
		{name: "ai_off_strength_ai_ok_C30", off: true, id: "C30", answer: aiT3fC30Answer, wantAI: aiOutOfRange},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			var f *legacyGoldenFixture
			if tc.off {
				f = aiT3bOffFixture(t, tc.answer)
			} else {
				f = aiT3bFixture(t, intent.LogWorkout, false, tc.answer)
			}
			turn, logs := aiT3fRun(t, f, aiT3bCorpusText(t, tc.id))
			aiT3fExpectRejected(t, f, turn, logs, tc.wantAI)
		})
	}

	// 第 1 層唯一不會被第 2 層接住的句子：第 2 層讀不到「每組2小時」.
	const perSetText = "棒式 2組 每組2小時"
	t.Run("ai_only_per_set_hours", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, aiT3fPerSetHours)
		turn, logs := aiT3fRun(t, f, perSetText)
		aiT3fExpectRejected(t, f, turn, logs, aiOutOfRange)
	})
	t.Run("ai_only_per_set_hours_strength_failed_control", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bSend(t, f, perSetText)
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].Source != "text" {
			t.Errorf("workouts=%+v, want one text-source record (sets fallback reads 2 sets)", f.workouts.Items)
		}
	})

	// 正對照：合法句不得被擋.
	t.Run("ai_on_C31", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, aiT3fC31Answer)
		aiT3bSend(t, f, aiT3bCorpusText(t, "C31"))
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 60 || f.workouts.Items[0].Source != "ai" {
			t.Errorf("workouts=%+v, want one ai record of 60 minutes", f.workouts.Items)
		}
	})
	t.Run("ai_off_C31_still_answered", func(t *testing.T) {
		f := aiT3bOffFixture(t, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "C31"))
		if len(f.workouts.Items) != 0 || f.qa.count() != 1 || aiT3bLastText(turn) == implausibleWorkoutMessage {
			t.Errorf("workouts=%+v qa=%d reply=%q, want 0 writes, 1 qa call, not implausible", f.workouts.Items, f.qa.count(), aiT3bLastText(turn))
		}
	})
	t.Run("ai_off_one_rep_140kg", func(t *testing.T) {
		f := aiT3bOffFixture(t, "")
		aiT3bSend(t, f, "硬舉 140kg 1下")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 1 || f.workouts.Items[0].Source != "text" {
			t.Errorf("workouts=%+v, want one text record of 1 minute", f.workouts.Items)
		}
	})
	t.Run("ai_off_C28_30_sets", func(t *testing.T) {
		f := aiT3bOffFixture(t, "")
		aiT3bSend(t, f, aiT3bCorpusText(t, "C28"))
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 30 {
			t.Errorf("workouts=%+v, want one record of 30 minutes", f.workouts.Items)
		}
	})
	// T 條收窄：多個動作詞加總時間的句子不是單一計時組.
	t.Run("ai_off_multi_action_total_time_not_rejected", func(t *testing.T) {
		f := aiT3bOffFixture(t, "")
		turn := aiT3bSend(t, f, "深蹲 硬舉 臥推 共2小時")
		if aiT3bLastText(turn) == implausibleWorkoutMessage {
			t.Errorf("reply = implausibleWorkoutMessage, want the b083edf fallback behavior (multi-action total time is not one timed set)")
		}
	})
	// 負對照：沒有重訓訊號（fallbackOK 為假）的「做了40組」不擋.
	t.Run("no_strength_signal_not_rejected", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, "做了40組")
		if len(f.workouts.Items) != 0 || aiT3bLastText(turn) == implausibleWorkoutMessage || f.qa.count() != 1 {
			t.Errorf("workouts=%+v reply=%q qa=%d, want 0 writes, not implausible, 1 qa call", f.workouts.Items, aiT3bLastText(turn), f.qa.count())
		}
	})
}

// [F1204-26] 黃金檔 C30、C32 的 override 與 observed 沒被動；規則產生的回覆與 b083edf 實測的 C29 超限回覆同形.
func TestGoldenStrengthLimitOverride(t *testing.T) {
	rows := map[string]*legacyGoldenRow{}
	golden := legacyGoldenLoad(t)
	for i := range golden {
		rows[golden[i].ID] = &golden[i]
	}
	for _, id := range legacyGoldenStrengthLimitIDs {
		row := rows[id]
		if row == nil || row.Override != legacyGoldenStrengthLimitTicket || row.Observed == nil {
			t.Fatalf("%s: row=%+v, want override %q with observed", id, row, legacyGoldenStrengthLimitTicket)
		}
	}
	if got := rows["C30"].Observed.WorkoutWrites; got != 1 {
		t.Errorf("C30 observed workout_writes = %d, want 1 (b083edf snapshot untouched)", got)
	}
	if got := rows["C32"].Observed.QACalls; got != 1 {
		t.Errorf("C32 observed qa_calls = %d, want 1 (b083edf snapshot untouched)", got)
	}
	c29 := rows["C29"].Observed
	if len(c29.Turns) != 1 || len(c29.Turns[0].Replies) != 1 || len(c29.Turns[0].Replies[0]) != 1 {
		t.Fatalf("C29 observed turns = %+v, want exactly one reply with one message", c29.Turns)
	}
	want := c29.Turns[0].Replies[0][0]
	for _, id := range legacyGoldenStrengthLimitIDs {
		exp := legacyGoldenStrengthLimitExpected(t, rows[id].Observed)
		if len(exp.Turns) != 1 || len(exp.Turns[0].Replies) != 1 || len(exp.Turns[0].Replies[0]) != 1 {
			t.Fatalf("%s generated turns = %+v, want exactly one reply with one message", id, exp.Turns)
		}
		if got := exp.Turns[0].Replies[0][0]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s generated message = %+v, want the C29 observed message %+v", id, got, want)
		}
		if exp.WorkoutWrites != 0 || exp.QACalls != 0 || len(exp.Workouts) != 0 {
			t.Errorf("%s generated writes/qa/workouts = %d/%d/%v, want 0/0/[]", id, exp.WorkoutWrites, exp.QACalls, exp.Workouts)
		}
	}
}
