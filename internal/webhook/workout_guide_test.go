package webhook

import (
	"context"
	"strings"
	"testing"
)

// [F36-05] stepWorkout 的教學句行為：規則優先；重訓句規則記不了、或含組數句型的重訓句才叫 AI，只有運動名的句子仍回教學句且不叫 AI.
// 用「真」ai.Router + 假 Provider（newBudgetFixture）：任何 AI 呼叫（規劃器 / 記餐 / 意圖 / 問答）都會被 budgetProvider 計次.

const (
	// workoutGuideSentence 規格 F1/F7 的固定句，整句全等（決策 12c6e8e6）；刻意不引用 workoutGuideMessage，避免常數被改時測試跟著變.
	workoutGuideSentence = "可以這樣記：跑步 30 分鐘、游泳 1 公里"
	// quickReplyQuestion assistant_handler.go 的快速回覆原文「今天適合跑步嗎？」.
	quickReplyQuestion = "今天適合跑步嗎？"
)

// assertNoWorkoutSideEffects 沒有運動紀錄、沒有對話狀態.
func assertNoWorkoutSideEffects(t *testing.T, f *editFixture) {
	t.Helper()
	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %+v, want none inserted", f.workouts.Items)
	}
	st, err := f.h.convManager.Get(context.Background(), "U1")
	if err != nil || st != nil {
		t.Errorf("conversation state = %+v err=%v, want none", st, err)
	}
}

// F1：規則解析不出、含運動提示字的句子回固定教學句；AI 0 次、沒有 Insert、沒有狀態、沒落問答.
// [F1203-38] 只留「有紀錄訊號」的句子（「二十分鐘」）；沒有訊號的「打了一場球」改走問答（見 TestNoAmountWorkoutGoesToQA）.
func TestUnparsedWorkoutRepliesFixedGuide(t *testing.T) {
	for _, text := range []string{"下班去划了二十分鐘船"} {
		t.Run(text, func(t *testing.T) {
			p := newBudgetProvider()
			p.qa = []string{budgetQAAnswer} // 若誤落問答，回覆會變成這句、計數會 ≥1
			f := newBudgetFixture(t, p)

			f.sayAs(t, "U1", text)

			if texts := lastReplyTexts(t, f); len(texts) != 1 || texts[0] != workoutGuideSentence {
				t.Errorf("reply texts = %q, want exactly the fixed guide", texts)
			}
			if p.totalCalls() != 0 || p.count("qa") != 0 {
				t.Errorf("AI calls total=%d qa=%d, want 0/0", p.totalCalls(), p.count("qa"))
			}
			assertNoWorkoutSideEffects(t, f)
		})
	}
}

// F2：快速回覆原文「今天適合跑步嗎？」是問句 → 不回教學句，照舊走問答，最後回問答答案.
func TestWorkoutGuideSkipsQuestions(t *testing.T) {
	p := newBudgetProvider()
	p.qa = []string{budgetQAAnswer}
	f := newBudgetFixture(t, p)

	f.sayAs(t, "U1", quickReplyQuestion)

	texts := lastReplyTexts(t, f)
	if len(texts) == 0 || texts[0] == workoutGuideSentence || texts[0] != budgetQAAnswer {
		t.Errorf("reply texts = %q, want the QA answer %q and no guide", texts, budgetQAAnswer)
	}
	if p.count("qa") != 1 {
		t.Errorf("qa calls = %d, want 1", p.count("qa"))
	}
}

// F6：「每小時提醒我」含運動提示字「小時」+ 意圖提示字「提醒」、不是問句 → 不回教學句，進意圖（計 1）.
func TestWorkoutGuideSkipsIntentHintMessages(t *testing.T) {
	p := newBudgetProvider()
	p.qa = []string{budgetQAAnswer}
	f := newBudgetFixture(t, p)
	withBudgetIntent(f, p) // [F1204-04] 夾具預設不接分類器；這個測試要的就是訊息進意圖 AI

	f.sayAs(t, "U1", "每小時提醒我")

	if p.count("intent") != 1 {
		t.Errorf("intent calls = %d, want 1 (the message must reach the intent step)", p.count("intent"))
	}
	for _, s := range lastReplyTexts(t, f) {
		if s == workoutGuideSentence {
			t.Errorf("reply must not be the workout guide: %q", s)
		}
	}
}

// [F1203-38] F7（A3）改寫：有運動名但沒數量（打了一場球、跑了一下）不再回教學句，照一般對話回應（落問答 1 次）；
// 依據：決策 3dba7147 第 3 項（沒有紀錄訊號的運動閒聊不回教學句，覆寫 12c6e8e6/fcfd7d54 的觸發範圍）. 無 Insert、無狀態.
func TestNoAmountWorkoutGoesToQA(t *testing.T) {
	for _, text := range []string{"打了一場球", "跑了一下"} {
		t.Run(text, func(t *testing.T) {
			p := newBudgetProvider()
			p.qa = []string{budgetQAAnswer}
			f := newBudgetFixture(t, p)

			f.sayAs(t, "U1", text)

			if texts := lastReplyTexts(t, f); len(texts) != 1 || texts[0] != budgetQAAnswer {
				t.Errorf("reply texts = %q, want the QA answer and no guide", texts)
			}
			if p.count("qa") != 1 {
				t.Errorf("qa calls = %d, want 1", p.count("qa"))
			}
			assertNoWorkoutSideEffects(t, f)
		})
	}
}

// F7：只打運動名（IsActivityOnly）仍追問「跑步多久呢？」，不回教學句（既有行為不變）.
func TestActivityOnlyStillAsksDuration(t *testing.T) {
	p := newBudgetProvider()
	f := newBudgetFixture(t, p)

	f.sayAs(t, "U1", "跑步")

	texts := lastReplyTexts(t, f)
	if len(texts) != 1 || texts[0] != "跑步多久呢？" {
		t.Errorf("reply texts = %q, want the duration question", texts)
	}
	if p.totalCalls() != 0 {
		t.Errorf("AI calls = %d, want 0", p.totalCalls())
	}
}

// [F1203-38] 規格 A25：沒有紀錄訊號的運動閒聊（含 user 原句「看來運動不夠多」）不回教學句、不叫重訓 AI、不記錄，落問答.
func TestSportChatWithoutSignalGoesToQA(t *testing.T) {
	for _, text := range []string{"看來運動不夠多", "今天去健身", "打了一場球", "跑了一下", "騎車去上班", "健身房"} {
		t.Run(text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)

			reply := f.send(t, text)

			if reply == workoutGuideMessage || strings.Contains(reply, "可以這樣記") {
				t.Errorf("reply = %q, must not be the teaching sentence", reply)
			}
			if len(f.qa.asked) != 1 || f.fake.callCount() != 0 || len(f.workouts.Items) != 0 {
				t.Errorf("qa=%d strengthAI=%d workouts=%+v, want 1/0/none", len(f.qa.asked), f.fake.callCount(), f.workouts.Items)
			}
		})
	}
}

// [F1203-39] 規格 A27：有重訓動作詞但沒有任何數字（「今天練了深蹲」）→ 不叫 AI、落問答；log 恰 1 行 exit=passed ai=skipped.
func TestStrengthLexiconNoSignalSkipsAI(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)
	buf := captureSlog(t)

	reply := f.send(t, "今天練了深蹲")

	if reply == workoutGuideMessage {
		t.Errorf("reply = %q, must not be the teaching sentence", reply)
	}
	if f.fake.callCount() != 0 || len(f.qa.asked) != 1 || len(f.workouts.Items) != 0 {
		t.Errorf("strengthAI=%d qa=%d workouts=%+v, want 0/1/none", f.fake.callCount(), len(f.qa.asked), f.workouts.Items)
	}
	lines := recordsByMsg(t, buf, notRecordedMsg)
	if len(lines) != 1 || lines[0]["exit"] != "passed" || lines[0]["ai"] != "skipped" {
		t.Errorf("log lines = %v, want exactly one with exit=passed ai=skipped", lines)
	}
}
