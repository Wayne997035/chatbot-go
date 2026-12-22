package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/intent"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// [F1221-22] 一週回覆內容：真路由 + 真 intent.DateRange + 真 weather.BuildWeekReply（不換接縫）；只有分類器、一週 AI、LINE、預報庫是假的.

var weekContentTaipei = time.FixedZone("CST", 8*3600)

// weekContentNow 2026-12 的某一天 12:00 台灣時間.
func weekContentNow(day int) time.Time {
	return time.Date(2026, 12, day, 12, 0, 0, 0, weekContentTaipei)
}

// weekContentWeek 12/21~12/27 每天 06-18、18-06 兩段（照氣象署寫入的時段字串形）.
func weekContentWeek() []weatherstore.ForecastElement {
	days := []struct {
		day                  int
		minT, maxT, pop, wxd string
	}{
		{21, "18", "24", "30", "多雲"},
		{22, "16", "20", "70", "陰短暫雨"},
		{23, "17", "22", "40", "多雲"},
		{24, "18", "23", "20", "晴時多雲"},
		{25, "19", "25", "10", "晴"},
		{26, "17", "21", "50", "陰"},
		{27, "16", "19", "60", "陰短暫雨"},
	}
	var out []weatherstore.ForecastElement
	for _, d := range days {
		morning := time.Date(2026, 12, d.day, 6, 0, 0, 0, weekContentTaipei)
		for _, seg := range [][2]time.Time{
			{morning, morning.Add(12 * time.Hour)},
			{morning.Add(12 * time.Hour), morning.Add(24 * time.Hour)},
		} {
			for _, e := range [][2]string{{"MinT", d.minT}, {"MaxT", d.maxT}, {"PoP12h", d.pop}, {"Wx", d.wxd}} {
				out = append(out, weatherstore.ForecastElement{
					ElementName: e[0], Description: e[0], Value: e[1],
					StartTime: seg[0].Format(time.RFC3339), EndTime: seg[1].Format(time.RFC3339),
				})
			}
		}
	}
	return out
}

// newWeekContentFixture 全台官方清單；台北市內湖區、士林區帶 week（nil = 只有 Elements 與 NextDays）；時鐘固定在 now.
func newWeekContentFixture(
	t *testing.T, now time.Time, week []weatherstore.ForecastElement, res *intent.Decision,
) (*intentFixture, *aiT2Classifier) {
	t.Helper()
	entries := allTownshipEntries()
	byDistrict := make(map[string][]weatherstore.WeatherForecast)
	for _, e := range entries {
		fc := forecastOf(e.City, e.District)
		if e.City == "台北市" && (e.District == "內湖區" || e.District == "士林區") {
			fc.Week = week
			fc.NextDays = []weatherstore.ForecastElement{{
				ElementName: "PoP12h", Description: "12小時降雨機率", Value: "70",
				StartTime: now.AddDate(0, 0, 1).Format(time.RFC3339),
			}}
		}
		byDistrict[e.District] = append(byDistrict[e.District], fc)
	}
	f := newIntentFixture(t, "")
	repo := &namedWeatherRepo{byDistrict: byDistrict, districts: entries}
	lookup := weather.NewLookup(repo, nil, 60)
	locs := weather.NewUserLocations(nil, lookup)
	c := &aiT2Classifier{res: *res}
	f.h = NewWebhookHandlerWithOptions(f.api.client, nil, lookup, f.alert, f.conv, bareGeo(), repo).
		WithAssistant(assistant.New(&assistant.Config{Completer: f.qa, Weather: locs}), locs).
		WithIntent(c).
		WithAdvisor(weather.NewAdvisor())
	f.h.clock = func() time.Time { return now }
	return f, c
}

// weekContentQuery 帶日期範圍的 weather_query；from 為空 = 不帶範圍.
func weekContentQuery(place, from, to string) *intent.Decision {
	args := map[string]string{"place": place}
	if from != "" {
		args[intent.ArgFrom], args[intent.ArgTo] = from, to
	}
	return &intent.Decision{Intent: intent.WeatherQuery, Args: args, Confidence: intent.ConfidenceHigh}
}

// weekContentAI 假一週 AI：照送進來的逐日資料組出合格 JSON（每個「地點 pN」一筆），或回不可用.
type weekContentAI struct {
	t           *testing.T
	calls       int
	unavailable bool
}

func (a *weekContentAI) CompleteJSON(_ context.Context, _, prompt string, accept func(string) bool) (text string, ok bool) {
	a.calls++
	if a.unavailable {
		return "", false
	}
	text = weekContentAnswer(a.t, prompt)
	if accept == nil || !accept(text) {
		a.t.Fatalf("the fake answer is rejected by accept, so the AI path would silently be skipped:\n%s\nprompt:\n%s", text, prompt)
	}
	return text, true
}

var (
	weekContentPlaceLine = regexp.MustCompile(`^地點 (p\d+)：$`)
	weekContentDayLine   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})（.*降雨機率:(\d+)`)
)

// weekContentAnswer rain_days = 降雨機率最高那天；best_day = 最低且不是那天（只有一天時空字串）.
func weekContentAnswer(t *testing.T, prompt string) string {
	t.Helper()
	type day struct {
		date string
		pop  int
	}
	var ids []string
	days := map[string][]day{}
	for _, line := range strings.Split(prompt, "\n") {
		if m := weekContentPlaceLine.FindStringSubmatch(line); m != nil {
			ids = append(ids, m[1])
		} else if m := weekContentDayLine.FindStringSubmatch(line); m != nil && len(ids) > 0 {
			pop, err := strconv.Atoi(m[2])
			if err != nil {
				t.Fatalf("bad PoP in %q: %v", line, err)
			}
			id := ids[len(ids)-1]
			days[id] = append(days[id], day{m[1], pop})
		}
	}
	if len(ids) == 0 {
		t.Fatalf("no place in the prompt:\n%s", prompt)
	}
	var wa weather.WeekAnalysis
	for _, id := range ids {
		if len(days[id]) == 0 {
			t.Fatalf("no day line for %s in the prompt:\n%s", id, prompt)
		}
		rain := days[id][0]
		for _, d := range days[id] {
			if d.pop > rain.pop {
				rain = d
			}
		}
		best := day{}
		for _, d := range days[id] {
			if d.date != rain.date && (best.date == "" || d.pop < best.pop) {
				best = d
			}
		}
		wa.Places = append(wa.Places, weather.PlaceAnalysis{
			ID: id, RainDays: []string{rain.date}, RainText: "出門記得帶傘", BestDay: best.date,
			BestText: "挑雨勢較小的時段出門", ClothingText: "早晚偏涼，建議多帶一件外套", OutdoorText: "風勢不大，適合散步",
		})
	}
	raw, err := json.Marshal(wa)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var weekContentDailyLine = regexp.MustCompile(`(?m)^(\d{1,2}/\d{1,2})\(.\) `)

// weekContentDates 回覆裡每日行開頭的 M/D.
func weekContentDates(text string) []string {
	var out []string
	for _, m := range weekContentDailyLine.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// weekContentOnly 這則訊息恰好一次 Reply、一則訊息；回傳它.
func weekContentOnly(t *testing.T, f *intentFixture) weekReplyMsg {
	t.Helper()
	msgs := weekReplyMsgs(t, f)
	if len(f.api.replies) != 1 || len(msgs) != 1 {
		t.Fatalf("replies = %d messages = %+v, want one reply with one message", len(f.api.replies), msgs)
	}
	return msgs[0]
}

// [F1221-22][V4] 「明天」走一週分析：地點、範圍標題、每日行、四段建議、查地點按鈕；沒帶範圍的同一句回今天卡.
func TestWeekReplyContentRoute(t *testing.T) {
	const text = "內湖明天天氣"
	t.Run("with range answers the analysis", func(t *testing.T) {
		f, _ := newWeekContentFixture(t, weekContentNow(21), weekContentWeek(), weekContentQuery("內湖", "2026-12-22", "2026-12-22"))
		ai := &weekContentAI{t: t}
		f.h.WithWeekAnalysis(ai)
		f.say(t, text)
		msgs := weekReplyMsgs(t, f)
		if len(msgs) == 0 {
			t.Fatal("no message")
		}
		var parts []string
		for _, m := range msgs {
			parts = append(parts, m.Text)
		}
		reply := strings.Join(parts, "\n")
		mustContain(t, reply, "台北市 內湖區", "12/22(二)天氣:", "12/22(二) 陰短暫雨 16-20°C 降雨70%")
		last := -1
		for _, h := range []string{"下雨:", "最適合出門:", "穿著:", "戶外運動:"} {
			i := strings.Index(reply, h)
			if i <= last {
				t.Errorf("section %q missing or out of order:\n%s", h, reply)
			}
			last = i
		}
		if strings.Contains(reply, "天氣預報:") {
			t.Errorf("the today card must not be sent:\n%s", reply)
		}
		if labels := msgs[len(msgs)-1].Labels; !hasLabel(labels, "查台北市內湖區天氣") {
			t.Errorf("last message buttons = %v, want 查台北市內湖區天氣", labels)
		}
		if ai.calls != 1 {
			t.Errorf("completer calls = %d, want 1", ai.calls)
		}
	})
	t.Run("without range keeps the today card", func(t *testing.T) {
		f, c := newWeekContentFixture(t, weekContentNow(21), weekContentWeek(), weekContentQuery("內湖", "", ""))
		ai := &weekContentAI{t: t}
		f.h.WithWeekAnalysis(ai)
		f.say(t, text)
		msg := weekContentOnly(t, f)
		mustContain(t, msg.Text, "天氣預報:")
		if c.count() != 1 || ai.calls != 0 {
			t.Errorf("classifier calls = %d completer calls = %d, want 1 and 0", c.count(), ai.calls)
		}
	})
}

// [F1221-22][V8] 資料缺口：還在更新、超出資料範圍、只有一部分有資料.
func TestWeekReplyContentDataGaps(t *testing.T) {
	cases := []struct {
		name      string
		week      []weatherstore.ForecastElement
		from, to  string
		exact     string // 非空：整則恰為這句
		dates     []string
		tail      string
		zeroCalls bool
	}{
		{
			name: "7a week still updating", week: nil, from: "2026-12-22", to: "2026-12-22",
			exact: "一週的預報還在更新，晚點再問我一次", zeroCalls: true,
		},
		{
			name: "7b beyond the data", week: weekContentWeek(), from: "2027-01-01", to: "2027-01-01",
			exact: "預報只到 12/27(日)", zeroCalls: true,
		},
		{
			name: "7c partly covered", week: weekContentWeek(), from: "2026-12-26", to: "2026-12-29",
			dates: []string{"12/26", "12/27"}, tail: "12/28 之後的預報還沒有，目前只到 12/27(日)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newWeekContentFixture(t, weekContentNow(21), tc.week, weekContentQuery("內湖", tc.from, tc.to))
			ai := &weekContentAI{t: t}
			f.h.WithWeekAnalysis(ai)
			f.say(t, "內湖那幾天天氣")
			msg := weekContentOnly(t, f)
			if tc.exact != "" && msg.Text != tc.exact {
				t.Errorf("reply = %q, want exactly %q", msg.Text, tc.exact)
			}
			if tc.exact == "" {
				mustContain(t, msg.Text, tc.tail)
				if got := weekContentDates(msg.Text); strings.Join(got, ",") != strings.Join(tc.dates, ",") {
					t.Errorf("daily lines = %v, want %v:\n%s", got, tc.dates, msg.Text)
				}
			}
			if strings.Contains(msg.Text, "降雨機率 :") {
				t.Errorf("the today card must not be sent:\n%s", msg.Text)
			}
			if tc.zeroCalls && ai.calls != 0 {
				t.Errorf("completer calls = %d, want 0", ai.calls)
			}
		})
	}
}

// [F1221-22][V9] AI 不可用（回不可用、沒接、額度用完）：程式摘要照回，不說沒資料.
func TestWeekReplyContentAIFallback(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(t *testing.T, f *intentFixture, ai *weekContentAI)
		wantCalls int
	}{
		{"completer unavailable", func(_ *testing.T, f *intentFixture, ai *weekContentAI) {
			ai.unavailable = true
			f.h.WithWeekAnalysis(ai)
		}, 1},
		{"no completer", func(_ *testing.T, f *intentFixture, _ *weekContentAI) {
			f.h.WithWeekAnalysis(nil)
		}, 0},
		{"daily limit used up", func(t *testing.T, f *intentFixture, ai *weekContentAI) {
			f.h.WithWeekAnalysis(ai).WithLimits(DailyLimits{Question: 1})
			if !f.h.withinDailyLimit(context.Background(), "qa:count", "U1", 1) {
				t.Fatal("first use must be within the limit")
			}
		}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newWeekContentFixture(t, weekContentNow(21), weekContentWeek(), weekContentQuery("內湖", "2026-12-22", "2026-12-22"))
			ai := &weekContentAI{t: t}
			tc.setup(t, f, ai)
			f.say(t, "內湖明天天氣")
			msg := weekContentOnly(t, f)
			mustContain(t, msg.Text, "12/22(二)天氣:", "12/22(二) 陰短暫雨 16-20°C 降雨70%")
			for _, ban := range []string{"下雨:", "我這邊沒有", "無法"} {
				if strings.Contains(msg.Text, ban) {
					t.Errorf("reply must not contain %q:\n%s", ban, msg.Text)
				}
			}
			if ai.calls != tc.wantCalls {
				t.Errorf("completer calls = %d, want %d", ai.calls, tc.wantCalls)
			}
		})
	}
}

// [F1221-22][V10] 兩個地點：一次 Reply 裡各一份、AI 只叫一次、兩個地點按鈕都在最後一則.
func TestWeekReplyContentManyPlaces(t *testing.T) {
	f, _ := newWeekContentFixture(t, weekContentNow(21), weekContentWeek(), weekContentQuery("士林 內湖", "2026-12-21", "2026-12-27"))
	ai := &weekContentAI{t: t}
	f.h.WithWeekAnalysis(ai)
	f.say(t, "士林跟內湖這週天氣")
	if len(f.api.replies) != 1 {
		t.Fatalf("Reply calls = %d, want 1", len(f.api.replies))
	}
	msgs := weekReplyMsgs(t, f)
	var parts []string
	for _, m := range msgs {
		parts = append(parts, m.Text)
	}
	reply := strings.Join(parts, "\n")
	sections := strings.Split(reply, "\n---\n")
	if len(sections) != 2 {
		t.Fatalf("sections = %d, want 2 separated by ---:\n%s", len(sections), reply)
	}
	for i, place := range []string{"台北市 士林區", "台北市 內湖區"} {
		mustContain(t, sections[i], place, "下雨:")
	}
	if ai.calls != 1 {
		t.Errorf("completer calls = %d, want 1", ai.calls)
	}
	labels := msgs[len(msgs)-1].Labels
	for _, want := range []string{"查台北市士林區天氣", "查台北市內湖區天氣"} {
		if !hasLabel(labels, want) {
			t.Errorf("last message buttons = %v, want %s", labels, want)
		}
	}
}

// [F1221-22][V18][V19] 範圍起點已過、整段已過、超出資料尾端.
func TestWeekReplyContentPastRange(t *testing.T) {
	const opening = "12/21(一)到12/22(二)已經過了，以下是今天到12/27(日)"
	fiveDays := []string{"12/23", "12/24", "12/25", "12/26", "12/27"}
	ask := func(t *testing.T, place, from, to string) string {
		t.Helper()
		f, _ := newWeekContentFixture(t, weekContentNow(23), weekContentWeek(), weekContentQuery(place, from, to))
		f.h.WithWeekAnalysis(&weekContentAI{t: t})
		f.say(t, "那幾天天氣")
		return weekContentOnly(t, f).Text
	}
	t.Run("start already past", func(t *testing.T) {
		reply := ask(t, "內湖", "2026-12-21", "2026-12-27")
		if first, _, _ := strings.Cut(reply, "\n"); first != opening {
			t.Errorf("first line = %q, want %q", first, opening)
		}
		if got := weekContentDates(reply); strings.Join(got, ",") != strings.Join(fiveDays, ",") {
			t.Errorf("daily lines = %v, want %v:\n%s", got, fiveDays, reply)
		}
	})
	t.Run("two places say it once", func(t *testing.T) {
		reply := ask(t, "士林 內湖", "2026-12-21", "2026-12-27")
		if n := strings.Count(reply, "已經過了"); n != 1 {
			t.Errorf("「已經過了」 appears %d times, want 1:\n%s", n, reply)
		}
		if first, _, _ := strings.Cut(reply, "\n"); first != opening {
			t.Errorf("first line = %q, want %q", first, opening)
		}
		mustContain(t, reply, "台北市 士林區", "台北市 內湖區")
	})
	t.Run("yesterday only", func(t *testing.T) {
		if reply := ask(t, "內湖", "2026-12-22", "2026-12-22"); reply != "預報只有今天以後的資料" {
			t.Errorf("reply = %q, want exactly 預報只有今天以後的資料", reply)
		}
	})
	t.Run("beyond the last day", func(t *testing.T) {
		reply := ask(t, "內湖", "2026-12-23", "2026-12-29")
		if got := weekContentDates(reply); strings.Join(got, ",") != strings.Join(fiveDays, ",") {
			t.Errorf("daily lines = %v, want %v:\n%s", got, fiveDays, reply)
		}
		mustContain(t, reply, "12/28 之後的預報還沒有，目前只到 12/27(日)")
	})
}
