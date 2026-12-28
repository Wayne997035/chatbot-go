package webhook

import (
	"chatbot-go/internal/fitness"
	"time"
)

// DailyLimits [F1203-24] 每人每台灣日的六個次數上限；0 = 用該項預設（各檔常數，預設只在這一份）.
// 由 config 的 limits 區塊經 app 映射而來；沒呼叫 WithLimits = 全預設.
type DailyLimits struct {
	Question, Photo, Intent, MealText, RecordEdit, Strength int64
	// IntentTimeout [F1204-08] 意圖分類階段的逾時上限；0 = 預設 5 秒.
	IntentTimeout time.Duration
	// [F1227-14] 上網查：一般人、站主各自的每人上限，與全站合計上限.
	Search, SearchOwner, SearchTotal int64
}

// [F1227-14] 上網查的預設每日上限.
const (
	searchDailyLimit      int64 = 20
	searchOwnerDailyLimit int64 = 50
	searchTotalDailyLimit int64 = 100
)

// orDefault 設定值 <= 0（未設）時回預設.
func orDefault(v, def int64) int64 {
	if v <= 0 {
		return def
	}
	return v
}

func (l *DailyLimits) question() int64   { return orDefault(l.Question, questionDailyLimit) }
func (l *DailyLimits) photo() int64      { return orDefault(l.Photo, photoDailyLimit) }
func (l *DailyLimits) intent() int64     { return orDefault(l.Intent, intentDailyLimit) }
func (l *DailyLimits) mealText() int64   { return orDefault(l.MealText, textMealDailyLimit) }
func (l *DailyLimits) recordEdit() int64 { return orDefault(l.RecordEdit, editDailyLimit) }
func (l *DailyLimits) strength() int64   { return orDefault(l.Strength, strengthDailyLimit) }

func (l *DailyLimits) search() int64      { return orDefault(l.Search, searchDailyLimit) }
func (l *DailyLimits) searchOwner() int64 { return orDefault(l.SearchOwner, searchOwnerDailyLimit) }
func (l *DailyLimits) searchTotal() int64 { return orDefault(l.SearchTotal, searchTotalDailyLimit) }

// intentTimeout [F1204-08] 意圖分類階段的逾時上限（stageMax）；未設用 intentTimeoutDefault.
func (l *DailyLimits) intentTimeout() time.Duration {
	if l.IntentTimeout <= 0 {
		return intentTimeoutDefault
	}
	return l.IntentTimeout
}

// WithLimits [F1203-24] 覆寫每日上限；零值欄位維持預設.
func (h *WebhookHandler) WithLimits(l *DailyLimits) *WebhookHandler {
	h.limits = *l
	return h
}

// StrengthDailyLimit [F1203-24] 重訓 AI 每日次數的生效上限（接線測試用）.
func (h *WebhookHandler) StrengthDailyLimit() int64 { return h.limits.strength() }

// StrengthParser [F1203-24] 目前接上的重訓解析器（接線測試讀它的逾時用；可為 nil）.
func (h *WebhookHandler) StrengthParser() *fitness.StrengthParser { return h.strength }
