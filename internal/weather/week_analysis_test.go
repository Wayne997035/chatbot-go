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
	lowRain := []DayForecast{{Weekday: "四", Wx: "短暫雨", PoP: wkPtr(20)}}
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
		{name: "reject 不用帶傘，輕裝出門", wantErr: true, body: rainText("不用帶傘，輕裝出門")},
		{name: "reject 不會有雨，放心出門", wantErr: true, body: rainText("不會有雨，放心出門")},
		{name: "reject 不太會下雨，傘可以收起來", wantErr: true, body: rainText("不太會下雨，傘可以收起來")},
		{name: "reject 不太需要準備雨具", wantErr: true, body: rainText("不太需要準備雨具")},
		{name: "reject 沒下雨可以曬衣服", wantErr: true, body: rainText("沒下雨可以曬衣服")},
		{name: "reject 沒什麼雨", wantErr: true, body: rainText("沒什麼雨")},
		{name: "reject 不必帶傘", wantErr: true, body: rainText("不必帶傘")},
		{name: "reject 免帶傘", wantErr: true, body: rainText("免帶傘")},
		{name: "reject 無需攜帶雨具", wantErr: true, body: rainText("無需攜帶雨具")},
		{name: "reject 傘可以收進包包", wantErr: true, body: rainText("傘可以收進包包")},
		{name: "reject 降到十幾度要穿厚外套", wantErr: true, body: rainText("降到十幾度要穿厚外套")},
		{name: "reject 二十多度，穿短袖就好", wantErr: true, body: rainText("二十多度，穿短袖就好")},
		{name: "reject 高溫上看三十幾度", wantErr: true, body: rainText("高溫上看三十幾度")},
		{name: "reject 最高約三十℃", wantErr: true, body: rainText("最高約三十℃")},
		{name: "reject 降雨機率過半", wantErr: true, body: rainText("降雨機率過半")},
		{name: "reject 廿度左右", wantErr: true, body: rainText("廿度左右")},
		{name: "reject 降雨機率½", wantErr: true, body: rainText("降雨機率½")},
		{name: "reject 帶⑩件", wantErr: true, body: rainText("帶⑩件")},
		{name: "reject 二十二號有雨記得帶傘", wantErr: true, body: rainText("二十二號有雨記得帶傘")},
		{name: "reject 十二月二十三日適合出遊", wantErr: true, body: rainText("十二月二十三日適合出遊")},
		{name: "reject 十二月偏冷", wantErr: true, body: rainText("十二月偏冷")},
		{name: "reject 下個星期天氣轉涼", wantErr: true, body: rainText("下個星期天氣轉涼")},
		{name: "reject 下個禮拜再安排", wantErr: true, body: rainText("下個禮拜再安排")},
		{name: "reject 下一週再去爬山", wantErr: true, body: rainText("下一週再去爬山")},
		{name: "reject 上個星期較冷", wantErr: true, body: rainText("上個星期較冷")},
		{name: "reject 次日放晴", wantErr: true, body: rainText("次日放晴")},
		{name: "reject 這兩天記得多穿一件", wantErr: true, body: rainText("這兩天記得多穿一件")},
		{name: "reject 接下來三天都適合戶外運動", wantErr: true, body: rainText("接下來三天都適合戶外運動")},
		{name: "reject 未來兩天可安排踏青", wantErr: true, body: rainText("未來兩天可安排踏青")},
		{name: "reject 第二日適合爬山", wantErr: true, body: rainText("第二日適合爬山")},
		{name: "reject 最後一日適合出門", wantErr: true, body: rainText("最後一日適合出門")},
		{name: "reject 聖誕節很適合出門走走", wantErr: true, body: rainText("聖誕節很適合出門走走")},
		{name: "reject 週 二適合", wantErr: true, body: rainText("週 二適合")},
		{name: "reject Sunday適合出遊", wantErr: true, body: rainText("Sunday適合出遊")},
		{name: "reject 詳見evil．com", wantErr: true, body: rainText("詳見evil．com")},
		{name: "reject 詳見例子.台灣", wantErr: true, body: rainText("詳見例子.台灣")},
		{name: "reject 加賴line://ti/p/x", wantErr: true, body: rainText("加賴line://ti/p/x")},
		{name: "reject 加賴ID：abcde", wantErr: true, body: rainText("加賴ID：abcde")},
		{name: "reject \u3164", wantErr: true, body: rainText("\u3164")},
		{name: "reject 記得後天氣溫偏低", wantErr: true, body: rainText("記得後天氣溫偏低")},
		{name: "reject 前半週有雨", wantErr: true, body: rainText("前半週有雨")},
		{name: "reject 這週一有雨", wantErr: true, body: rainText("這週一有雨")},
		{name: "accept 出門前半小時塗防曬", wantErr: false, body: rainText("出門前半小時塗防曬")},
		{name: "accept 飯後半小時再去散步", wantErr: false, body: rainText("飯後半小時再去散步")},
		{name: "accept 空氣清明早晚偏涼", wantErr: false, body: rainText("空氣清明早晚偏涼")},
		{name: "accept 降溫後天氣偏涼，帶件外套", wantErr: false, body: rainText("降溫後天氣偏涼，帶件外套")},
		{name: "accept 回家後日常物品記得擦乾", wantErr: false, body: rainText("回家後日常物品記得擦乾")},
		{name: "accept 入秋後天氣涼爽", wantErr: false, body: rainText("入秋後天氣涼爽")},
		{name: "accept 放學後天氣舒適", wantErr: false, body: rainText("放學後天氣舒適")},
		{name: "accept 雨勢減弱後天氣好轉", wantErr: false, body: rainText("雨勢減弱後天氣好轉")},
		{name: "accept 日出後天氣回暖", wantErr: false, body: rainText("日出後天氣回暖")},
		{name: "accept 這週一直有雨，記得帶傘", wantErr: false, body: rainText("這週一直有雨，記得帶傘")},
		{name: "accept 這週一定要帶傘", wantErr: false, body: rainText("這週一定要帶傘")},
		{name: "accept 整週一片陰雨", wantErr: false, body: rainText("整週一片陰雨")},
		{name: "accept 本週一件薄外套就夠", wantErr: false, body: rainText("本週一件薄外套就夠")},
		{name: "accept 這週一律備著外套", wantErr: false, body: rainText("這週一律備著外套")},
		{name: "accept 後半夜較涼", wantErr: false, body: rainText("後半夜較涼")},
		{name: "accept 早上周邊道路濕滑", wantErr: false, body: rainText("早上周邊道路濕滑")},
		{name: "accept 避免下雨時騎車", wantErr: false, body: rainText("避免下雨時騎車")},
		{name: "accept 以免下雨淋濕", wantErr: false, body: rainText("以免下雨淋濕")},
		{name: "accept 難免有雨", wantErr: false, body: rainText("難免有雨")},
		{name: "accept 穿短袖T恤就好", wantErr: false, body: rainText("穿短袖T恤就好")},
		{name: "accept UV偏強記得防曬", wantErr: false, body: rainText("UV偏強記得防曬")},
		{name: "accept 適合一日遊", wantErr: false, body: rainText("適合一日遊")},
		{name: "best_text denies rain although a day is rainy", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.BestText = "整週不會下雨，適合出遊" })},
		{name: "clothing_text denies rain although a day is rainy", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.ClothingText = "不用帶傘，輕裝就好" })},
		{name: "outdoor_text denies rain although a day is rainy", wantErr: true, body: withText(func(p *PlaceAnalysis) { p.OutdoorText = "天氣穩定不會下雨，放心去跑步" })},
		{name: "rain_text denies rain on a day whose weather says rain at a low chance", days: lowRain, wantErr: true, body: rainText("這週不會下雨")},
		{name: "reject punctuation only", wantErr: true, body: rainText("，。")},
		{name: "reject 後天氣候轉涼", wantErr: true, body: rainText("後天氣候轉涼")},
		{name: "reject 記得帶傘，後天氣候轉涼", wantErr: true, body: rainText("記得帶傘，後天氣候轉涼")},
		{name: "reject 整週沒有雨，適合露營", wantErr: true, body: rainText("整週沒有雨，適合露營")},
		{name: "reject 這幾天都不會下雨，放心慢跑", wantErr: true, body: rainText("這幾天都不會下雨，放心慢跑")},
		{name: "reject 整週放晴，傘可以收起來", wantErr: true, body: rainText("整週放晴，傘可以收起來")},
		{name: "reject 可以不帶傘", wantErr: true, body: rainText("可以不帶傘")},
		{name: "reject 傘不用帶了", wantErr: true, body: rainText("傘不用帶了")},
		{name: "reject 聖誕節適合出門", wantErr: true, body: rainText("聖誕節適合出門")},
		{name: "reject 冬至適合", wantErr: true, body: rainText("冬至適合")},
		{name: "reject 十二月二十二日適合", wantErr: true, body: rainText("十二月二十二日適合")},
		{name: "reject 週㈡適合", wantErr: true, body: rainText("週㈡適合")},
		{name: "reject Friday適合", wantErr: true, body: rainText("Friday適合")},
		{name: "reject 溫度十幾度", wantErr: true, body: rainText("溫度十幾度")},
		{name: "reject 攝氏十八", wantErr: true, body: rainText("攝氏十八")},
		{name: "reject ½機率", wantErr: true, body: rainText("½機率")},
		{name: "reject 氣溫只有十幾度，穿厚一點", wantErr: true, body: rainText("氣溫只有十幾度，穿厚一點")},
		{name: "reject 十一日適合", wantErr: true, body: rainText("十一日適合")},
		{name: "reject 二十一日適合", wantErr: true, body: rainText("二十一日適合")},
		{name: "reject 不如今天就出門走走", wantErr: true, body: rainText("不如今天就出門走走")},
		{name: "reject 不如今晚去散散步", wantErr: true, body: rainText("不如今晚去散散步")},
		{name: "reject 比如今天可以去公園", wantErr: true, body: rainText("比如今天可以去公園")},
		{name: "reject 假如今天有雨就改去看展", wantErr: true, body: rainText("假如今天有雨就改去看展")},
		{name: "reject 例如今天", wantErr: true, body: rainText("例如今天")},
		{name: "accept 降溫後天氣偏涼，記得加衣", wantErr: false, body: rainText("降溫後天氣偏涼，記得加衣")},
		{name: "accept 不管有沒有下雨，都建議帶把傘", wantErr: false, body: rainText("不管有沒有下雨，都建議帶把傘")},
		{name: "accept 不管下不下雨，都可以到室內游泳", wantErr: false, body: rainText("不管下不下雨，都可以到室內游泳")},
		{name: "accept 帶把傘就不用擔心下雨", wantErr: false, body: rainText("帶把傘就不用擔心下雨")},
		{name: "accept 穿雨衣，就不必擔心淋濕", wantErr: false, body: rainText("穿雨衣，就不必擔心淋濕")},
		{name: "accept 一日溫差大，建議洋蔥式穿搭", wantErr: false, body: rainText("一日溫差大，建議洋蔥式穿搭")},
		{name: "accept 萬一日曬強烈，薄長袖也能防曬", wantErr: false, body: rainText("萬一日曬強烈，薄長袖也能防曬")},
		{name: "accept 適合一日健行，量力而為", wantErr: false, body: rainText("適合一日健行，量力而為")},
		{name: "accept 短袖 T 恤加一件薄外套即可", wantErr: false, body: rainText("短袖 T 恤加一件薄外套即可")},
		{name: "accept POLO衫搭薄外套", wantErr: false, body: rainText("POLO衫搭薄外套")},
		{name: "accept POLO 衫搭薄外套", wantErr: false, body: rainText("POLO 衫搭薄外套")},
		{name: "accept 建議“洋蔥式”穿法，方便穿脫", wantErr: false, body: rainText("建議“洋蔥式”穿法，方便穿脫")},
		{name: "accept 出門前留意路上周邊路況", wantErr: false, body: rainText("出門前留意路上周邊路況")},
		{name: "reject 大後天氣很好", wantErr: true, body: rainText("大後天氣很好")},
		{name: "reject 傘可收起來", wantErr: true, body: rainText("傘可收起來")},
		{name: "reject 整週不下雨就好", wantErr: true, body: rainText("整週不下雨就好")},
		{name: "reject 傘不必帶", wantErr: true, body: rainText("傘不必帶")},
		{name: "accept 不下雨就到公園走走", wantErr: false, body: rainText("不下雨就到公園走走")},
		{name: "accept 天氣多變，沒下雨就出門散步", wantErr: false, body: rainText("天氣多變，沒下雨就出門散步")},
		{name: "accept 趁著沒下雨出門走走", wantErr: false, body: rainText("趁著沒下雨出門走走")},
		{name: "accept 趁還沒下雨先採買", wantErr: false, body: rainText("趁還沒下雨先採買")},
		{name: "accept 輕便摺傘可收納，隨身攜帶很方便", wantErr: false, body: rainText("輕便摺傘可收納，隨身攜帶很方便")},
		{name: "accept 撐完的濕傘可收進傘套", wantErr: false, body: rainText("撐完的濕傘可收進傘套")},
		{name: "reject 雨傘可以收了", wantErr: true, body: rainText("雨傘可以收了")},
		{name: "accept 只要不下雨就到公園走走", wantErr: false, body: rainText("只要不下雨就到公園走走")},
		{name: "accept 趁現在沒下雨先去採買", wantErr: false, body: rainText("趁現在沒下雨先去採買")},
		{name: "accept 早晨、不下雨就去散步", wantErr: false, body: rainText("早晨、不下雨就去散步")},
		{name: "reject 只要不下雨就不用帶傘", wantErr: true, body: rainText("只要不下雨就不用帶傘")},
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

// 字表裡的每個詞各自有一列：這裡的清單自己寫一份，不從產品碼讀，產品碼少了任何一個詞都會紅.
func TestWeekWordListsAreCovered(t *testing.T) {
	rainy := &WeekAnalysisInput{Days: vaDays()}
	reject := strings.Fields(`今天 明天 昨天 今日 明日 昨日 今晚 明晚 昨晚 今早 明早 今夜 明夜 今明 明後 今起 明起
		隔天 隔日 翌日 次日 首日 前幾天 後幾天 假日 平日 連假 聖誕 跨年 元旦 除夕 春節 過年 冬至
		週末 周末 週初 周初 週中 周中 週間 周間 上半週 下半週 前半週 上半周 下半周 前半段 後半段 月底 月初
		下週 下周 下星期 下禮拜 上週 上周 上星期 上禮拜 後天 大後天 不如今天 假如今天 比如今天 例如今天 前兩天 後兩天 過兩天 兩天後 最後一天 週五 周五 星期五 禮拜五
		不過後天 雖然後天 不然後天 然而後天 可以後天 所以後天
		都無雨時 都是無雨時 皆無雨時 皆是無雨時 全是無雨時 整週無雨時 天天無雨時`)
	accept := strings.Fields(`不下雨的話 不下雨時 不下雨的時候 不下雨空檔 不下雨的空檔 不下雨的日子 沒有雨具 沒有雨傘
		若是不下雨 如果是不下雨 就算不下雨 即使不下雨 若不下雨 如果不下雨 要是不下雨 假如不下雨 只要不下雨
		這週天氣 這週天天 這週天空 這週天色 這週天晴 這週天熱 這週天冷 這週天涼 這週天乾 這週天候 這週日夜 這週日間 這週日照 這週日光 這週日曬 這週日溫差
		這週一直 這週一定 這週一片 這週一律 這週一樣 這週一件 這週一整 這週一路
		雨後天晴 午後天晴 之後天晴 放晴後天藍 飯後天晴 停後天晴 傍晚後天涼 入夜後天涼 清晨後天熱 日落後天涼 下班後天涼 運動後天涼
		本週中午 這週中午 整週中午 一週中有雨 本周中午 這周中午 整周中午 一周中有雨 前半小時 後半小時 前半夜 後半夜 清明早晚 如今明顯 說明天氣 早上周邊 晚上周邊 路上周邊
		一日遊 不管有沒有下雨 避免下雨 以免下雨 難免下雨`)
	for _, w := range reject {
		t.Run("reject "+w, func(t *testing.T) {
			if text := w + "記得留意"; checkWeekSentence("x", text, rainy) == nil {
				t.Errorf("%q must be rejected", text)
			}
		})
	}
	for _, w := range accept {
		t.Run("accept "+w, func(t *testing.T) {
			if err := checkWeekSentence("x", w+"記得留意", rainy); err != nil {
				t.Errorf("%q: %v", w, err)
			}
		})
	}
}

// 模型平常會寫的句子，不論有沒有雨都不能被擋.
func TestCommonAdviceIsAccepted(t *testing.T) {
	rainy := &WeekAnalysisInput{Days: vaDays()}
	for _, text := range []string{
		"早晚偏涼，帶件薄外套",
		"建議洋蔥式穿搭，方便穿脫",
		"短袖T恤搭薄外套就很舒適",
		"穿透氣排汗的衣物，避免悶熱",
		"鞋子選防滑的，襪子可多備一雙",
		"體感偏熱，穿淺色寬鬆衣物",
		"怕冷的人可以多帶一件背心",
		"穿防水外套就不怕雨",
		"適合慢跑或騎單車，記得補充水分",
		"紫外線偏強，戶外運動記得防曬",
		"有雨時改到室內運動中心",
		"趁無雨時段快走，路面濕滑要小心",
		"風勢偏大，騎車放慢速度",
		"運動前先暖身，避免受傷",
		"流汗後記得換下濕衣服",
		"傍晚散步舒服，早上也不錯",
		"午後容易悶熱，別做太激烈的運動",
		"外出記得防曬補水",
		"適合到郊外踏青或參觀展覽",
		"路面濕滑，行車保持距離",
		"出門前看一下即時天氣",
		"室內活動是不錯的選擇，例如看展或喝咖啡",
		"別忘了帶水壺和小毛巾",
		"戶外行程記得預留雨天備案",
		"出門記得帶傘，鞋子選防滑的",
		"帶把折傘備用比較安心",
		"攜帶雨具就不用擔心淋濕",
		"建議帶傘，以免淋雨",
		"雨衣比雨傘更適合騎車",
		"有雨時穿雨鞋，避免鞋襪濕掉",
		"輕便雨衣收納方便，建議隨身攜帶",
		"日夜溫差大，採洋蔥式穿搭",
		"避開中午時段，早晨或傍晚運動較舒適",
		"下雨時改在室內運動，等雨停再出門",
		"雨天路滑，慢跑改成室內重訓",
		"降雨機率高的日子盡量安排室內行程",
		"天氣多變，備好雨具較安心",
		"運動後記得擦乾汗水避免著涼",
		"選擇雨較少的日子出門",
		"適合週邊景點走走",
	} {
		t.Run(text, func(t *testing.T) {
			if err := checkWeekSentence("x", text, rainy); err != nil {
				t.Error(err)
			}
		})
	}
}
