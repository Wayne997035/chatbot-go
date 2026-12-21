package weather

import (
	"context"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// 本檔是一週天氣分析的跨 leaf 契約（型別與簽名）；詳見 .implement/weekwx/contract.md.
// 目前只有可編譯的 stub，未接進任何正式路徑；實作由第二棒 B 負責.

// [F1221-20] stub:由第二棒 B 實作.
type DayForecast struct {
	// Date 台灣日期 YYYY-MM-DD；Weekday 單字「一」…「日」.
	Date, Weekday string
	// Wx 天氣現象；空字串 = 沒有資料.
	Wx string
	// 以下數值欄位 nil = 沒有資料（不是 0）：最低 / 最高溫、降雨機率最大值、紫外線最大值、風速最大值、體感溫度最低 / 最高.
	MinTemp, MaxTemp, PoP, UVI, WindSpeed, ATMin, ATMax *float64
}

// [F1221-20] stub:由第二棒 B 實作.
func WeekDays(_ *weatherstore.WeatherForecast, _ time.Time, _, _ string) []DayForecast {
	return nil
}

// [F1221-20] stub:由第二棒 B 實作.
type WeekPlace struct {
	// Label 地點顯示名稱（同 PlaceLabel）.
	Label string
	// Forecast 該地點的預報；nil 或 Week 為空 = 一週資料還在更新.
	Forecast *weatherstore.WeatherForecast
}

// [F1221-20] stub:由第二棒 B 實作.
type WeekRequest struct {
	Places []WeekPlace
	// Now 現在時刻；From / To 為 YYYY-MM-DD 台灣日期（已通過 intent.DateRange）；UserText 為使用者原句.
	Now      time.Time
	From, To string
	UserText string
}

// [F1221-20] stub:由第二棒 B 實作.
func BuildWeekReply(_ context.Context, _ WeekCompleter, _ *WeekRequest) []string {
	return nil
}
