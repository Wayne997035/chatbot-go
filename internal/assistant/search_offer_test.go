package assistant

import (
	"chatbot-go/internal/storage/database/meal"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"errors"
	"strings"
	"testing"
)

func newSearchAssistant(c *fakeCompleter, on bool) (*Assistant, *memHistory) {
	h := &memHistory{turns: map[string][]Turn{}}
	a := New(&Config{
		Completer: c, History: h, Order: []string{"claude"}, SearchOffer: on,
		Meals: &stubMeals{}, Workouts: &stubWorkouts{}, Profiles: &stubProfiles{},
	})
	return a, h
}

// [F1227-30] 標記的各種寫法都剝掉並算要查；不是標記的原樣保留.
func TestSearchMarkerStripped(t *testing.T) {
	long := strings.Repeat("好", maxAnswerRunes)
	tests := []struct {
		name, in, want string
		offer          bool
	}{
		{"尾端", "通常十月開打。\n[[SEARCH]]", "通常十月開打。", true},
		{"句中", "通常十月開打。[[SEARCH]]以公告為準。", "通常十月開打。以公告為準。", true},
		{"小寫", "通常十月開打。[[search]]", "通常十月開打。", true},
		{"空白且缺右括號", "通常十月開打。[[ Search ]", "通常十月開打。", true},
		{"單括號", "通常十月開打。[SEARCH]", "通常十月開打。", true},
		{"結尾截斷", "通常十月開打。[[SEA", "通常十月開打。", true},
		{"單括號缺右括號", "通常十月開打。\n[SEARCH", "通常十月開打。", true},
		{"全形單括號", "通常十月開打。【SEARCH】", "通常十月開打。", true},
		{"全形雙括號", "通常十月開打。［［SEARCH］］", "通常十月開打。", true},
		{"帶關鍵字", "通常十月開打。[[SEARCH：流感疫苗]]", "通常十月開打。", true},
		{"右括號多一個", "通常十月開打。[SEARCH]]", "通常十月開打。", true},
		{"包在反引號裡", "通常十月開打。\n`[[SEARCH]]`", "通常十月開打。", true},
		{"超過字數上限仍認得尾端標記", long + "[[SEARCH]]", long, true},
		{"數字註記", "[1] 份量約 85 公克", "[1] 份量約 85 公克", false},
		{"只有兩個左括號", "符號是 [[", "符號是 [[", false},
		{"句中的單括號缺右括號", "在 [search 頁籤] 裡找", "在 [search 頁籤] 裡找", false},
		{"沒有括號的字", "可以用 search engine 找", "可以用 search engine 找", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeCompleter{answers: []string{tt.in}}
			a, h := newSearchAssistant(c, true)
			got, err := a.Answer(context.Background(), "U1", "今年流感疫苗何時開打")
			if err != nil {
				t.Fatalf("in=%q err=%v", tt.in, err)
			}
			if got.Text != tt.want || got.OfferSearch != tt.offer {
				t.Errorf("Text = %q, OfferSearch = %v; want %q, %v", got.Text, got.OfferSearch, tt.want, tt.offer)
			}
			if turns := h.turns["U1"]; len(turns) != 1 || turns[0].Answer != tt.want {
				t.Errorf("history = %+v, want one turn %q", turns, tt.want)
			}
		})
	}
	for _, only := range []string{"[SEARCH]", "[[SEARCH]]"} {
		t.Run("整則只有 "+only, func(t *testing.T) {
			c := &fakeCompleter{answers: []string{only}}
			a, h := newSearchAssistant(c, true)
			got, err := a.Answer(context.Background(), "U1", "今年流感疫苗何時開打")
			if len(c.reqs) == 0 || c.reqs[0].Accept(only) {
				t.Errorf("row %q: Accept = true, want false", only)
			}
			if !errors.Is(err, ErrUnavailable) || got != nil || len(h.turns["U1"]) != 0 {
				t.Errorf("got = %+v, err = %v, history = %d; want nil, ErrUnavailable, 0", got, err, len(h.turns["U1"]))
			}
		})
	}
}

// [F1227-31] 關閉時 System 與輸出同現行；開啟時後綴接在最後.
func TestSearchOfferOffByDefault(t *testing.T) {
	const raw = "答 [[SEARCH]]"
	tests := []struct {
		name            string
		on, whitelisted bool
		system, want    string
	}{
		{"關閉", false, false, systemPrompt, raw},
		{"關閉且名單內", false, true, systemPrompt + systemPromptLookup, raw},
		{"開啟", true, false, systemPrompt + systemPromptSearchOffer, "答"},
		{"開啟且名單內", true, true, systemPrompt + systemPromptLookup + systemPromptSearchOffer, "答"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &lkAI{plan: `{"need_records":false,"from":"","to":"","kinds":[]}`, answers: []string{raw}}
			users := []string{}
			if tt.whitelisted {
				users = []string{lkUser}
			}
			h := &memHistory{turns: map[string][]Turn{}}
			a := New(&Config{Completer: c, History: h, LookupUsers: users, SearchOffer: tt.on})
			got, err := a.Answer(context.Background(), lkUser, "今年流感疫苗何時開打")
			if err != nil {
				t.Fatal(err)
			}
			_, finals := c.split()
			if len(finals) != 1 || finals[0].System != tt.system {
				t.Fatalf("answer requests = %d, System suffix wrong", len(finals))
			}
			if got.Text != tt.want || got.OfferSearch != tt.on || h.turns[lkUser][0].Answer != tt.want {
				t.Errorf("Text = %q, OfferSearch = %v; want %q, %v", got.Text, got.OfferSearch, tt.want, tt.on)
			}
			if a.SearchOfferEnabled() != tt.on {
				t.Errorf("SearchOfferEnabled() = %v, want %v", a.SearchOfferEnabled(), tt.on)
			}
		})
	}
	var none *Assistant
	if none.SearchOfferEnabled() {
		t.Error("nil Assistant: SearchOfferEnabled() = true, want false")
	}
}

// [F1227-32] 有標記也不出按鈕的情況；對照列要出.
func TestSearchOfferConditions(t *testing.T) {
	const marked = "通常十月開打。\n[[SEARCH]]"
	tests := []struct {
		name, question, answer string
		hints                  Hints
		offer                  bool
	}{
		{"一般問題", "今年流感疫苗何時開打", marked, Hints{}, true},
		{"改紀錄", "今年流感疫苗何時開打", marked, Hints{EditTried: true}, false},
		{"剛記一餐", "今年流感疫苗何時開打", marked, Hints{Recorded: RecordedMeal}, false},
		{"剛記運動", "今年流感疫苗何時開打", marked, Hints{Recorded: RecordedWorkout}, false},
		{"分析追問", "分析這週", marked, Hints{}, false},
		{"可記成一餐", "牛肉麵", "約 550 大卡。\n[[MEAL]]\n[[SEARCH]]", Hints{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeCompleter{answers: []string{tt.answer}}
			a, _ := newSearchAssistant(c, true)
			got, err := a.AnswerWith(context.Background(), "U1", tt.question, tt.hints)
			if err != nil {
				t.Fatal(err)
			}
			if len(c.reqs) != 1 || got.OfferSearch != tt.offer {
				t.Errorf("requests = %d, OfferSearch = %v; want 1, %v", len(c.reqs), got.OfferSearch, tt.offer)
			}
		})
	}
	for _, tt := range []struct {
		name     string
		workouts []workout.Workout
		offer    bool
	}{
		{"查到紀錄", []workout.Workout{lkWorkout(lkUser, "深蹲", lkAt(12, 8, 19, 0))}, false},
		{"查了但 0 筆", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &lkAI{plan: planY, answers: []string{marked}}
			e := lkSetup(t, []string{lkUser}, c, []meal.Meal{}, tt.workouts)
			e.a.searchOffer = true
			got := e.ask(t, context.Background(), lkUser, "昨天做了什麼運動")
			if got.OfferSearch != tt.offer {
				t.Errorf("OfferSearch = %v, want %v", got.OfferSearch, tt.offer)
			}
		})
	}
}
