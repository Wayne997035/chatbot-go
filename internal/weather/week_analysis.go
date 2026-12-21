package weather

import (
	"context"
	"errors"
)

// 本檔是一週天氣分析 AI 請求與驗證的跨 leaf 契約；詳見 .implement/weekwx/contract.md.
// internal/weather 不得 import internal/ai（import_guard_test.go），所以 AI 介面用自己的窄型別，由 webhook 端接 *ai.Router.

// [F1221-20] stub:由第二棒 B 實作.
type WeekCompleter interface {
	// CompleteJSON 送一次要求 JSON 的生成；模型回答先過 accept，不合格由實作換下一個模型；ok=false = AI 不可用 / 全部不合格 / 額度用完.
	CompleteJSON(ctx context.Context, system, prompt string, accept func(text string) bool) (text string, ok bool)
}

// [F1221-20] stub:由第二棒 B 實作.
type PlaceAnalysis struct {
	ID           string   `json:"id"`
	RainDays     []string `json:"rain_days"`
	RainText     string   `json:"rain_text"`
	BestDay      string   `json:"best_day"`
	BestText     string   `json:"best_text"`
	ClothingText string   `json:"clothing_text"`
	OutdoorText  string   `json:"outdoor_text"`
}

// [F1221-20] stub:由第二棒 B 實作.
type WeekAnalysis struct {
	Places []PlaceAnalysis `json:"places"`
}

// [F1221-20] stub:由第二棒 B 實作.
type WeekAnalysisInput struct {
	// ID 程式給 AI 的地點 id；Days 是交給 AI 的該地點逐日資料（要求且有資料的天）.
	ID   string
	Days []DayForecast
}

var errWeekAnalysisStub = errors.New("week analysis validation not implemented")

// [F1221-20] stub:由第二棒 B 實作.
func ValidateWeekAnalysis(_ string, _ []WeekAnalysisInput) error {
	return errWeekAnalysisStub
}
