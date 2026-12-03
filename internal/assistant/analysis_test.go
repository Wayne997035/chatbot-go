package assistant

import (
	"chatbot-go/internal/storage/database/meal"
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// [F1203-43][F1203-44] 分析追問承接上文與反問（GTD:0d0967cf，決策 3dba7147）.
// 正式環境 12-03 18:10-18:11：記一筆重訓 → 「看來運動不夠多」→「我是要你分析」，模型分析了整天飲食並印「攝取 0 大卡」.

const analysisModelAnswer = "好的，這次重訓練到腿部，下次可以慢慢加重。"

// analysisWorkout 一筆重訓；doneAt 是運動發生時間，created 是寫入時間（補記昨天的運動兩者不同）.
func analysisWorkout(doneAt, created time.Time) workout.Workout {
	return workout.Workout{
		UserID: "U1", Activity: "重訓", DurationMin: 10.5, Calories: 57, Source: workout.SourceAI,
		Details: []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10, WeightKG: 40}},
		DoneAt:  doneAt, CreateTime: created,
	}
}

// analysisMeal 一餐牛肉麵 650 大卡.
func analysisMeal(eatenAt, created time.Time) meal.Meal {
	return meal.Meal{
		UserID: "U1", EatenAt: eatenAt, CreateTime: created,
		Items: []meal.FoodItem{{Name: "牛肉麵", Nutrients: meal.Nutrients{Calories: 650}}},
		Total: meal.Nutrients{Calories: 650},
	}
}

// analysisFixture 只有這幾筆紀錄的助理；withProfile 時有體重身高（有基礎代謝）.
func analysisFixture(workouts []workout.Workout, meals []meal.Meal, withProfile bool) (*Assistant, *fakeCompleter, *memHistory) {
	c := &fakeCompleter{answers: []string{analysisModelAnswer}}
	a, h := newTestAssistant(c, false)
	a.meals = &stubMeals{meals: meals}
	a.workouts = &stubWorkouts{workouts: workouts}
	if withProfile {
		a.profiles = &stubProfiles{p: &profile.Profile{WeightKG: 70, HeightCM: 175, Age: 30, Sex: profile.SexMale}}
	}
	return a, c, h
}

func optionTexts(r *Reply) []string {
	out := make([]string, len(r.Options))
	for i, o := range r.Options {
		out[i] = o.Text
	}
	return out
}

func wantTexts(t *testing.T, r *Reply, want ...string) {
	t.Helper()
	if got := strings.Join(optionTexts(r), "|"); got != strings.Join(want, "|") {
		t.Errorf("options = [%s], want [%s]", got, strings.Join(want, "|"))
	}
}

func TestIsBareAnalysis(t *testing.T) {
	tests := []struct {
		q    string
		want bool
	}{
		{"我是要你分析", true},
		{"分析一下", true},
		{"幫我分析", true},
		{"分析吧", true},
		{"檢討一下", true},
		{"分析", true},
		{"請幫我分析一下吧！", true},
		{"評估", true},
		{"點評一下", true},
		{"分析一下這週", false},
		{"分析今天的運動", false},
		{"分析今天的飲食", false},
		{"分析今天整體", false},
		{"分析這週", false},
		{"分析牛肉麵", false},
		{"我是要你分析我的運動", false},
		{"今天還能吃多少?", false},
		{"重新分析", false},
		{"重新分析一下", false},
		{"", false},
		{"你好", false},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			if got := isBareAnalysis(tt.q); got != tt.want {
				t.Errorf("isBareAnalysis(%q) = %v, want %v", tt.q, got, tt.want)
			}
		})
	}
}

// TestBareAnalysisAfterWorkoutUsesWorkoutTopic 驗收 4：10 分鐘前剛記一筆重訓、今天沒有飲食，「我是要你分析」以那筆重訓為主題.
func TestBareAnalysisAfterWorkoutUsesWorkoutTopic(t *testing.T) {
	for _, withProfile := range []bool{false, true} {
		name := "without profile"
		if withProfile {
			name = "with profile"
		}
		t.Run(name, func(t *testing.T) {
			at := fixedNow.Add(-10 * time.Minute)
			a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(at, at)}, nil, withProfile)
			got, err := a.Answer(context.Background(), "U1", "我是要你分析")
			if err != nil || got.Text != analysisModelAnswer || len(got.Options) != 0 {
				t.Fatalf("got=%+v err=%v", got, err)
			}
			if len(c.reqs) != 1 {
				t.Fatalf("completer calls = %d, want 1", len(c.reqs))
			}
			p := c.reqs[0].Prompt
			for _, want := range []string{"【分析主題】運動", "深蹲 3組×10下 @40 公斤", "10 分鐘前", "還沒有飲食紀錄"} {
				if !strings.Contains(p, want) {
					t.Errorf("prompt missing %q:\n%s", want, p)
				}
			}
			for _, bad := range []string{"攝取 0 大卡", "熱量赤字", "今日淨值 -", "【分析主題】飲食"} {
				if strings.Contains(p, bad) {
					t.Errorf("prompt must not contain %q:\n%s", bad, p)
				}
			}
			if !withProfile && strings.Contains(p, "今日淨值") {
				t.Errorf("without a profile no net is mentioned at all:\n%s", p)
			}
		})
	}
}

// TestBareAnalysisAfterBackdatedWorkoutUsesWorkoutTopic 補記昨天的重訓（DoneAt 昨天、CreateTime 5 分鐘前）：「剛記」看寫入時間，仍是運動主題、不反問.
func TestBareAnalysisAfterBackdatedWorkoutUsesWorkoutTopic(t *testing.T) {
	a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(fixedNow.Add(-28*time.Hour), fixedNow.Add(-5*time.Minute))}, nil, false)
	got, err := a.Answer(context.Background(), "U1", "我是要你分析")
	if err != nil || got.Text != analysisModelAnswer {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if len(c.reqs) != 1 {
		t.Fatalf("completer calls = %d, want 1 (backdating must not turn it into an ask-back)", len(c.reqs))
	}
	for _, want := range []string{"【分析主題】運動", "深蹲 3組×10下 @40 公斤", "5 分鐘前"} {
		if !strings.Contains(c.reqs[0].Prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, c.reqs[0].Prompt)
		}
	}
}

func TestBareAnalysisAfterMealUsesMealTopic(t *testing.T) {
	at := fixedNow.Add(-2 * time.Minute)
	a, c, _ := analysisFixture(nil, []meal.Meal{analysisMeal(at, at)}, false)
	got, err := a.Answer(context.Background(), "U1", "分析一下")
	if err != nil || got.Text != analysisModelAnswer || len(got.Options) != 0 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if len(c.reqs) != 1 {
		t.Fatalf("completer calls = %d, want 1", len(c.reqs))
	}
	p := c.reqs[0].Prompt
	for _, want := range []string{"【分析主題】飲食", "牛肉麵 650 大卡", "2 分鐘前"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "【分析主題】運動") {
		t.Errorf("a meal-only context must not pick the workout topic:\n%s", p)
	}
}

// TestAnalysisWindowBoundary 30 分鐘整算窗口內（與 history TTL 同值）；29:59 與 30:00 是運動主題，30:01 反問.
func TestAnalysisWindowBoundary(t *testing.T) {
	tests := []struct {
		name    string
		age     time.Duration
		wantAsk bool
	}{
		{"29m59s", 29*time.Minute + 59*time.Second, false},
		{"30m00s", 30 * time.Minute, false},
		{"30m01s", 30*time.Minute + time.Second, true},
		{"just now", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at := fixedNow.Add(-tt.age)
			a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(at, at)}, nil, false)
			got, err := a.Answer(context.Background(), "U1", "我是要你分析")
			if err != nil {
				t.Fatal(err)
			}
			if asked := got.Text == analysisAskBackText; asked != tt.wantAsk {
				t.Fatalf("ask-back = %v, want %v (reply %q)", asked, tt.wantAsk, got.Text)
			}
			wantCalls := 1
			if tt.wantAsk {
				wantCalls = 0
			}
			if len(c.reqs) != wantCalls {
				t.Errorf("completer calls = %d, want %d", len(c.reqs), wantCalls)
			}
		})
	}
}

// TestBareAnalysisWithOldRecordAsksBack 驗收 4 / 旅程 4：運動在 31 分鐘前，不叫模型，反問附「今天有運動」的選項.
func TestBareAnalysisWithOldRecordAsksBack(t *testing.T) {
	at := fixedNow.Add(-31 * time.Minute)
	a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(at, at)}, nil, false)
	got, err := a.Answer(context.Background(), "U1", "我是要你分析")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.reqs) != 0 {
		t.Fatalf("completer calls = %d, want 0", len(c.reqs))
	}
	if got.Text != analysisAskBackText || got.MentionsFood {
		t.Errorf("reply = %+v", got)
	}
	wantTexts(t, got, "分析今天的運動", "分析今天整體", "分析這週")
}

func TestBareAnalysisWithWorkoutAndMealAsksBack(t *testing.T) {
	w := fixedNow.Add(-5 * time.Minute)
	m := fixedNow.Add(-10 * time.Minute)
	a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(w, w)}, []meal.Meal{analysisMeal(m, m)}, false)
	got, err := a.Answer(context.Background(), "U1", "幫我分析")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.reqs) != 0 {
		t.Fatalf("completer calls = %d, want 0 (two topics: the program asks, the model must not pick)", len(c.reqs))
	}
	if got.Text != analysisAskBackText {
		t.Errorf("text = %q", got.Text)
	}
	wantTexts(t, got, "分析今天的運動", "分析今天的飲食", "分析今天整體", "分析這週")
}

// TestBareAnalysisWithBackdatedWorkoutAndMealAsksBack 驗收 4c：補記昨天的運動（DoneAt 昨天、CreateTime 3 分鐘前）+ 剛記的飲食，
// 兩類都在窗口內 → 反問；運動那顆選項不能因為「今天沒有運動」而消失（否則等於程式替客人挑了飲食）.
func TestBareAnalysisWithBackdatedWorkoutAndMealAsksBack(t *testing.T) {
	m := fixedNow.Add(-1 * time.Minute)
	a, c, _ := analysisFixture(
		[]workout.Workout{analysisWorkout(fixedNow.Add(-28*time.Hour), fixedNow.Add(-3*time.Minute))},
		[]meal.Meal{analysisMeal(m, m)}, false)
	got, err := a.Answer(context.Background(), "U1", "幫我分析")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.reqs) != 0 {
		t.Fatalf("completer calls = %d, want 0", len(c.reqs))
	}
	if got.Text != analysisAskBackText {
		t.Errorf("text = %q", got.Text)
	}
	wantTexts(t, got, "分析今天的運動", "分析今天的飲食", "分析今天整體", "分析這週")
}

func TestBareAnalysisWithNoRecordsAsksBack(t *testing.T) {
	a, c, _ := analysisFixture(nil, nil, false)
	got, err := a.Answer(context.Background(), "U1", "分析")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.reqs) != 0 {
		t.Fatalf("completer calls = %d, want 0", len(c.reqs))
	}
	if got.Text != analysisAskBackText {
		t.Errorf("text = %q", got.Text)
	}
	wantTexts(t, got, "分析今天整體", "分析這週")
}

// TestAskBackDoesNotWriteHistory 反問不寫 history：寫了，下一輪 prompt 會把固定句當成模型自己說過的話.
func TestAskBackDoesNotWriteHistory(t *testing.T) {
	a, c, h := analysisFixture(nil, nil, false)
	h.turns["U1"] = []Turn{{Question: "早安", Answer: "早安"}}
	if _, err := a.Answer(context.Background(), "U1", "分析"); err != nil {
		t.Fatal(err)
	}
	if got := h.turns["U1"]; len(got) != 1 || got[0].Question != "早安" {
		t.Errorf("history changed by an ask-back: %+v", got)
	}
	if len(c.reqs) != 0 {
		t.Errorf("completer calls = %d, want 0", len(c.reqs))
	}
}

// TestAskBackOptionTextsAreNeverBare 防無限反問：每一顆選項送回來都不能再被判成裸分析，label 不超過 LINE 的 20 字.
func TestAskBackOptionTextsAreNeverBare(t *testing.T) {
	m := fixedNow.Add(-1 * time.Minute)
	a, _, _ := analysisFixture(
		[]workout.Workout{analysisWorkout(fixedNow.Add(-28*time.Hour), fixedNow.Add(-3*time.Minute))},
		[]meal.Meal{analysisMeal(m, m)}, false)
	got, err := a.Answer(context.Background(), "U1", "分析")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Options) != 4 {
		t.Fatalf("options = %d, want all 4 to be checked", len(got.Options))
	}
	for _, o := range got.Options {
		if isBareAnalysis(o.Text) {
			t.Errorf("option text %q would be asked back again (infinite loop)", o.Text)
		}
		if n := utf8.RuneCountInString(o.Label); n == 0 || n > 20 {
			t.Errorf("label %q has %d runes, want 1..20", o.Label, n)
		}
	}
}

// TestAskBackTextSurvivesClaimFilters 固定句與選項文字不含會被 filterRecordClaims 命中的字樣.
func TestAskBackTextSurvivesClaimFilters(t *testing.T) {
	m := fixedNow.Add(-1 * time.Minute)
	a, _, _ := analysisFixture(
		[]workout.Workout{analysisWorkout(fixedNow.Add(-28*time.Hour), fixedNow.Add(-3*time.Minute))},
		[]meal.Meal{analysisMeal(m, m)}, false)
	got, err := a.Answer(context.Background(), "U1", "分析")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Options) == 0 {
		t.Fatal("no options to check")
	}
	texts := []string{analysisAskBackText}
	for _, o := range got.Options {
		texts = append(texts, o.Label, o.Text)
	}
	for _, s := range texts {
		out, _, removed := finalize(s)
		if removed != 0 || out != s {
			t.Errorf("finalize(%q) = %q removed=%d, want unchanged", s, out, removed)
		}
	}
}

// TestExplicitScopeAnalysisSkipsAskBack 有明確對象的分析不反問、照原流程叫模型；本週與運動加對應的主題行，其餘不加.
func TestExplicitScopeAnalysisSkipsAskBack(t *testing.T) {
	tests := []struct {
		q         string
		wantTopic string // 空字串 = prompt 不得有【分析主題】
	}{
		{"分析一下這週", "【分析主題】本週"},
		{"幫我分析本週的飲食", "【分析主題】本週"},
		{"分析今天的運動", "【分析主題】運動(今天)"},
		{"分析今天的飲食", ""},
		{"分析今天整體", ""},
		{"分析牛肉麵", ""},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			at := fixedNow.Add(-5 * time.Minute)
			a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(at, at)}, []meal.Meal{analysisMeal(at, at)}, false)
			got, err := a.Answer(context.Background(), "U1", tt.q)
			if err != nil || got.Text != analysisModelAnswer || len(got.Options) != 0 {
				t.Fatalf("got=%+v err=%v", got, err)
			}
			if len(c.reqs) != 1 {
				t.Fatalf("completer calls = %d, want 1", len(c.reqs))
			}
			p := c.reqs[0].Prompt
			switch {
			case tt.wantTopic == "" && strings.Contains(p, "【分析主題】"):
				t.Errorf("no topic line expected:\n%s", p)
			case tt.wantTopic != "" && !strings.Contains(p, tt.wantTopic):
				t.Errorf("prompt missing %q:\n%s", tt.wantTopic, p)
			}
		})
	}
}

// TestNonAnalysisQuestionUnchanged 非分析問答完全不變：不加主題區塊、不反問.
func TestNonAnalysisQuestionUnchanged(t *testing.T) {
	for _, q := range []string{"今天還能吃多少?", "晚餐吃什麼好？", "你好"} {
		t.Run(q, func(t *testing.T) {
			at := fixedNow.Add(-5 * time.Minute)
			a, c, _ := analysisFixture([]workout.Workout{analysisWorkout(at, at)}, nil, false)
			got, err := a.Answer(context.Background(), "U1", q)
			if err != nil || got.Text != analysisModelAnswer || len(got.Options) != 0 {
				t.Fatalf("got=%+v err=%v", got, err)
			}
			if len(c.reqs) != 1 || strings.Contains(c.reqs[0].Prompt, "【分析主題】") || !strings.Contains(c.reqs[0].Prompt, "【問題】\n"+q) {
				t.Errorf("non-analysis prompt changed: calls=%d", len(c.reqs))
			}
		})
	}
}

// TestReanalysisKeywordNotCaptured 「重新分析」是規則 3 的重估食物熱量，不能被攔成反問、也不加主題.
func TestReanalysisKeywordNotCaptured(t *testing.T) {
	for _, q := range []string{"重新分析", "重新分析一下", "幫我重新分析"} {
		t.Run(q, func(t *testing.T) {
			at := fixedNow.Add(-5 * time.Minute)
			a, c, h := analysisFixture([]workout.Workout{analysisWorkout(at, at)}, nil, false)
			h.turns["U1"] = []Turn{{Question: "牛肉麵多少大卡", Answer: "牛肉麵約 550 大卡。"}}
			got, err := a.Answer(context.Background(), "U1", q)
			if err != nil || got.Text != analysisModelAnswer {
				t.Fatalf("got=%+v err=%v", got, err)
			}
			if len(c.reqs) != 1 || strings.Contains(c.reqs[0].Prompt, "【分析主題】") {
				t.Errorf("re-analysis must reach the model untouched: calls=%d", len(c.reqs))
			}
		})
	}
}
