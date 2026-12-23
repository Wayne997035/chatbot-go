//go:build liveeval

package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/storage/database/quakereport"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestLiveQuakeAnswer 真模型寫地震回覆的第一行，量「檢查有多常把合理的句子擋掉」. 平常的 go test 與 CI 不會編進來：
//
//	GROQ_API_KEY_FILE=<金鑰檔> go test -tags liveeval ./internal/webhook/ -run TestLiveQuakeAnswer -v -count=1
//
// 印出每次的句子給人看；印得出來的低於 80% 即紅.
func TestLiveQuakeAnswer(t *testing.T) {
	client := &http.Client{Timeout: 60 * time.Second}
	r := ai.NewRouter(
		&ai.Settings{},
		ai.NewGemini(liveWeekKey(t, "GEMINI_API_KEY_FILE"), client),
		ai.NewGroq(liveWeekKey(t, "GROQ_API_KEY_FILE"), client),
		ai.NewNVIDIA(liveWeekKey(t, "NVIDIA_API_KEY_FILE"), client),
		ai.NewClaude(liveWeekKey(t, "ANTHROPIC_API_KEY_FILE"), ""),
	)
	if len(r.Configured()) == 0 {
		t.Fatal("沒有任何可用的 AI 金鑰（*_API_KEY_FILE）")
	}
	items := []quakereport.Report{
		quakeRec(t, quakereport.KindEarthquake, "2026-12-23 09:50", "花蓮縣政府南南西方  27.3  公里 (位於花蓮縣壽豐鄉)"),
		quakeRec(t, quakereport.KindEarthquake, "2026-12-23 09:20", "宜蘭縣政府東方  45.1  公里 (位於臺灣東部海域)"),
	}
	var lines, epicenters []string
	for i := range items {
		lines, epicenters = append(lines, quakeLine(&items[i])), append(epicenters, quakeEpicenter(&items[i]))
	}
	completer := NewRouterWeekCompleter(r)
	total, printed := 0, 0
	for _, question := range []string{"剛剛有地震嗎", "花蓮剛剛有地震嗎", "板橋剛剛有地震嗎", "有地震喔"} {
		prompt, err := json.Marshal(map[string]any{"question": question, "reports": lines})
		if err != nil {
			t.Fatal(err)
		}
		for range 5 {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			text, ok := completer.CompleteJSON(ctx, quakeAnswerSystem, string(prompt), func(raw string) bool {
				answer := parseQuakeAnswer(raw)
				accepted := quakeAnswerOK(answer, epicenters)
				if !accepted {
					t.Logf("%s 不收：%q", question, answer)
				}
				return accepted
			})
			cancel()
			if question != "板橋剛剛有地震嗎" { // 列出的地震不在板橋：照問句答就該擋掉，只印不計
				total++
				if ok {
					printed++
				}
			}
			t.Logf("%s → %q", question, parseQuakeAnswer(text))
			time.Sleep(4 * time.Second) // 供應商每分鐘限流
		}
	}
	t.Logf("LIVEEVAL QUAKE ANSWER: printed=%d/%d", printed, total)
	if printed*10 < total*8 {
		t.Errorf("印出 %d/%d，低於 80%%", printed, total)
	}
}
