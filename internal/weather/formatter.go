package weather

import (
	"fmt"
	"strings"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// FormatForecasts 格式化多筆天氣預報為 LINE 回覆文字.
func FormatForecasts(forecasts []weatherstore.WeatherForecast) string {
	var sb strings.Builder
	for i := range forecasts {
		if i > 0 {
			sb.WriteString("\n---\n")
		}
		sb.WriteString(formatOne(&forecasts[i]))
	}
	return sb.String()
}

// formatOne 單筆天氣預報的整張卡（今天段 + 明天段），多地點合成用；單一地點卡由 replyForecast 把建議夾在兩段中間（[F1215-77]）.
func formatOne(f *weatherstore.WeatherForecast) string {
	return FormatTodayForecast(f) + FormatTomorrowSection(f)
}

// FormatTodayForecast [F1215-77] 天氣卡的今天段：地點 + 現在的時段. 依今天算的建議接在這段後面、明天段前面.
func FormatTodayForecast(f *weatherstore.WeatherForecast) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s\n天氣預報:\n", f.City, f.District)
	writeElements(&sb, f.Elements)
	return sb.String()
}

// FormatTomorrowSection [F1215-75] 天氣卡的明天段；沒有明天的預報（舊文件、部署後第一次同步前）回空字串，跟以前一樣只有現在.
func FormatTomorrowSection(f *weatherstore.WeatherForecast) string {
	tomorrow := tomorrowElements(f)
	if len(tomorrow) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(tomorrowHeading)
	writeElements(&sb, tomorrow)
	return sb.String()
}

// tomorrowHeading [F1215-75] 天氣卡「明天」段的標題.
const tomorrowHeading = "明天天氣預報:\n"

func writeElements(sb *strings.Builder, els []weatherstore.ForecastElement) {
	for _, el := range els {
		if el.Value == "" {
			continue
		}
		fmt.Fprintf(sb, "%s : %s%s\n", el.Description, el.Value, unitSuffix(el.ElementName))
	}
}

// displayNow [F1215-75] 顯示當下的時鐘（測試可換）：「明天」是相對於使用者問的這一刻，不是同步那一刻.
var displayNow = time.Now

// tomorrowElements [F1215-75] 預報裡「明天」那幾段：NextDays 存的是同步當下的明天與後天，
// 只挑開始日期（依時段自帶的 +08:00）是「現在的明天」的時段 —— 過了午夜還沒重新同步時，同步那天的「明天」已經是今天，
// NEVER 把今天標成明天. 天氣卡、「那明天呢」的說明、問答背景都從這裡取，口徑一致.
func tomorrowElements(f *weatherstore.WeatherForecast) []weatherstore.ForecastElement {
	if f == nil {
		return nil
	}
	now := displayNow()
	var out []weatherstore.ForecastElement
	for _, el := range f.NextDays {
		start := parseTimeSafe(el.StartTime)
		if el.Value != "" && !start.IsZero() && isDayAfter(start, now) {
			out = append(out, el)
		}
	}
	return out
}

// isDayAfter start 是不是 now 的隔天（用 start 自己的時區算日期）.
func isDayAfter(start, now time.Time) bool {
	y, m, d := now.In(start.Location()).Date()
	ty, tm, td := time.Date(y, m, d+1, 0, 0, 0, 0, start.Location()).Date()
	sy, sm, sd := start.Date()
	return sy == ty && sm == tm && sd == td
}

// TomorrowForecast [F1215-75] 只有明天那幾段的預報（Elements 換成明天的時段）；沒有明天回 nil.
// 「那明天呢」的天氣卡與建議都用它 —— NEVER 拿今天的數字給明天的建議.
func TomorrowForecast(f *weatherstore.WeatherForecast) *weatherstore.WeatherForecast {
	tomorrow := tomorrowElements(f)
	if len(tomorrow) == 0 {
		return nil
	}
	return &weatherstore.WeatherForecast{City: f.City, District: f.District, Elements: tomorrow}
}

// FormatTomorrowForecast [F1215-75] 「那明天呢」的天氣卡：地點 + 明天天氣預報（f 是 TomorrowForecast 的結果）.
func FormatTomorrowForecast(f *weatherstore.WeatherForecast) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s\n", f.City, f.District)
	sb.WriteString(tomorrowHeading)
	writeElements(&sb, f.Elements)
	return sb.String()
}

func unitSuffix(elementName string) string {
	switch elementName {
	case "PoP12h", "PoP6h", "RH":
		return "%"
	case "AT", "T", "Td":
		return "℃"
	default:
		return ""
	}
}
