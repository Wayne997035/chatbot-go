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

// formatOne 單筆天氣預報的卡（只有今天；[F1221-14] 明天一律走一週分析），多地點合成用.
func formatOne(f *weatherstore.WeatherForecast) string {
	return FormatTodayForecast(f)
}

// FormatTodayForecast [F1215-77] 天氣卡的今天段：地點 + 現在的時段. 依今天算的建議接在這段後面.
func FormatTodayForecast(f *weatherstore.WeatherForecast) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s\n天氣預報:\n", f.City, f.District)
	writeElements(&sb, f.Elements)
	return sb.String()
}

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
// NEVER 把今天標成明天. 問答背景從這裡取（天氣卡只講今天，[F1221-14]）.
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
