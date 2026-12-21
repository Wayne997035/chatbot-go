package weather

import (
	"strings"
	"testing"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

func TestFormatSingleForecast(t *testing.T) {
	forecast := &weatherstore.WeatherForecast{
		City:     "台北市",
		District: "信義區",
		Elements: []weatherstore.ForecastElement{
			{ElementName: "T", Description: "平均溫度", Value: "28"},
			{ElementName: "RH", Description: "平均相對濕度", Value: "65"},
			{ElementName: "Wx", Description: "天氣現象", Value: "多雲"},
			{ElementName: "AT", Description: "體感溫度", Value: "30"},
			{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "20"},
		},
	}

	result := formatOne(forecast)

	tests := []struct {
		name     string
		contains string
	}{
		{"header", "台北市 信義區"},
		{"temperature unit", "28℃"},
		{"humidity unit", "65%"},
		{"weather no unit", "多雲"},
		{"apparent temp unit", "30℃"},
		{"precipitation unit", "20%"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(result, tt.contains) {
				t.Errorf("result should contain %q, got:\n%s", tt.contains, result)
			}
		})
	}
}

func TestFormatForecasts_Multiple(t *testing.T) {
	forecasts := []weatherstore.WeatherForecast{
		{City: "台北市", District: "信義區", Elements: []weatherstore.ForecastElement{
			{ElementName: "T", Description: "平均溫度", Value: "28"},
		}},
		{City: "新北市", District: "信義區", Elements: []weatherstore.ForecastElement{
			{ElementName: "T", Description: "平均溫度", Value: "27"},
		}},
	}

	result := FormatForecasts(forecasts)

	if !strings.Contains(result, "台北市") {
		t.Error("should contain 台北市")
	}
	if !strings.Contains(result, "新北市") {
		t.Error("should contain 新北市")
	}
	if !strings.Contains(result, "---") {
		t.Error("should contain separator")
	}
}

func TestFormatSingleForecast_EmptyValue(t *testing.T) {
	forecast := &weatherstore.WeatherForecast{
		City:     "台北市",
		District: "信義區",
		Elements: []weatherstore.ForecastElement{
			{ElementName: "T", Description: "平均溫度", Value: "28"},
			{ElementName: "RH", Description: "平均相對濕度", Value: ""},
		},
	}

	result := formatOne(forecast)

	if strings.Contains(result, "平均相對濕度") {
		t.Error("should not contain empty value element")
	}
}

// setDisplayNow 把顯示當下的時鐘固定在 now（測試結束還原）.
func setDisplayNow(t *testing.T, now time.Time) {
	t.Helper()
	old := displayNow
	displayNow = func() time.Time { return now }
	t.Cleanup(func() { displayNow = old })
}

// popAt 某天 06:00 起的 12 小時降雨機率時段（CWA 的 +08:00 寫法）.
func popAt(day, value string) weatherstore.ForecastElement {
	return weatherstore.ForecastElement{ElementName: "PoP12h", Description: "12小時降雨機率", Value: value, StartTime: day + "T06:00:00+08:00"}
}

// [F1215-75] 有明天的預報才多一段「明天天氣預報」；沒有（舊文件、部署後第一次同步前）就跟以前一樣.
// 「明天」以顯示當下為準：01-15 晚上同步存了 01-16、01-17 兩段 → 01-15 顯示 01-16 那段；過了午夜（01-16 00:30、還沒重新同步）
// 顯示 01-17 那段，NEVER 把已經是今天的 01-16 標成明天；只存了 01-16 時過午夜就不顯示明天段.
func TestFormatShowsTomorrowOnlyWhenPresent(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	setDisplayNow(t, time.Date(2024, 1, 15, 21, 0, 0, 0, cst))
	f := &weatherstore.WeatherForecast{
		City: "台北市", District: "內湖區",
		Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "20"}},
	}
	if got := formatOne(f); strings.Contains(got, "明天") {
		t.Errorf("no tomorrow data, no tomorrow section:\n%s", got)
	}
	f.NextDays = []weatherstore.ForecastElement{popAt("2024-01-16", "70"), popAt("2024-01-17", "90")}
	got := formatOne(f)
	i, j := strings.Index(got, "12小時降雨機率 : 20%"), strings.Index(got, "明天天氣預報:\n12小時降雨機率 : 70%")
	if i < 0 || j < 0 || j < i || strings.Contains(got, "90%") {
		t.Errorf("now first, then the tomorrow (01-16) section only:\n%s", got)
	}
	setDisplayNow(t, time.Date(2024, 1, 16, 0, 30, 0, 0, cst))
	if got := formatOne(f); !strings.Contains(got, "明天天氣預報:\n12小時降雨機率 : 90%") || strings.Contains(got, "70%") {
		t.Errorf("after midnight tomorrow is 01-17; 01-16 is today now:\n%s", got)
	}
	f.NextDays = f.NextDays[:1]
	if got := formatOne(f); strings.Contains(got, "明天") || TomorrowForecast(f) != nil {
		t.Errorf("after midnight with only 01-16 stored there is no tomorrow:\n%s", got)
	}
	setDisplayNow(t, time.Date(2024, 1, 15, 17, 0, 0, 0, time.UTC)) // 台灣 01-16 01:00（UTC 還是 01-15）：要換成台灣日期
	if TomorrowForecast(f) != nil {
		t.Error("UTC 01-15 17:00 is 01-16 in Taiwan: the stored 01-16 period is today")
	}
	setDisplayNow(t, time.Date(2024, 1, 15, 21, 0, 0, 0, cst))
	if TomorrowForecast(&weatherstore.WeatherForecast{NextDays: []weatherstore.ForecastElement{popAt("2024-01-16", "")}}) != nil ||
		TomorrowForecast(&weatherstore.WeatherForecast{NextDays: []weatherstore.ForecastElement{{Value: "70"}}}) != nil || TomorrowForecast(nil) != nil {
		t.Error("tomorrow needs a value and a start time on the next day")
	}
}

// [F1215-75] 「那明天呢」的卡只有明天：地點 + 明天天氣預報，不含今天的數字.
func TestFormatTomorrowForecast(t *testing.T) {
	setDisplayNow(t, time.Date(2024, 1, 15, 21, 0, 0, 0, time.FixedZone("CST", 8*3600)))
	f := &weatherstore.WeatherForecast{
		City: "台北市", District: "內湖區",
		Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "20"}},
		NextDays: []weatherstore.ForecastElement{popAt("2024-01-16", "70"), popAt("2024-01-17", "90")},
	}
	tomorrow := TomorrowForecast(f)
	if tomorrow == nil {
		t.Fatal("tomorrow forecast missing")
	}
	if got := FormatTomorrowForecast(tomorrow); got != "台北市 內湖區\n明天天氣預報:\n12小時降雨機率 : 70%\n" {
		t.Errorf("tomorrow card = %q", got)
	}
	if RuleTip(tomorrow) != "降雨機率偏高，出門記得帶傘" {
		t.Errorf("the tip for tomorrow must come from tomorrow's numbers, got %q", RuleTip(tomorrow))
	}
}

// [F1215-77] 天氣卡拆成今天段與明天段，依今天算的建議才能夾在兩段中間：今天段沒有明天的數字，明天段只有明天，
// 兩段接起來就是整張卡；沒有明天的時段時明天段是空字串.
func TestFormatTodayAndTomorrowSections(t *testing.T) {
	setDisplayNow(t, time.Date(2024, 1, 15, 21, 0, 0, 0, time.FixedZone("CST", 8*3600)))
	f := &weatherstore.WeatherForecast{
		City: "台北市", District: "內湖區",
		Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "80"}},
		NextDays: []weatherstore.ForecastElement{popAt("2024-01-16", "10")},
	}
	if got := FormatTodayForecast(f); got != "台北市 內湖區\n天氣預報:\n12小時降雨機率 : 80%\n" {
		t.Errorf("today section = %q", got)
	}
	if got := FormatTomorrowSection(f); got != "明天天氣預報:\n12小時降雨機率 : 10%\n" {
		t.Errorf("tomorrow section = %q", got)
	}
	if formatOne(f) != FormatTodayForecast(f)+FormatTomorrowSection(f) {
		t.Error("the whole card is the today section followed by the tomorrow section")
	}
	f.NextDays = nil
	if got := FormatTomorrowSection(f); got != "" {
		t.Errorf("no tomorrow data, empty tomorrow section: %q", got)
	}
}
