package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"testing"
)

// [F1204-31][F1204-32] T3f 漏網的四種超限重訓句，AI 開（重訓 AI 失敗）與 AI 停用兩路都拒收（決策 542908f9、506208d7）.
// 全部經 aiT3bSend 走 processEvents 全管線；本檔頂層識別字一律 aiT3g 開頭（Test 函式除外）.

// aiT3gMultiAnswer 「深蹲 硬舉 臥推 共2小時」的合格明細：三個動作加使用者寫的總時間 120 分鐘.
const aiT3gMultiAnswer = `{"kind":"strength","exercises":[{"name":"深蹲","sets":3,"reps":10},{"name":"硬舉","sets":3,"reps":5},{"name":"臥推","sets":3,"reps":8}],"total_minutes":120,"comment":"好"}`

// aiT3gExpectAsksSets 斷言回問組數：0 筆、最後一則等於 want、建了回問狀態、重訓 AI 呼叫 0 次.
func aiT3gExpectAsksSets(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn, want string) {
	t.Helper()
	if len(f.workouts.Items) != 0 || aiT3bLastText(turn) != want || f.strength.count() != 0 {
		t.Errorf("workouts=%+v reply=%q strengthAI=%d, want 0, %q, 0", f.workouts.Items, aiT3bLastText(turn), f.strength.count(), want)
	}
	if got := f.observe(t, []legacyGoldenTurn{turn}).PendingState; got != string(conversation.TypeStrengthSets) {
		t.Errorf("pending state = %q, want %q", got, conversation.TypeStrengthSets)
	}
}

// aiT3gExpectNoSetsState ③ 拒收專用：不叫重訓 AI、沒有建回問狀態.
func aiT3gExpectNoSetsState(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn) {
	t.Helper()
	if got := f.strength.count(); got != 0 {
		t.Errorf("strength AI calls = %d, want 0 (rejected before the AI is asked)", got)
	}
	if got := f.observe(t, []legacyGoldenTurn{turn}).PendingState; got != "" {
		t.Errorf("pending state = %q, want none (no sets question when over the weight limit)", got)
	}
}

// [F1204-31][F1204-32] 四條漏網路在兩條路徑的拒收，加正對照（合法句、非重訓句不得被擋）.
func TestOverLimitGapRejected(t *testing.T) {
	rejectCases := []struct {
		name   string
		off    bool // 意圖 AI 停用
		text   string
		wantAI string
	}{
		{name: "ai_off_per_set_hours", off: true, text: "棒式 2組 每組2小時", wantAI: aiFailed},
		{name: "ai_on_total_minutes", text: "深蹲 3組 共400分鐘", wantAI: aiFailed},
		{name: "ai_off_total_minutes", off: true, text: "深蹲 3組 共400分鐘", wantAI: aiFailed},
		{name: "ai_on_unlisted_timed", text: "單槓懸吊 2小時", wantAI: aiFailed},
		{name: "ai_off_unlisted_timed", off: true, text: "單槓懸吊 2小時", wantAI: aiFailed},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			var f *legacyGoldenFixture
			if tc.off {
				f = aiT3bOffFixture(t, "")
			} else {
				f = aiT3bFixture(t, intent.LogWorkout, false, "")
			}
			turn, logs := aiT3fRun(t, f, tc.text)
			aiT3fExpectRejected(t, f, turn, logs, tc.wantAI)
		})
	}

	// ③ 重量超限且沒寫組數：先判上限，不先問組數、不叫重訓 AI、不建回問狀態（log ai 欄 = skipped，因為 AI 沒被叫）.
	for _, tc := range []struct {
		name string
		off  bool
	}{{"ai_on_weight_before_sets", false}, {"ai_off_weight_before_sets", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var f *legacyGoldenFixture
			if tc.off {
				f = aiT3bOffFixture(t, "")
			} else {
				f = aiT3bFixture(t, intent.LogWorkout, false, "")
			}
			turn, logs := aiT3fRun(t, f, "深蹲 600公斤")
			aiT3fExpectRejected(t, f, turn, logs, aiSkipped)
			aiT3gExpectNoSetsState(t, f, turn)
		})
	}

	// 正對照：重量不超限照舊回問組數（W 條是「> 500」不是「>= 500」）.
	askCases := []struct {
		name string
		off  bool
		text string
	}{
		{"ai_on_weight_60_asks_sets", false, "深蹲 60公斤"},
		{"ai_off_weight_60_asks_sets", true, "深蹲 60公斤"},
		{"ai_off_weight_500_asks_sets", true, "深蹲 500公斤"},
	}
	for _, tc := range askCases {
		t.Run(tc.name, func(t *testing.T) {
			var f *legacyGoldenFixture
			if tc.off {
				f = aiT3bOffFixture(t, "")
			} else {
				f = aiT3bFixture(t, intent.LogWorkout, false, "")
			}
			turn := aiT3bSend(t, f, tc.text)
			want := strengthSetsAskMessage
			if !tc.off {
				want = "「" + tc.text + "」" + strengthSetsAskMessage
			}
			aiT3gExpectAsksSets(t, f, turn, want)
		})
	}

	// 正對照：合法重訓句照記（使用者寫的總時間優先）.
	t.Run("ai_on_multi_action_total_time_recorded", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, aiT3gMultiAnswer)
		turn := aiT3bSend(t, f, "深蹲 硬舉 臥推 共2小時")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 120 || f.workouts.Items[0].Source != "ai" {
			t.Errorf("workouts=%+v, want one ai record of 120 minutes", f.workouts.Items)
		}
		if aiT3bLastText(turn) == implausibleWorkoutMessage {
			t.Errorf("reply = implausibleWorkoutMessage, want a recorded reply")
		}
	})

	// 正對照：非重訓句不得誤擋.
	walkCases := []struct {
		name string
		off  bool
	}{{"ai_on_walk_2h_recorded", false}, {"ai_off_walk_2h_recorded", true}}
	for _, tc := range walkCases {
		t.Run(tc.name, func(t *testing.T) {
			var f *legacyGoldenFixture
			if tc.off {
				f = aiT3bOffFixture(t, "")
			} else {
				f = aiT3bFixture(t, intent.LogWorkout, false, "")
			}
			turn := aiT3bSend(t, f, "散步 2小時")
			if len(f.workouts.Items) != 1 || f.workouts.Items[0].Activity != fitness.ActivityWalking || f.workouts.Items[0].DurationMin != 120 {
				t.Errorf("workouts=%+v, want one walking record of 120 minutes", f.workouts.Items)
			}
			if aiT3bLastText(turn) == implausibleWorkoutMessage {
				t.Errorf("reply = implausibleWorkoutMessage, want a recorded reply")
			}
		})
	}

	// 正對照（D 條活動限制）：句子有非重訓活動名時，時間屬於那個活動，照記跑步.
	t.Run("ai_off_cardio_long_with_strength_not_rejected", func(t *testing.T) {
		f := aiT3bOffFixture(t, "")
		turn := aiT3bSend(t, f, "跑步 400分鐘 深蹲 3組")
		if aiT3bLastText(turn) == implausibleWorkoutMessage {
			t.Errorf("reply = implausibleWorkoutMessage, want the cardio record kept (D rule must not apply to a non-strength activity)")
		}
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].Activity != fitness.ActivityRunning {
			t.Errorf("workouts=%+v, want one running record", f.workouts.Items)
		}
	})
}
