package webhook

import (
	"chatbot-go/internal/intent"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// [F1215-60][F1215-61] 整份意圖語料與反向清單逐句走完整路由（全台官方地名）：不是查天氣的句子 NEVER 回天氣 ——
// AI 判 none/low（正式環境把地名判成 none 的那條路）與 AI 停用（legacy 路徑）兩種都守.
func TestCorpusThroughRouterNeverRepliesWeather(t *testing.T) {
	raw, err := os.ReadFile("../intent/testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		ID         string `json:"id"`
		Text       string `json:"text"`
		WantIntent string `json:"want_intent"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	for _, r := range rows {
		if r.WantIntent != intent.WeatherQuery && strings.TrimSpace(r.Text) != "" {
			texts[r.ID] = r.Text
		}
	}
	for i, s := range chatWithPlaces {
		texts["chat-"+string(rune('a'+i))] = s
	}
	if len(texts) < 150 {
		t.Fatalf("sentences = %d, want the full corpus plus the chat list", len(texts))
	}
	entries := allTownshipEntries()
	reachedAI := 0
	for id, text := range texts {
		for _, withAI := range []bool{true, false} {
			f := newPlacesFixtureWith(t, answerJSON("none", "", "low"), withAI, entries)
			f.h.handleTextMessage(context.Background(), "U1", text, "tok")
			if withAI && f.ai.calls > 0 {
				reachedAI++
			}
			if len(f.api.replies) != 1 {
				t.Errorf("%s %q (AI=%v): replies = %d, want 1", id, text, withAI, len(f.api.replies))
			}
			for _, r := range f.api.replies {
				b, _ := json.Marshal(r)
				if strings.Contains(string(b), "降雨機率") {
					t.Errorf("%s %q (AI=%v) replied a weather forecast: %.160s", id, text, withAI, b)
				}
			}
		}
	}
	// 固定指令（說明、訂閱）在 AI 之前處理；其餘都要送到意圖 AI，代表「只有地名」步驟沒有搶走.
	if reachedAI < len(texts)-5 {
		t.Errorf("only %d of %d sentences reached the intent AI; the place-only step is taking chat", reachedAI, len(texts))
	}
}
