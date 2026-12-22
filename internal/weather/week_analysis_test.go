package weather

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 驗證用的逐日夾具：12/22 是雨天（70%），12/23 不是（30%）.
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
		ID: "p1", RainText: "有雨記得帶傘", BestText: "降雨較低適合出門", ClothingText: "早晚偏涼加件外套", OutdoorText: "紫外線偏強注意防曬",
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
	dry := vaDays()
	dry[0].PoP = wkPtr(49)
	unknownRain, unknownSun := []DayForecast{dry[0], {Weekday: "四", Wx: "大雨"}}, []DayForecast{dry[0], {Weekday: "四", Wx: "晴"}}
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
		{name: "places id mismatch", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.ID = "p2" })},
		{name: "extra place id in the answer", wantErr: true, body: func(t *testing.T) string {
			a, b := vaPlace(), vaPlace()
			b.ID = "p2"
			return vaJSON(t, a, b)
		}},
		{name: "not JSON", wantErr: true, body: func(*testing.T) string { return "not json" }},
		{name: "places id repeated", want: two, wantErr: true, body: func(t *testing.T) string { return vaJSON(t, vaPlace(), vaPlace()) }},
		{name: "two distinct ids", want: two, wantErr: false, body: func(t *testing.T) string {
			a, b := vaPlace(), vaPlace()
			b.ID = "p2"
			return vaJSON(t, a, b)
		}},
		{name: "text is a number not a string", wantErr: true, body: func(t *testing.T) string {
			m := vaMap(t, ptrPlace())
			m["rain_text"] = 1
			return vaWrap(t, m)
		}},
		{name: "text null", wantErr: true, body: func(t *testing.T) string {
			m := vaMap(t, ptrPlace())
			m["rain_text"] = nil
			return vaWrap(t, m)
		}},
		{name: "best_text empty", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.BestText = "" })},
		{name: "clothing_text names a day", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.ClothingText = "週二要加外套" })},
		{name: "outdoor_text has a number", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.OutdoorText = "擦SPF50防曬" })},
		{name: "rain_text denies rain although a day is rainy", wantErr: true, body: rainText("不會下雨不用帶傘")},
		{name: "rain_text denies rain and no day is rainy", days: dry, wantErr: false, body: rainText("不會下雨不用帶傘")},
		{name: "reject spaces", wantErr: true, body: rainText("   ")},
		{name: "reject 詳見 HTTP://example.com", wantErr: true, body: rainText("詳見 HTTP://example.com")},
		{name: "reject 詳見www.evil.example", wantErr: true, body: rainText("詳見www.evil.example")},
		{name: "reject 加好友line.me", wantErr: true, body: rainText("加好友line.me")},
		{name: "reject 第一行\n第二行", wantErr: true, body: rainText("第一行\n第二行")},
		{name: "reject 第一行\u2028第二行", wantErr: true, body: rainText("第一行\u2028第二行")},
		{name: "reject 外套\u202e加件", wantErr: true, body: rainText("外套\u202e加件")},
		{name: "reject `code`", wantErr: true, body: rainText("`code`")},
		{name: "reject 降雨機率70", wantErr: true, body: rainText("降雨機率70")},
		{name: "reject 降雨機率９９", wantErr: true, body: rainText("降雨機率９９")},
		{name: "reject 降雨機率٩٩", wantErr: true, body: rainText("降雨機率٩٩")},
		{name: "reject 降雨機率七成", wantErr: true, body: rainText("降雨機率七成")},
		{name: "reject 約十八度", wantErr: true, body: rainText("約十八度")},
		{name: "reject 12/22有雨", wantErr: true, body: rainText("12/22有雨")},
		{name: "reject 22號有雨", wantErr: true, body: rainText("22號有雨")},
		{name: "reject 週二有雨", wantErr: true, body: rainText("週二有雨")},
		{name: "reject 周六有雨", wantErr: true, body: rainText("周六有雨")},
		{name: "reject 星期日有雨", wantErr: true, body: rainText("星期日有雨")},
		{name: "reject 禮拜天有雨", wantErr: true, body: rainText("禮拜天有雨")},
		{name: "reject 週二到四天氣偏涼", wantErr: true, body: rainText("週二到四天氣偏涼")},
		{name: "reject 週六日最適合", wantErr: true, body: rainText("週六日最適合")},
		{name: "reject 本週日適合出門", wantErr: true, body: rainText("本週日適合出門")},
		{name: "reject 本週二有雨", wantErr: true, body: rainText("本週二有雨")},
		{name: "reject 週末有雨", wantErr: true, body: rainText("週末有雨")},
		{name: "reject 下週再安排", wantErr: true, body: rainText("下週再安排")},
		{name: "reject 今天有雨", wantErr: true, body: rainText("今天有雨")},
		{name: "reject 明天適合出門", wantErr: true, body: rainText("明天適合出門")},
		{name: "reject 明晚雨勢較大", wantErr: true, body: rainText("明晚雨勢較大")},
		{name: "reject 今起偏涼", wantErr: true, body: rainText("今起偏涼")},
		{name: "reject 後天適合出門", wantErr: true, body: rainText("後天適合出門")},
		{name: "reject 適合的日子是後天", wantErr: true, body: rainText("適合的日子是後天")},
		{name: "reject 大後天有雨", wantErr: true, body: rainText("大後天有雨")},
		{name: "reject 後天氣溫驟降", wantErr: true, body: rainText("後天氣溫驟降")},
		{name: "reject 後日有雨", wantErr: true, body: rainText("後日有雨")},
		{name: "reject 隔天放晴", wantErr: true, body: rainText("隔天放晴")},
		{name: "reject 週日夜間有雨", wantErr: true, body: rainText("週日夜間有雨")},
		{name: "accept 這週天氣穩定", wantErr: false, body: rainText("這週天氣穩定")},
		{name: "accept 整週天天有雨", wantErr: false, body: rainText("整週天天有雨")},
		{name: "accept 這週天空多雲", wantErr: false, body: rainText("這週天空多雲")},
		{name: "accept 整週天色偏陰", wantErr: false, body: rainText("整週天色偏陰")},
		{name: "accept 這週天晴時記得防曬", wantErr: false, body: rainText("這週天晴時記得防曬")},
		{name: "accept 本週日夜溫差大", wantErr: false, body: rainText("本週日夜溫差大")},
		{name: "accept 本週日照充足", wantErr: false, body: rainText("本週日照充足")},
		{name: "accept 本週日間舒適", wantErr: false, body: rainText("本週日間舒適")},
		{name: "accept 一週天氣多變", wantErr: false, body: rainText("一週天氣多變")},
		{name: "accept 雨後天晴適合散步", wantErr: false, body: rainText("雨後天晴適合散步")},
		{name: "accept 雨後天涼加件外套", wantErr: false, body: rainText("雨後天涼加件外套")},
		{name: "accept 午後天熱注意補水", wantErr: false, body: rainText("午後天熱注意補水")},
		{name: "accept 午後天空轉陰", wantErr: false, body: rainText("午後天空轉陰")},
		{name: "accept 午後日照強", wantErr: false, body: rainText("午後日照強")},
		{name: "accept 之後天氣轉涼", wantErr: false, body: rainText("之後天氣轉涼")},
		{name: "accept 下雨後天氣轉涼", wantErr: false, body: rainText("下雨後天氣轉涼")},
		{name: "accept 目前天氣穩定", wantErr: false, body: rainText("目前天氣穩定")},
		{name: "accept 早晚溫差大，洋蔥式穿搭最方便", wantErr: false, body: rainText("早晚溫差大，洋蔥式穿搭最方便")},
		{name: "accept 多帶一件外套", wantErr: false, body: rainText("多帶一件外套")},
		{name: "accept 入夜後天氣偏涼", wantErr: false, body: rainText("入夜後天氣偏涼")},
		{name: "accept 傍晚後天氣轉涼", wantErr: false, body: rainText("傍晚後天氣轉涼")},
		{name: "accept 中午以後天氣較熱", wantErr: false, body: rainText("中午以後天氣較熱")},
		{name: "accept 日落後天色暗得快", wantErr: false, body: rainText("日落後天色暗得快")},
		{name: "accept 下班後天氣舒適", wantErr: false, body: rainText("下班後天氣舒適")},
		{name: "accept 運動後天涼", wantErr: false, body: rainText("運動後天涼")},
		{name: "accept 清晨後天氣漸暖", wantErr: false, body: rainText("清晨後天氣漸暖")},
		{name: "accept 本週日曬強烈", wantErr: false, body: rainText("本週日曬強烈")},
		{name: "accept 這週天冷", wantErr: false, body: rainText("這週天冷")},
		{name: "accept 這週天熱", wantErr: false, body: rainText("這週天熱")},
		{name: "accept 本週天候不穩", wantErr: false, body: rainText("本週天候不穩")},
		{name: "accept 一週天乾物燥", wantErr: false, body: rainText("一週天乾物燥")},
		{name: "accept 這週日溫差大", wantErr: false, body: rainText("這週日溫差大")},
		{name: "accept 這個星期天氣多變", wantErr: false, body: rainText("這個星期天氣多變")},
		{name: "accept 趁無雨時段安排戶外活動", wantErr: false, body: rainText("趁無雨時段安排戶外活動")},
		{name: "accept 趁沒有雨的空檔出門", wantErr: false, body: rainText("趁沒有雨的空檔出門")},
		{name: "accept 若不下雨可安排散步", wantErr: false, body: rainText("若不下雨可安排散步")},
		{name: "accept 如果沒有雨可到公園走走", wantErr: false, body: rainText("如果沒有雨可到公園走走")},
		{name: "accept 不下雨的日子可以外出走走", wantErr: false, body: rainText("不下雨的日子可以外出走走")},
		{name: "accept 這週中午紫外線強，注意防曬", wantErr: false, body: rainText("這週中午紫外線強，注意防曬")},
		{name: "accept 整週中午偏熱，穿短袖就好", wantErr: false, body: rainText("整週中午偏熱，穿短袖就好")},
		{name: "accept 本週中午後容易有雨，帶傘", wantErr: false, body: rainText("本週中午後容易有雨，帶傘")},
		{name: "accept 一週中有雨時記得帶傘", wantErr: false, body: rainText("一週中有雨時記得帶傘")},
		{name: "accept 不下雨的話可以到公園走走", wantErr: false, body: rainText("不下雨的話可以到公園走走")},
		{name: "accept 沒有雨的話傘收包包就好", wantErr: false, body: rainText("沒有雨的話傘收包包就好")},
		{name: "accept 若是不下雨可安排散步", wantErr: false, body: rainText("若是不下雨可安排散步")},
		{name: "accept 如果是沒有雨可到公園", wantErr: false, body: rainText("如果是沒有雨可到公園")},
		{name: "accept 就算不下雨也建議帶傘", wantErr: false, body: rainText("就算不下雨也建議帶傘")},
		{name: "accept 即使沒有雨也帶把傘", wantErr: false, body: rainText("即使沒有雨也帶把傘")},
		{name: "accept 雨過後天晴", wantErr: false, body: rainText("雨過後天晴")},
		{name: "accept 然後天氣轉涼", wantErr: false, body: rainText("然後天氣轉涼")},
		{name: "accept 整週天天氣溫偏高", wantErr: false, body: rainText("整週天天氣溫偏高")},
		{name: "reject 不過後天會下雨", wantErr: true, body: rainText("不過後天會下雨")},
		{name: "reject 雖然後天有雨，傘先備著", wantErr: true, body: rainText("雖然後天有雨，傘先備著")},
		{name: "reject 不然後天再去爬山", wantErr: true, body: rainText("不然後天再去爬山")},
		{name: "reject 然而後天轉涼", wantErr: true, body: rainText("然而後天轉涼")},
		{name: "reject 衣服可以後天再曬", wantErr: true, body: rainText("衣服可以後天再曬")},
		{name: "reject 所以後天適合出門", wantErr: true, body: rainText("所以後天適合出門")},
		{name: "reject 這個星期天天氣好，適合出遊", wantErr: true, body: rainText("這個星期天天氣好，適合出遊")},
		{name: "reject 本週天天氣晴朗", wantErr: true, body: rainText("本週天天氣晴朗")},
		{name: "reject 整週都是無雨的日子", wantErr: true, body: rainText("整週都是無雨的日子")},
		{name: "reject 這週都是不會下雨的日子，傘可以收起來", wantErr: true, body: rainText("這週都是不會下雨的日子，傘可以收起來")},
		{name: "reject 天天都是沒有雨的日子", wantErr: true, body: rainText("天天都是沒有雨的日子")},
		{name: "reject 整週都沒有降雨時段", wantErr: true, body: rainText("整週都沒有降雨時段")},
		{name: "accept 沒有雨具別出門", wantErr: false, body: rainText("沒有雨具別出門")},
		{name: "accept 整週天涼", wantErr: false, body: rainText("整週天涼")},
		{name: "reject 記得後天帶傘", wantErr: true, body: rainText("記得後天帶傘")},
		{name: "reject 這個星期天適合出門", wantErr: true, body: rainText("這個星期天適合出門")},
		{name: "reject 本週日溫度高", wantErr: true, body: rainText("本週日溫度高")},
		{name: "reject 這幾天無雨", wantErr: true, body: rainText("這幾天無雨")},
		{name: "reject 趁無雨時段出門，其他日子不會下雨", wantErr: true, body: rainText("趁無雨時段出門，其他日子不會下雨")},
		{name: "reject 趁無雨時段出門，其他日子無雨", wantErr: true, body: rainText("趁無雨時段出門，其他日子無雨")},
		{name: "reject 不下雨衣服可以曬", wantErr: true, body: rainText("不下雨衣服可以曬")},
		{name: "reject 週中雨勢較明顯", wantErr: true, body: rainText("週中雨勢較明顯")},
		{name: "reject 週間天氣穩定", wantErr: true, body: rainText("週間天氣穩定")},
		{name: "reject 假日適合爬山", wantErr: true, body: rainText("假日適合爬山")},
		{name: "reject 平日通勤帶傘", wantErr: true, body: rainText("平日通勤帶傘")},
		{name: "reject 前兩天帶傘", wantErr: true, body: rainText("前兩天帶傘")},
		{name: "reject 後兩天可以曬衣服", wantErr: true, body: rainText("後兩天可以曬衣服")},
		{name: "reject 前幾天偏涼", wantErr: true, body: rainText("前幾天偏涼")},
		{name: "reject 後幾天轉晴", wantErr: true, body: rainText("後幾天轉晴")},
		{name: "reject 過兩天轉涼", wantErr: true, body: rainText("過兩天轉涼")},
		{name: "reject 兩天後放晴", wantErr: true, body: rainText("兩天後放晴")},
		{name: "reject 上半週偏涼", wantErr: true, body: rainText("上半週偏涼")},
		{name: "reject 下半週適合出遊", wantErr: true, body: rainText("下半週適合出遊")},
		{name: "reject 第四天起放晴", wantErr: true, body: rainText("第四天起放晴")},
		{name: "rain_text denies rain although a day without a chance of rain has rain", days: unknownRain, wantErr: true, body: rainText("這週不會下雨")},
		{name: "rain_text denies rain and the day without a chance of rain is sunny", days: unknownSun, wantErr: false, body: rainText("這週不會下雨")},
		{name: "accept 整週都有雨，選防滑的鞋子", wantErr: false, body: rainText("整週都有雨，選防滑的鞋子")},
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

// 哪幾天下雨、哪天最適合出門由程式依降雨機率寫.
func TestWeekLeads(t *testing.T) {
	mk := func(pops ...string) []DayForecast {
		var out []DayForecast
		for i, p := range pops {
			date := time.Date(2026, 12, 21+i, 0, 0, 0, 0, time.UTC)
			d := DayForecast{Date: date.Format(weekDateLayout), Weekday: weekdayChars[date.Weekday()]}
			if v, ok := parseWeekNumber(p); ok {
				d.PoP = &v
			}
			out = append(out, d)
		}
		return out
	}
	for _, tt := range []struct {
		name, rain, best string
		days             []DayForecast
	}{
		{"mixed", "週二、週四。", "週五。", mk("30", "70", "40", "80", "10")},
		{"the threshold itself is rainy, just below is not", "週一。", "週二。", mk("50", "49")},
		{"ties are all listed", "週一。", "週二、週四。", mk("90", "10", "20", "10")},
		{"every day rainy", "每天都有雨。", "沒有特別適合的日子。", mk("60", "90")},
		{"every day equally dry", "降雨機率都不高。", "每天都可以。", mk("0", "0", "0")},
		{"single rainy day", "週一。", "沒有特別適合的日子。", mk("70")},
		{"single dry day", "降雨機率都不高。", "週一。", mk("20")},
		{"a gap in the middle or front is named", "週二（週一沒有降雨機率）。", "週三（週一沒有降雨機率）。", mk("", "70", "30")},
		{"dry first three days, the rest unknown", "降雨機率都不高（降雨機率只到週三）。", "週一、週二、週三（降雨機率只到週三）。", mk("20", "20", "20", "", "", "", "")},
		{"rainy first three days, the rest unknown", "週一、週二、週三（降雨機率只到週三）。", "沒有特別適合的日子（降雨機率只到週三）。", mk("80", "90", "70", "", "", "", "")},
		{"a gap in the middle and at the end", "週一（週二、週四沒有降雨機率）。", "週三（週二、週四沒有降雨機率）。", mk("80", "", "10", "")},
		{"no chance of rain at all", "", "", mk("", "")},
		{"more than seven days use dates", "12/28(一)。", "12/22(二)。", mk("10", "0", "10", "10", "10", "10", "10", "60")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if rain, best := weekRainLead(tt.days), weekBestLead(tt.days); rain != tt.rain || best != tt.best {
				t.Errorf("rain %q best %q, want %q %q", rain, best, tt.rain, tt.best)
			}
		})
	}
}
