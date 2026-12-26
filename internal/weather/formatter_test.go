package weather

import (
	"strings"
	"testing"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// [F1225-47] 測試名對上 formatOne.
func TestFormatOne(t *testing.T) {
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

// [F1225-47] 空值欄位.
func TestFormatOne_EmptyValue(t *testing.T) {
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

// [F1221-14] 天氣卡只講今天：預報帶明天的時段（NextDays）也不出現「明天」與明天的數字；多地點合成每張卡也一樣.
func TestFormatShowsTomorrowOnlyWhenPresent(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	setDisplayNow(t, time.Date(2024, 1, 15, 21, 0, 0, 0, cst))
	f := &weatherstore.WeatherForecast{
		City: "台北市", District: "內湖區",
		Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "20"}},
		NextDays: []weatherstore.ForecastElement{popAt("2024-01-16", "70"), popAt("2024-01-17", "90")},
	}
	for name, got := range map[string]string{"one": formatOne(f), "many": FormatForecasts([]weatherstore.WeatherForecast{*f, *f})} {
		if !strings.Contains(got, "12小時降雨機率 : 20%") {
			t.Errorf("%s: today's numbers are missing:\n%s", name, got)
		}
		for _, bad := range []string{"明天", "70%", "90%"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s: the card is about today only, found %q:\n%s", name, bad, got)
			}
		}
	}
}

// [F1221-14] 一張卡就是今天段：formatOne 與 FormatTodayForecast 完全相同（有沒有明天時段都一樣）.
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
	if formatOne(f) != FormatTodayForecast(f) {
		t.Errorf("the whole card is the today section: %q", formatOne(f))
	}
	f.NextDays = nil
	if formatOne(f) != FormatTodayForecast(f) {
		t.Error("without tomorrow data the card is still the today section")
	}
}
