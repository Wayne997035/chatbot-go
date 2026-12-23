//go:build liveeval

package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/weather"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// TestLiveWeekAnalysis 真模型寫一週建議，量「驗證規則有多常把建議擋光」. 平常的 go test 與 CI 不會編進來；user 手動執行：
//
//	GROQ_API_KEY_FILE=<金鑰檔> go test -tags liveeval ./internal/webhook/ -run TestLiveWeekAnalysis -v -count=1
//
// 每個情境印出整則回覆給人看；印出來的 AI 句子低於應有的 90%（每個地點四句），或超過 10% 的地點提到資料裡沒有的紫外線 / 風勢即紅（夾具沒有這兩項）.
func TestLiveWeekAnalysis(t *testing.T) {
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
	now := weekContentNow(21)
	// 氣象署一週預報的降雨機率常只有前三天，後面幾天是空的：主要情境都用這個形狀.
	week := weekContentWeek()
	for i := range week {
		if week[i].ElementName == "PoP12h" && week[i].StartTime[:10] > "2026-12-23" {
			week[i].Value = "-"
		}
	}
	flat := func(minT, maxT, pop, wx string) []weatherstore.ForecastElement {
		out := append([]weatherstore.ForecastElement(nil), week...)
		for i := range out {
			switch out[i].ElementName {
			case "MinT":
				out[i].Value = minT
			case "MaxT":
				out[i].Value = maxT
			case "PoP12h":
				if out[i].Value != "-" {
					out[i].Value = pop
				}
			case "Wx":
				out[i].Value = wx
			}
		}
		return out
	}
	rainy, dry, cold := flat("15", "18", "90", "雨"), flat("22", "31", "0", "晴"), flat("-3", "4", "20", "陰")
	places := func(weeks ...[]weatherstore.ForecastElement) []weather.WeekPlace {
		var out []weather.WeekPlace
		for i, w := range weeks {
			out = append(out, weather.WeekPlace{
				Label: "地點" + strconv.Itoa(i+1), Forecast: &weatherstore.WeatherForecast{Week: w},
			})
		}
		return out
	}
	reMadeUp := regexp.MustCompile("紫外線|風勢|風速|風大|風小|無風|強風")
	// 程式寫的那句後面沒有接 AI 的句子 = 那一句被驗證拿掉了.
	reLeadOnly := regexp.MustCompile(`(?m)^(下雨|最適合出門):(降雨機率都不高|每天都有雨|沒有特別適合的日子|每天都可以|週[一二三四五六日](、週[一二三四五六日])*)(（[^）]*）)?。$`)
	total, printed, madeUp := 0, 0, 0
	for _, tc := range []struct {
		text, from, to string
		places         []weather.WeekPlace
	}{
		{"分析內湖這週天氣", "2026-12-21", "2026-12-27", places(week)},
		{"內湖明天天氣", "2026-12-22", "2026-12-22", places(week)},
		{"這週末內湖天氣", "2026-12-26", "2026-12-27", places(week)},
		{"內湖這週會一直下雨嗎", "2026-12-21", "2026-12-27", places(rainy)},
		{"內湖這週可以去爬山嗎", "2026-12-21", "2026-12-27", places(dry)},
		{"這週會很冷嗎", "2026-12-21", "2026-12-27", places(cold)},
		{"士林跟內湖接下來天氣怎樣", "2026-12-21", "2026-12-27", places(week, dry)},
		{"週三要不要帶傘", "2026-12-23", "2026-12-23", places(week)},
		{"五個地方這週天氣", "2026-12-21", "2026-12-27", places(week, rainy, dry, cold, week)},
	} {
		var msgs []string
		for attempt := range 3 {
			ai := &liveWeekAI{t: t, inner: NewRouterWeekCompleter(r)}
			ctx, cancel := context.WithTimeout(context.Background(), weekAnalysisTimeout)
			msgs = weather.BuildWeekReply(ctx, ai, &weather.WeekRequest{
				Places: tc.places, Now: now, From: tc.from, To: tc.to, UserText: tc.text,
			})
			cancel()
			if ai.answered || attempt == 2 { // 有模型回答過就照算；三次都沒有任何模型回答也照算 0 句
				break
			}
			t.Logf("%s：沒有任何模型回答，30 秒後再試", tc.text)
			time.Sleep(30 * time.Second)
		}
		reply := strings.Join(msgs, "\n---\n")
		n := -len(reLeadOnly.FindAllString(reply, -1))
		for _, h := range []string{"下雨:", "最適合出門:", "穿著:", "戶外運動:"} {
			n += strings.Count(reply, "\n"+h)
		}
		total, printed = total+len(tc.places), printed+n
		for _, place := range strings.Split(reply, "\n---\n") {
			if reMadeUp.MatchString(place) {
				madeUp++
			}
		}
		t.Logf("%s（AI 句子 %d/%d）\n%s", tc.text, n, 4*len(tc.places), reply)
		time.Sleep(8 * time.Second) // 供應商每分鐘限流
	}
	t.Logf("LIVEEVAL WEEK ANALYSIS: sentences=%d/%d made_up=%d/%d", printed, 4*total, madeUp, total)
	if madeUp*10 > total {
		t.Errorf("%d/%d 個地點提到資料裡沒有的紫外線或風勢", madeUp, total)
	}
	if printed*10 < 4*total*9 {
		t.Errorf("AI 句子 %d/%d 低於 90%%", printed, 4*total)
	}
}

// liveWeekAI 記下有沒有任何模型真的回答過（限流與逾時不算回答）.
type liveWeekAI struct {
	t        *testing.T
	inner    weather.WeekCompleter
	answered bool
}

func (a *liveWeekAI) CompleteJSON(ctx context.Context, system, prompt string, accept func(string) bool) (string, bool) {
	return a.inner.CompleteJSON(ctx, system, prompt, func(text string) bool {
		a.answered = true
		if !accept(text) {
			a.t.Logf("被擋的回答（原因見上一行 log）：%s", text) // 夾具資料，不含使用者內容
			return false
		}
		return true
	})
}

// liveWeekKey 金鑰只從檔案讀進記憶體，不印出；沒設定回空字串（該供應商不啟用）.
func liveWeekKey(t *testing.T, env string) string {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatalf("%s 指到的檔案讀不到（不印內容）: %v", env, err)
	}
	return strings.TrimSpace(string(b))
}
