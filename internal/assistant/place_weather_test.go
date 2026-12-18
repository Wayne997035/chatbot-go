package assistant

import (
	"context"
	"strings"
	"testing"
)

// stubPlaceWeather 問題提到地點時回 byQ[問題]；和 *weather.UserLocations 一樣也有 ForUser（上次查詢的地點 last），
// 問答若又拿它補背景，TestAnswerWeatherContextFollowsQuestion 會看到 last.
type stubPlaceWeather struct {
	last string
	byQ  map[string]string
}

func (s stubPlaceWeather) ForUser(context.Context, string) string { return s.last }

func (s stubPlaceWeather) ForQuestion(_ context.Context, q string) string { return s.byQ[q] }

// [F1215-62] 正式環境：問士林、內湖，問答一律回「我手上只有中正區」. 問題提到地點 → 背景只有那些地點.
// [F1215-70] 沒提到地點 → 不帶任何地點的預報，包括上次查詢的地點（聊「天氣很好」會被答成上次查的地方）.
func TestAnswerWeatherContextFollowsQuestion(t *testing.T) {
	last := "使用者上次查詢的地點（台北市中正區，不一定是這次問的地點）天氣：12小時降雨機率 60%"
	asked := "使用者這次問到的地點天氣（最新預報）：台北市士林區：12小時降雨機率 70%；台北市內湖區：12小時降雨機率 50%"
	w := stubPlaceWeather{last: last, byQ: map[string]string{"士林內湖得天氣如何": asked}}

	c := &fakeCompleter{answers: []string{"士林降雨機率 70%、內湖 50%，記得帶傘"}}
	a, _ := newTestAssistant(c, false)
	a.weather = w
	if _, err := a.Answer(context.Background(), "U1", "士林內湖得天氣如何"); err != nil {
		t.Fatal(err)
	}
	p := c.reqs[len(c.reqs)-1].Prompt
	if !strings.Contains(p, "台北市士林區") || !strings.Contains(p, "台北市內湖區") || strings.Contains(p, "中正區") {
		t.Errorf("the context must carry the asked places and nothing else:\n%s", p)
	}

	for _, q := range []string{"今天要帶傘嗎", "天氣很好呢"} {
		c2 := &fakeCompleter{answers: []string{"好的"}}
		a2, _ := newTestAssistant(c2, false)
		a2.weather = w
		if _, err := a2.Answer(context.Background(), "U1", q); err != nil {
			t.Fatal(err)
		}
		if p := c2.reqs[len(c2.reqs)-1].Prompt; strings.Contains(p, "中正區") || strings.Contains(p, "降雨機率") {
			t.Errorf("%q: without a place in the question no place's forecast goes into the context:\n%s", q, p)
		}
	}
}

// [F1215-62] 規則 5：問到的地點沒列在資料裡時，NEVER 拿別的地點代替、NEVER 說只有某地的資料.
func TestSystemPromptForbidsSubstitutingPlaces(t *testing.T) {
	i5, i6 := strings.Index(systemPrompt, "\n5. "), strings.Index(systemPrompt, "\n6. ")
	rule5 := systemPrompt[i5:i6]
	for _, want := range []string{"不要拿別的地點", "上次查詢的地點", "不要說你只有某個地點的資料"} {
		if !strings.Contains(rule5, want) {
			t.Errorf("rule 5 lacks %q: %s", want, rule5)
		}
	}
}

// [F1215-69] 規則 5：不叫使用者照規則重打地名；有按鈕就請他按「查天氣」按鈕，沒有才請他傳送位置（決策 e27e61fb ②）.
func TestSystemPromptPointsToPlaceButtons(t *testing.T) {
	i5, i6 := strings.Index(systemPrompt, "\n5. "), strings.Index(systemPrompt, "\n6. ")
	rule5 := systemPrompt[i5:i6]
	for _, want := range []string{"回答下方附查天氣按鈕的地點", "按那個按鈕", "傳送位置"} {
		if !strings.Contains(rule5, want) {
			t.Errorf("rule 5 lacks %q: %s", want, rule5)
		}
	}
	if strings.Contains(rule5, "單獨傳那個地名") {
		t.Errorf("rule 5 must not ask the user to retype the place: %s", rule5)
	}
}

// buttonPlaceWeather 在 stubPlaceWeather 之外回答「回答下方會附查天氣按鈕的地點」.
type buttonPlaceWeather struct {
	stubPlaceWeather
	buttons map[string][]string
}

func (b buttonPlaceWeather) ButtonPlacesFor(_ context.Context, q string) []string {
	return b.buttons[q]
}

// [F1215-69] 背景行列出回答下方實際會附按鈕的地點，模型照它講「按下方按鈕」；沒有按鈕就沒有這一行.
func TestAnswerContextListsButtonPlaces(t *testing.T) {
	w := buttonPlaceWeather{
		buttons: map[string][]string{"那士林呢": {"台北市士林區"}},
	}
	c := &fakeCompleter{answers: []string{"士林的天氣可以按下方按鈕查"}}
	a, _ := newTestAssistant(c, false)
	a.weather = w
	if _, err := a.Answer(context.Background(), "U1", "那士林呢"); err != nil {
		t.Fatal(err)
	}
	if p := c.reqs[len(c.reqs)-1].Prompt; !strings.Contains(p, "回答下方附查天氣按鈕的地點：台北市士林區") {
		t.Errorf("context must list the button places:\n%s", p)
	}
	c2 := &fakeCompleter{answers: []string{"可以多喝水"}}
	a2, _ := newTestAssistant(c2, false)
	a2.weather = w
	if _, err := a2.Answer(context.Background(), "U1", "我要怎麼成功減重"); err != nil {
		t.Fatal(err)
	}
	if p := c2.reqs[len(c2.reqs)-1].Prompt; strings.Contains(p, "查天氣按鈕") {
		t.Errorf("no button places, no button line:\n%s", p)
	}
}

// [F1215-69] 記錄又問的合併回覆會拿掉回答的快速回覆（also_ask.go mergeAlsoAskReplies）→ 背景不放按鈕行，模型不會叫人按不存在的按鈕.
func TestRecordAndAskHasNoButtonLine(t *testing.T) {
	w := buttonPlaceWeather{buttons: map[string][]string{"那士林呢": {"台北市士林區"}}}
	c := &fakeCompleter{answers: []string{"好的"}}
	a, _ := newTestAssistant(c, false)
	a.weather = w
	if _, err := a.AnswerWith(context.Background(), "U1", "那士林呢", Hints{Recorded: RecordedWorkout}); err != nil {
		t.Fatal(err)
	}
	if p := c.reqs[len(c.reqs)-1].Prompt; strings.Contains(p, "查天氣按鈕") {
		t.Errorf("record-and-ask drops quick replies, so no button line:\n%s", p)
	}
}
