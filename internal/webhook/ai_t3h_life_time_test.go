package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/workout"
	"strings"
	"testing"
	"time"
)

// [F1204-33] 緊接在生活動詞後面的時段不算運動時間（決策 fb64133e、13cf6886、2acdaa11）：一般記錄與重訓四處判斷全管線的出口.
// 全部經 aiT3bSend 走 processEvents 全管線；「AI 開」= aiT3bFixture（意圖 AI 判 log_workout、重訓 AI 一律失敗），「AI 停用」= aiT3bOffFixture.
// 本檔頂層識別字一律 aiT3h 開頭（Test 函式除外）.

// aiT3hFixture off 為真 = AI 停用.
func aiT3hFixture(t *testing.T, off bool) *legacyGoldenFixture {
	t.Helper()
	if off {
		return aiT3bOffFixture(t, "")
	}
	return aiT3bFixture(t, intent.LogWorkout, false, "")
}

// aiT3hExpectOneRecord 斷言恰 1 筆、活動、分鐘、來源為 text，最後一則不是 implausibleWorkoutMessage.
func aiT3hExpectOneRecord(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn, activity string, minutes float64) {
	t.Helper()
	if len(f.workouts.Items) != 1 {
		t.Fatalf("workouts=%+v, want exactly 1", f.workouts.Items)
	}
	w := f.workouts.Items[0]
	if w.Activity != activity || w.DurationMin != minutes || w.Source != workout.SourceText {
		t.Errorf("workout = %s/%v min/%s, want %s/%v min/%s", w.Activity, w.DurationMin, w.Source, activity, minutes, workout.SourceText)
	}
	if aiT3bLastText(turn) == implausibleWorkoutMessage {
		t.Errorf("reply = implausibleWorkoutMessage, want a recorded reply")
	}
}

// aiT3hExpectLog 斷言「像運動卻沒記」log 恰 1 行、exit 與 ai 欄.
func aiT3hExpectLog(t *testing.T, logs []map[string]any, wantExit, wantAI string) {
	t.Helper()
	if len(logs) != 1 {
		t.Fatalf("not-recorded log lines = %d, want exactly 1: %v", len(logs), logs)
	}
	if logs[0]["exit"] != wantExit || logs[0]["ai"] != wantAI {
		t.Errorf("log exit/ai = %v/%v, want %s/%s", logs[0]["exit"], logs[0]["ai"], wantExit, wantAI)
	}
}

// aiT3hExpectAnswered 斷言落問答：0 筆、問答恰 1 次、最後一則不是 notWant.
func aiT3hExpectAnswered(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn, notWant string) {
	t.Helper()
	if len(f.workouts.Items) != 0 || f.qa.count() != 1 || aiT3bLastText(turn) == notWant {
		t.Errorf("workouts=%+v qa=%d reply=%q, want 0 writes, 1 qa call, reply != %q", f.workouts.Items, f.qa.count(), aiT3bLastText(turn), notWant)
	}
}

// aiT3hPending 目前的對話狀態型別字串.
func aiT3hPending(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn) string {
	t.Helper()
	return f.observe(t, []legacyGoldenTurn{turn}).PendingState
}

// [F1204-33] 生活時段不算重訓的總時間、單一計時、紀錄訊號、只有次數；運動時間照擋.
func TestLifeTimeNotOverLimit(t *testing.T) {
	// 照常記錄：D 條不再誤擋，走組數退路.
	for _, tc := range []struct {
		name string
		off  bool
		text string
	}{
		{"ai_off_sleep_recorded", true, "深蹲 3組 睡了8小時"},
		{"ai_off_work_recorded", true, "臥推 3組 上班9小時"},
		{"ai_on_sleep_recorded", false, "深蹲 3組 睡了8小時"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, tc.off)
			turn, logs := aiT3fRun(t, f, tc.text)
			aiT3hExpectOneRecord(t, f, turn, fitness.StrengthActivityName, 3)
			if f.qa.count() != 0 {
				t.Errorf("qa calls = %d, want 0", f.qa.count())
			}
			aiT3hExpectLog(t, logs, exitSetsFallback, aiFailed)
		})
	}

	// T 條與紀錄訊號：不再誤擋、不叫重訓 AI（紀錄訊號為假時）、落問答.
	for _, tc := range []struct {
		name string
		text string
	}{
		{"ai_off_sleep_no_sets_answered", "深蹲 睡了8小時"},
		{"ai_off_equipment_work_answered", "啞鈴 上班9小時"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, true)
			turn, logs := aiT3fRun(t, f, tc.text)
			aiT3hExpectAnswered(t, f, turn, implausibleWorkoutMessage)
			if f.strength.count() != 0 {
				t.Errorf("strength AI calls = %d, want 0", f.strength.count())
			}
			aiT3hExpectLog(t, logs, exitPassed, aiSkipped)
		})
	}
	t.Run("ai_off_reps_sleep_not_rejected", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn, logs := aiT3fRun(t, f, "深蹲 20次 睡了8小時")
		aiT3hExpectAnswered(t, f, turn, implausibleWorkoutMessage)
		aiT3hExpectLog(t, logs, exitPassed, aiFailed) // 紀錄訊號仍為真：叫了重訓 AI 且失敗
	})

	// 回問組數：生活時段讓紀錄訊號為假，重量合格 → 問組數.
	for _, tc := range []struct {
		name string
		off  bool
	}{{"ai_off_weight_sleep_asks_sets", true}, {"ai_on_weight_sleep_asks_sets", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, tc.off)
			turn := aiT3bSend(t, f, "深蹲 60公斤 睡了8小時")
			want := strengthSetsAskMessage
			if !tc.off {
				want = "「深蹲 60公斤 睡了8小時」" + strengthSetsAskMessage
			}
			aiT3gExpectAsksSets(t, f, turn, want)
		})
	}
	t.Run("ai_off_weight_over_sleep_rejected", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn, logs := aiT3fRun(t, f, "深蹲 600公斤 睡了8小時")
		aiT3fExpectRejected(t, f, turn, logs, aiSkipped)
		aiT3gExpectNoSetsState(t, f, turn)
	})
	t.Run("ai_off_weight_sleep_answer_records", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		aiT3gExpectAsksSets(t, f, aiT3bSend(t, f, "深蹲 60公斤 睡了8小時"), strengthSetsAskMessage)
		turn := aiT3bSend(t, f, "3組")
		aiT3hExpectOneRecord(t, f, turn, fitness.StrengthActivityName, 3)
		if got := aiT3hPending(t, f, turn); got != "" {
			t.Errorf("pending state after the answer = %q, want none", got)
		}
	})

	// 只有次數的回問（裁決 h#5）：重訓 AI 已叫過一次，逐項斷言.
	for _, tc := range []struct {
		name string
		text string
	}{
		{"ai_off_reps_only_sleep_asks_sets", "槓鈴 20公斤 10下 睡了8小時"},
		{"ai_off_reps_only_asks_sets", "槓鈴 20公斤 10下"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, true)
			turn, logs := aiT3fRun(t, f, tc.text)
			if len(f.workouts.Items) != 0 || aiT3bLastText(turn) != strengthSetsAskMessage {
				t.Errorf("workouts=%+v reply=%q, want 0 writes and strengthSetsAskMessage", f.workouts.Items, aiT3bLastText(turn))
			}
			if got := aiT3hPending(t, f, turn); got != string(conversation.TypeStrengthSets) {
				t.Errorf("pending state = %q, want %q", got, conversation.TypeStrengthSets)
			}
			aiT3hExpectLog(t, logs, exitAskSets, aiSkipped)
		})
	}

	// HasRecordSignal 的其他呼叫點：只有生活時段的句子改落問答.
	t.Run("ai_off_future_day_life_time_answered", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn, logs := aiT3fRun(t, f, "明天 深蹲 睡了8小時")
		aiT3hExpectAnswered(t, f, turn, dayFutureMessage)
		aiT3hExpectLog(t, logs, exitDayFuture, aiSkipped)
	})
	t.Run("ai_off_unsupported_day_life_time_answered", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn, logs := aiT3fRun(t, f, "11/20 深蹲 睡了8小時")
		aiT3hExpectAnswered(t, f, turn, dayTooOldMessage)
		aiT3hExpectLog(t, logs, exitPassed, aiSkipped)
	})
	t.Run("ai_off_sport_life_time_no_guide", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn := aiT3bSend(t, f, "今天運動完 睡了8小時")
		aiT3hExpectAnswered(t, f, turn, workoutGuideMessage)
	})
	t.Run("ai_off_sets_answer_life_time_new_message", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		aiT3gExpectAsksSets(t, f, aiT3bSend(t, f, "深蹲 60公斤"), strengthSetsAskMessage)
		turn, logs := aiT3fRun(t, f, "睡了8小時")
		aiT3hExpectAnswered(t, f, turn, implausibleWorkoutMessage)
		if got := aiT3hPending(t, f, turn); got != "" {
			t.Errorf("pending state = %q, want none (the sets question must not be rebuilt)", got)
		}
		if f.strength.count() != 0 || len(logs) != 0 {
			t.Errorf("strength AI calls=%d log lines=%d, want 0/0", f.strength.count(), len(logs))
		}
	})

	// 拒收正對照：運動時間照擋.
	for _, tc := range []struct {
		name string
		off  bool
		text string
	}{
		{"ai_off_bare_total_rejected", true, "深蹲 3組 400分鐘"},
		{"ai_on_bare_total_rejected", false, "深蹲 3組 400分鐘"},
		{"ai_off_total_with_sleep_rejected", true, "深蹲 3組 共400分鐘 睡了8小時"},
		{"ai_off_equipment_2h_rejected", true, "練啞鈴 2小時"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, tc.off)
			turn, logs := aiT3fRun(t, f, tc.text)
			aiT3fExpectRejected(t, f, turn, logs, aiFailed)
		})
	}
}

// [F1204-33] 一般記錄路徑（決策 2acdaa11）：生活時段不寫成運動時間.
func TestLifeTimeRuleRecord(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  bool
	}{{"ai_on_run_sleep_recorded", false}, {"ai_off_run_sleep_recorded", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, tc.off)
			turn := aiT3bSend(t, f, "跑步30分鐘 睡了8小時")
			aiT3hExpectOneRecord(t, f, turn, fitness.ActivityRunning, 30)
		})
	}
	t.Run("ai_off_sleep_strength_activity_recorded", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn := aiT3bSend(t, f, "睡了8小時 重訓1小時")
		aiT3hExpectOneRecord(t, f, turn, fitness.StrengthActivityName, 60)
	})
	// 整句不等於運動名，不是「只有運動名」的回問時間出口：落問答、不建狀態.
	for _, tc := range []struct {
		name string
		off  bool
	}{{"ai_off_run_sleep_only_answered", true}, {"ai_on_run_sleep_only_answered", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3hFixture(t, tc.off)
			turn := aiT3bSend(t, f, "跑步 睡了8小時")
			aiT3hExpectAnswered(t, f, turn, implausibleWorkoutMessage)
			if got := aiT3hPending(t, f, turn); got != "" {
				t.Errorf("pending state = %q, want none", got)
			}
		})
	}
	t.Run("ai_off_pending_duration_life_time", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		f.send(t, "跑步") // 活動名按鈕是固定指令，不經分類器，所以不走 aiT3bSend
		turn := aiT3bSend(t, f, "睡了8小時")
		const want = "請輸入時間或距離，例如「30分鐘」「1小時」「5公里」"
		if len(f.workouts.Items) != 0 || aiT3bLastText(turn) != want {
			t.Errorf("workouts=%+v reply=%q, want 0 writes and %q", f.workouts.Items, aiT3bLastText(turn), want)
		}
		if got := aiT3hPending(t, f, turn); got != string(conversation.TypeWorkoutDuration) {
			t.Errorf("pending state = %q, want %q", got, conversation.TypeWorkoutDuration)
		}
	})
	t.Run("ai_off_strength_activity_sets_sleep_recorded", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn, logs := aiT3fRun(t, f, "重訓 3組 睡了8小時")
		aiT3hExpectOneRecord(t, f, turn, fitness.StrengthActivityName, 3)
		aiT3hExpectLog(t, logs, exitSetsFallback, aiFailed)
	})
	// 拆出的運動句只有生活時段：不反問「要記哪一個」，與「跑步 體重70」同一出口更新身體資料.
	t.Run("ai_off_mixed_profile_life_time", func(t *testing.T) {
		f := aiT3hFixture(t, true)
		turn := aiT3bSend(t, f, "跑步 睡了8小時 體重70")
		if len(f.workouts.Items) != 0 || aiT3bLastText(turn) == workoutOrProfileAskMessage {
			t.Errorf("workouts=%+v reply=%q, want 0 writes and not the ask message", f.workouts.Items, aiT3bLastText(turn))
		}
		o := f.observe(t, []legacyGoldenTurn{turn})
		if !o.ProfileChanged || !strings.Contains(o.ProfileAfter, "weight=70") {
			t.Errorf("profile changed=%v after=%q, want changed with weight=70", o.ProfileChanged, o.ProfileAfter)
		}
	})
}

// [F1204-33] 改記錄路徑：規劃器回 None 時規則照記真時間，不把生活時段當運動時間.
func TestLifeTimeRecordEditPath(t *testing.T) {
	f := newEditFixture(t)
	f.seedWorkout(t, time.Now().Add(-time.Hour))
	f.plan.answers = []string{planNone}
	mustContain(t, f.sayAs(t, "U1", "跑步改成 30 分鐘 睡了8小時"), "已記錄")
	if len(f.workouts.Items) != 2 || f.planner.calls.Load() != 1 {
		t.Fatalf("workouts=%d planner calls=%d, want 2/1", len(f.workouts.Items), f.planner.calls.Load())
	}
	if got := f.workouts.Items[1].DurationMin; got != 30 {
		t.Errorf("last workout DurationMin = %v, want 30", got)
	}
}
