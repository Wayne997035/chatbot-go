package weather

import (
	"encoding/json"
	"strings"
	"testing"
)

// 驗證用的逐日夾具：數值刻意不含 22、12、99，讓「日期寫法被當成數字」與「編造 99」的突變紅得出來.
func vaDays() []DayForecast {
	mk := func(date, wd string, pop float64) DayForecast {
		return DayForecast{
			Date: date, Weekday: wd, Wx: "陰", MinTemp: wkPtr(16), MaxTemp: wkPtr(20), PoP: wkPtr(pop),
			UVI: wkPtr(5), WindSpeed: wkPtr(3), ATMin: wkPtr(15), ATMax: wkPtr(19),
		}
	}
	return []DayForecast{mk("2026-12-22", "二", 70), mk("2026-12-23", "三", 30)}
}

func vaPlace() PlaceAnalysis {
	return PlaceAnalysis{
		ID: "p1", RainDays: []string{"2026-12-22"}, RainText: "週二有雨記得帶傘",
		BestDay: "2026-12-23", BestText: "週三降雨較低適合出門",
		ClothingText: "早晚偏涼加件外套", OutdoorText: "紫外線5偏強注意防曬",
	}
}

func ptrPlace() *PlaceAnalysis {
	p := vaPlace()
	return &p
}

func vaJSON(t *testing.T, places ...PlaceAnalysis) string {
	t.Helper()
	b, err := json.Marshal(WeekAnalysis{Places: places})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// vaMap 把單一地點轉成可增刪鍵的 map，供缺鍵 / 多鍵 / 型別不對的列使用.
func vaMap(t *testing.T, p *PlaceAnalysis) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(vaJSON(t, *p)), &m); err != nil {
		t.Fatal(err)
	}
	return m["places"].([]any)[0].(map[string]any)
}

func vaWrap(t *testing.T, place map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"places": []any{place}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// [F1221-08] AI 分析輸出驗證.
func TestValidateWeekAnalysis(t *testing.T) {
	withText := func(f func(p *PlaceAnalysis)) func(t *testing.T) string {
		return func(t *testing.T) string {
			p := vaPlace()
			f(&p)
			return vaJSON(t, p)
		}
	}
	rainText := func(s string) func(t *testing.T) string {
		return withText(func(p *PlaceAnalysis) { p.RainText = s })
	}
	days := vaDays()
	equalPoP := vaDays()
	equalPoP[1].PoP = wkPtr(70)
	nilPoP := vaDays()
	nilPoP[0].PoP = nil
	two := []WeekAnalysisInput{{ID: "p1", Days: days}, {ID: "p2", Days: days}}

	tests := []struct {
		name    string
		days    []DayForecast
		want    []WeekAnalysisInput
		body    func(t *testing.T) string
		wantErr bool
	}{
		{name: "valid", body: withText(func(*PlaceAnalysis) {}), wantErr: false},
		{name: "missing key", wantErr: true, body: func(t *testing.T) string {
			m := vaMap(t, ptrPlace())
			delete(m, "best_text")
			return vaWrap(t, m)
		}},
		{name: "extra key", wantErr: true, body: func(t *testing.T) string {
			m := vaMap(t, ptrPlace())
			m["note"] = "多的鍵"
			return vaWrap(t, m)
		}},
		{name: "extra top-level key", wantErr: true, body: func(t *testing.T) string {
			return strings.TrimSuffix(vaJSON(t, vaPlace()), "}") + `,"extra":1}`
		}},
		{name: "text 61 characters", wantErr: true, body: rainText(strings.Repeat("雨", 61))},
		{name: "text exactly 60 characters", wantErr: false, body: rainText(strings.Repeat("雨", 60))},
		{name: "text with an invented number 99", wantErr: true, body: rainText("降雨機率99")},
		{name: "text with a date outside the request 12/30", wantErr: true, body: rainText("12/30有雨")},
		{name: "text with weekday outside the request", wantErr: true, body: rainText("週六有雨")},
		{name: "text with weekday inside the request", wantErr: false, body: rainText("週二有雨")},
		{name: "rain_days outside the request", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.RainDays = []string{"2026-12-24"} })},
		{name: "best_day inside rain_days", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.BestDay = "2026-12-22" })},
		{
			name: "best_day rainier than a rain day", wantErr: true,
			body: withText(func(p *PlaceAnalysis) { p.RainDays, p.BestDay = []string{"2026-12-23"}, "2026-12-22" }),
		},
		{name: "best_day as rainy as a rain day", days: equalPoP, wantErr: false, body: withText(func(*PlaceAnalysis) {})},
		{name: "best_day PoP missing skips the comparison", days: nilPoP, wantErr: false, body: withText(func(p *PlaceAnalysis) {
			p.RainDays, p.BestDay = []string{"2026-12-23"}, "2026-12-22"
		})},
		{name: "places id mismatch", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.ID = "p2" })},
		{name: "extra place id in the answer", wantErr: true, body: func(t *testing.T) string {
			a, b := vaPlace(), vaPlace()
			b.ID = "p2"
			return vaJSON(t, a, b)
		}},
		{name: "not JSON", wantErr: true, body: func(*testing.T) string { return "not json" }},
		{name: "text with 明天", wantErr: true, body: rainText("明天適合出門")},
		{name: "text with fullwidth 99", wantErr: true, body: rainText("降雨機率９９")},
		{name: "text only spaces", wantErr: true, body: rainText("   ")},
		{name: "text with http", wantErr: true, body: rainText("詳見 HTTP://example.com")},
		{name: "text with a line break", wantErr: true, body: rainText("第一行\n第二行")},
		{name: "text with a backtick", wantErr: true, body: rainText("`code`")},
		{name: "day-of-month wording matches a requested day", wantErr: false, body: rainText("22號有雨")},
		{name: "month-day wording matches a requested day", wantErr: false, body: rainText("12月22日有雨")},
		{name: "slash date matches a requested day", wantErr: false, body: rainText("12/23比較乾")},
		{name: "month-day wording with a wrong month", wantErr: true, body: rainText("11月22日有雨")},
		{name: "day-of-month wording outside the request", wantErr: true, body: rainText("25號有雨")},
		{name: "numbers from the data pass", wantErr: false, body: rainText("最低16度最高20度降雨70%")},
		{name: "decimal not in the data", wantErr: true, body: rainText("最低16.5度")},
		{name: "best_day outside the dates", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.BestDay = "2026-12-31" })},
		{name: "empty best_day is allowed", wantErr: false, body: withText(func(p *PlaceAnalysis) { p.BestDay = "" })},
		{
			name: "places id repeated", want: two, wantErr: true,
			body: func(t *testing.T) string {
				a, b := vaPlace(), vaPlace()
				return vaJSON(t, a, b)
			},
		},
		{
			name: "two distinct ids", want: two, wantErr: false,
			body: func(t *testing.T) string {
				a, b := vaPlace(), vaPlace()
				b.ID = "p2"
				return vaJSON(t, a, b)
			},
		},
		{name: "rain_days repeated", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.RainDays = []string{"2026-12-22", "2026-12-22"} })},
		{name: "rain_days is a string not an array", wantErr: true, body: func(t *testing.T) string {
			m := vaMap(t, ptrPlace())
			m["rain_days"] = "2026-12-22"
			return vaWrap(t, m)
		}},
		{name: "rain_days null", wantErr: true, body: func(t *testing.T) string {
			m := vaMap(t, ptrPlace())
			m["rain_days"] = nil
			return vaWrap(t, m)
		}},
		{name: "weather word 這週天氣 is not Sunday", wantErr: false, body: rainText("這週天氣穩定")},
		{name: "weekday Sunday not in the request", wantErr: true, body: rainText("週日有雨")},
		{name: "下雨後天氣轉涼 is not a relative day", wantErr: false, body: rainText("下雨後天氣轉涼")},
		{name: "週三之後天氣轉涼 is not a relative day", wantErr: false, body: rainText("週三之後天氣轉涼")},
		{name: "後天 in the middle", wantErr: true, body: rainText("後天適合出門")},
		{name: "後天 at the end", wantErr: true, body: rainText("適合出門的日子是後天")},
		{name: "大後天", wantErr: true, body: rainText("大後天有雨")},
		{name: "relative word 今晚", wantErr: true, body: rainText("今晚有雨")},
		{name: "relative word 明晚", wantErr: true, body: rainText("明晚雨勢較大")},
		{name: "relative word 昨晚", wantErr: true, body: rainText("昨晚下過雨")},
		{name: "relative word 今早", wantErr: true, body: rainText("今早有雨")},
		{name: "relative word 明早", wantErr: true, body: rainText("到明早有雨")},
		{name: "relative word 今夜", wantErr: true, body: rainText("今夜有雨")},
		{name: "relative word 明夜", wantErr: true, body: rainText("明夜有雨")},
		{name: "relative word 今明", wantErr: true, body: rainText("今明兩天有雨")},
		{name: "relative word 明後", wantErr: true, body: rainText("明後兩天有雨")},
		{name: "目前天氣 is not a relative day", wantErr: false, body: rainText("目前天氣穩定")},
		{name: "整週天天有雨 does not name Sunday", wantErr: false, body: rainText("整週天天有雨")},
		{name: "今天", wantErr: true, body: rainText("今天有雨")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if want == nil {
				d := tt.days
				if d == nil {
					d = days
				}
				want = []WeekAnalysisInput{{ID: "p1", Days: d}}
			}
			err := ValidateWeekAnalysis(tt.body(t), want)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateWeekAnalysis() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "週") {
				t.Errorf("error must not echo the AI text: %v", err)
			}
		})
	}
}
