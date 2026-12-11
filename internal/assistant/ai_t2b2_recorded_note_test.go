package assistant

import (
	"context"
	"strings"
	"testing"
)

// [F1204-21] TestAnswerWithRecordedNote 記錄又問：Hints.Recorded 讓問答 prompt 帶「剛剛已記錄 X」程式常數備註；
// 沒寫入（零值）不帶，避免讓模型說謊. 備註放使用者 prompt、在【問題】之前，System 不變.
func TestAnswerWithRecordedNote(t *testing.T) {
	ask := func(t *testing.T, hints Hints) string {
		t.Helper()
		c := &fakeCompleter{answers: []string{"好的"}}
		a, _ := newTestAssistant(c, false)
		if _, err := a.AnswerWith(context.Background(), "U1", "熱量多少", hints); err != nil {
			t.Fatal(err)
		}
		if got := c.reqs[0].System; got != systemPrompt {
			t.Errorf("System must stay systemPrompt, got %q", got)
		}
		return c.reqs[0].Prompt
	}

	t.Run("meal_note", func(t *testing.T) {
		prompt := ask(t, Hints{Recorded: RecordedMeal})
		if !strings.Contains(prompt, "【系統備註】") || !strings.Contains(prompt, "剛剛已記錄一餐") {
			t.Fatalf("prompt must carry the meal note:\n%s", prompt)
		}
		if i, j := strings.Index(prompt, "剛剛已記錄一餐"), strings.Index(prompt, "【問題】"); i < 0 || j < i {
			t.Errorf("note must sit before 【問題】 (note=%d question=%d)", i, j)
		}
	})
	t.Run("workout_note", func(t *testing.T) {
		prompt := ask(t, Hints{Recorded: RecordedWorkout})
		if !strings.Contains(prompt, "【系統備註】") || !strings.Contains(prompt, "剛剛已記錄一筆運動") {
			t.Fatalf("prompt must carry the workout note:\n%s", prompt)
		}
		if strings.Contains(prompt, "剛剛已記錄一餐") {
			t.Errorf("workout note must not claim a meal:\n%s", prompt)
		}
	})
	t.Run("note_with_lookup_block", func(t *testing.T) { // [F1211-08]：名單內使用者記錄又問，備註與查詢結果要同時在最終 prompt
		e := lkSetup(t, []string{lkUser}, &lkAI{plan: planY, answers: []string{"好的，我來說明。"}}, nil, nil)
		if _, err := e.a.AnswerWith(context.Background(), lkUser, "昨天運動紀錄", Hints{Recorded: RecordedMeal}); err != nil {
			t.Fatal(err)
		}
		prompt := e.prompt(t)
		note, block, question := strings.Index(prompt, "剛剛已記錄一餐"), strings.Index(prompt, "【查詢結果】"), strings.Index(prompt, "【問題】")
		if note < 0 || block < 0 || question < note || question < block {
			t.Errorf("want the note and the lookup block before 【問題】 (note=%d block=%d question=%d)", note, block, question)
		}
	})
	t.Run("no_note_by_default", func(t *testing.T) {
		for name, h := range map[string]Hints{"zero": {}, "none": {Recorded: RecordedNone}} {
			if prompt := ask(t, h); strings.Contains(prompt, "剛剛已記錄") {
				t.Errorf("%s: no write happened, the note would make the model lie:\n%s", name, prompt)
			}
		}
	})
	t.Run("with_edit_tried", func(t *testing.T) {
		prompt := ask(t, Hints{EditTried: true, Recorded: RecordedMeal})
		for _, want := range []string{"沒有產生修改確認卡", "剛剛已記錄一餐"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt missing %q:\n%s", want, prompt)
			}
		}
	})
}
