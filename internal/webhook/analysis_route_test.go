package webhook

import (
	"chatbot-go/internal/assistant"
	"slices"
	"strings"
	"testing"
	"time"
)

// [F1203-44] 分析追問的反問走完整路由：選項渲染成 quick reply、佔每日問答計數、選項點下去到得了問答.

// analysisFixture 真的 *assistant.Assistant（讀得到 U1 的紀錄與 history），問答模型是 qaCompleter.
type analysisFixture struct {
	*editFixture
	qa *qaCompleter
}

func newAnalysisFixture(t *testing.T) *analysisFixture {
	t.Helper()
	f := &analysisFixture{editFixture: newEditFixture(t), qa: &qaCompleter{answer: "好的，我們聊聊。"}}
	f.h.assistant = assistant.New(&assistant.Config{
		Completer: f.qa, Meals: f.meals, Workouts: f.workouts, History: assistant.NewRedisHistory(nil),
	})
	return f
}

// TestAnalysisAskBackRendersOptionsAsQuickReplies 反問經 webhook 送出：quick reply 恰為 Options，沒有「今日統計」與「記成一餐」.
func TestAnalysisAskBackRendersOptionsAsQuickReplies(t *testing.T) {
	f := newAnalysisFixture(t)
	reply := f.sayAs(t, "U1", "分析")
	mustContain(t, reply, "想分析哪一部分?")
	if got, want := quickReplyLabels(t, f.api), []string{"分析今天整體", "分析這週"}; !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
	if got, want := quickReplyTexts(t, f.api), []string{"分析今天整體", "分析這週"}; !slices.Equal(got, want) {
		t.Errorf("texts = %v, want %v", got, want)
	}
	for _, bad := range []string{"今日統計", "記成一餐"} {
		if strings.Contains(reply, bad) {
			t.Errorf("an ask-back must not carry %q: %s", bad, reply)
		}
	}
	if len(f.qa.asked) != 0 {
		t.Errorf("the model must not be asked for an ask-back: %q", f.qa.asked)
	}
}

// TestAskBackCountsTowardDailyQALimit 反問不叫模型，但仍佔每日問答計數（防用反問繞過上限）：上限 1，第 1 次反問、第 2 次任何問答被擋.
func TestAskBackCountsTowardDailyQALimit(t *testing.T) {
	f := newAnalysisFixture(t)
	f.h.WithLimits(&DailyLimits{Question: 1})
	mustContain(t, f.sayAs(t, "U1", "分析"), "想分析哪一部分?")
	if len(f.qa.asked) != 0 {
		t.Fatalf("completer calls after the ask-back = %d, want 0", len(f.qa.asked))
	}
	second := f.sayAs(t, "U1", "晚餐吃什麼比較好")
	mustContain(t, second, "今天的 AI 問答已達 1 次上限")
	if len(f.qa.asked) != 0 {
		t.Errorf("the second question must be refused before the model: %q", f.qa.asked)
	}
}

// askBackOptionReachesAssistant 這一句經 handleTextMessage 落到問答：叫了模型或回了反問，且不是運動教學句.
func askBackOptionReachesAssistant(t *testing.T, f *analysisFixture, text string) {
	t.Helper()
	before := len(f.qa.asked)
	reply := f.sayAs(t, "U1", text)
	if strings.Contains(reply, workoutGuideMessage) {
		t.Errorf("%q was answered with the workout guide sentence instead of reaching the assistant: %s", text, reply)
	}
	if reached := len(f.qa.asked) > before || strings.Contains(reply, "想分析哪一部分?"); !reached {
		t.Errorf("%q did not reach the assistant (no model call, no ask-back): %s", text, reply)
	}
}

// TestAskBackOptionTextsReachAssistantThroughRouter 驗收 4b：選項文字與裸分析句逐一餵 router，都落到問答.
func TestAskBackOptionTextsReachAssistantThroughRouter(t *testing.T) {
	f := newAnalysisFixture(t)
	f.seedMeal(t, "U1", "麵包", 150, time.Now().Add(-2*time.Hour))
	for _, text := range []string{"分析今天的飲食", "分析今天整體", "分析這週", "我是要你分析"} {
		t.Run(text, func(t *testing.T) { askBackOptionReachesAssistant(t, f, text) })
	}
}

// TestAskBackSportOptionReachesAssistantThroughRouter 驗收 4b：「分析今天的運動」含運動名，在 a6c0cc4 會被 stepWorkout 的
// guideOrPass 回教學句（fitness/parse.go extraSportNames、strength_handler.go guideOrPass）；要等並行單 F1203-38（HasRecordSignal）合併才轉綠.
// 本 worktree 預期紅，Lead 整合後重跑；NEVER t.Skip.
func TestAskBackSportOptionReachesAssistantThroughRouter(t *testing.T) {
	f := newAnalysisFixture(t)
	f.seedWorkout(t, time.Now().Add(-2*time.Hour))
	askBackOptionReachesAssistant(t, f, "分析今天的運動")
}
