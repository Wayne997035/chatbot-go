package assistant

import (
	"context"
	"strings"
	"testing"
)

// stubPlaceWeather 上次查詢的地點 last；問題提到地點時回 byQ[問題].
type stubPlaceWeather struct {
	last string
	byQ  map[string]string
}

func (s stubPlaceWeather) ForUser(context.Context, string) string { return s.last }

func (s stubPlaceWeather) ForQuestion(_ context.Context, q string) string { return s.byQ[q] }

// [F1215-62] 正式環境：問士林、內湖，問答一律回「我手上只有中正區」. 問題提到地點 → 背景只有那些地點；沒提到 → 才帶上次查詢的地點.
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
		t.Errorf("asked places must replace the last queried place in the context:\n%s", p)
	}

	c2 := &fakeCompleter{answers: []string{"今天中正區會下雨，記得帶傘"}}
	a2, _ := newTestAssistant(c2, false)
	a2.weather = w
	if _, err := a2.Answer(context.Background(), "U1", "今天要帶傘嗎"); err != nil {
		t.Fatal(err)
	}
	if p := c2.reqs[len(c2.reqs)-1].Prompt; !strings.Contains(p, "不一定是這次問的地點") {
		t.Errorf("without a place in the question the last queried place stays, labeled:\n%s", p)
	}
}

// [F1215-62] 規則 5：問到的地點沒列在資料裡時，NEVER 拿別的地點代替、NEVER 說只有某地的資料，請他單獨傳那個地名.
func TestSystemPromptForbidsSubstitutingPlaces(t *testing.T) {
	i5, i6 := strings.Index(systemPrompt, "\n5. "), strings.Index(systemPrompt, "\n6. ")
	rule5 := systemPrompt[i5:i6]
	for _, want := range []string{"不要拿別的地點", "上次查詢的地點", "不要說你只有某個地點的資料", "單獨傳那個地名"} {
		if !strings.Contains(rule5, want) {
			t.Errorf("rule 5 lacks %q: %s", want, rule5)
		}
	}
}
