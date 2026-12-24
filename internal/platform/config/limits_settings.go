package config

import (
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// [F1203-24] 每日上限與重訓 AI 逾時的範圍；config 不 import webhook / fitness（預設只在消費端一份，先例 ai_settings.go）.
const (
	minDailyLimit = 1
	maxDailyLimit = 10000
	// 逾時上限 40 秒：看圖先例（webhook/handler.go 的 40 秒）且小於事件 55 秒期限.
	minStrengthAITimeoutSeconds = 5
	maxStrengthAITimeoutSeconds = 40
	// [F1204-08] 意圖分類階段逾時 2–10 秒；空值或越界一律 5 秒（預設在程式內，yaml 不寫死）.
	minIntentTimeoutSeconds     = 2
	maxIntentTimeoutSeconds     = 10
	defaultIntentTimeoutSeconds = 5
)

// LimitsConfig [F1203-24] 營運旋鈕：六個每日上限加重訓 AI 逾時；一律字串（環境變數只展開字串欄位），空 = 未設，用消費端預設.
// 驗證見 sanitizeLimits.
type LimitsConfig struct {
	QADaily                  string `yaml:"qa_daily"`
	PhotoDaily               string `yaml:"photo_daily"`
	IntentDaily              string `yaml:"intent_daily"`
	MealTextDaily            string `yaml:"meal_text_daily"`
	RecordEditDaily          string `yaml:"record_edit_daily"`
	StrengthDaily            string `yaml:"strength_daily"`
	StrengthAITimeoutSeconds string `yaml:"strength_ai_timeout_seconds"`
	IntentTimeoutSeconds     string `yaml:"intent_timeout_seconds"`
	// [F1227-14] 上網查的每日上限：一般人、站主、全站.
	SearchDaily      string `yaml:"search_daily"`
	SearchOwnerDaily string `yaml:"search_owner_daily"`
	SearchTotalDaily string `yaml:"search_total_daily"`
}

// LimitsSettings [F1203-24] 有型別的上限設定；零值 = 未設或無效，由消費端補預設.
type LimitsSettings struct {
	QADaily, PhotoDaily, IntentDaily, MealTextDaily, RecordEditDaily, StrengthDaily int64
	StrengthAITimeout                                                               time.Duration
	IntentTimeout                                                                   time.Duration
	SearchDaily, SearchOwnerDaily, SearchTotalDaily                                 int64
}

// limitsField [F1203-24] 一個欄位：yaml key、欄位指標、合法範圍.
type limitsField struct {
	key      string
	ptr      func(*LimitsConfig) *string
	min, max int
}

func limitsFields() []limitsField {
	daily := func(key string, ptr func(*LimitsConfig) *string) limitsField {
		return limitsField{key, ptr, minDailyLimit, maxDailyLimit}
	}
	return []limitsField{
		daily("qa_daily", func(l *LimitsConfig) *string { return &l.QADaily }),
		daily("photo_daily", func(l *LimitsConfig) *string { return &l.PhotoDaily }),
		daily("intent_daily", func(l *LimitsConfig) *string { return &l.IntentDaily }),
		daily("meal_text_daily", func(l *LimitsConfig) *string { return &l.MealTextDaily }),
		daily("record_edit_daily", func(l *LimitsConfig) *string { return &l.RecordEditDaily }),
		daily("strength_daily", func(l *LimitsConfig) *string { return &l.StrengthDaily }),
		{
			"strength_ai_timeout_seconds", func(l *LimitsConfig) *string { return &l.StrengthAITimeoutSeconds },
			minStrengthAITimeoutSeconds, maxStrengthAITimeoutSeconds,
		},
		{
			"intent_timeout_seconds", func(l *LimitsConfig) *string { return &l.IntentTimeoutSeconds },
			minIntentTimeoutSeconds, maxIntentTimeoutSeconds,
		},
		daily("search_daily", func(l *LimitsConfig) *string { return &l.SearchDaily }),
		daily("search_owner_daily", func(l *LimitsConfig) *string { return &l.SearchOwnerDaily }),
		daily("search_total_daily", func(l *LimitsConfig) *string { return &l.SearchTotalDaily }),
	}
}

// parseLimit [F1203-24] 回傳整數與無效原因（"" = 合法或未設）；空字串 = 未設.
func parseLimit(v string, lo, hi int) (n int, reason string) {
	if v == "" {
		return 0, ""
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, "not_integer"
	}
	if n < lo || n > hi {
		return 0, "out_of_range"
	}
	return n, ""
}

// sanitizeLimits [F1203-24] 逐欄驗證；無效欄位清成 "" 並 warn 一行（欄位名與原因，不含值，可能是誤貼的機密），不讓 Load 失敗.
func sanitizeLimits(c *Config) {
	l := &c.Limits
	for _, f := range limitsFields() {
		if _, reason := parseLimit(*f.ptr(l), f.min, f.max); reason != "" {
			slog.Warn("invalid limits setting, using default", "field", "limits."+f.key, "reason", reason)
			*f.ptr(l) = ""
		}
	}
}

// Settings [F1203-24] 產生有型別的上限設定. 純函式：不讀環境變數、不寫 log；無效值當未設（0）.
func (c *LimitsConfig) Settings() LimitsSettings {
	n := func(v string, lo, hi int) int64 {
		got, _ := parseLimit(v, lo, hi)
		return int64(got)
	}
	intentTimeout := n(c.IntentTimeoutSeconds, minIntentTimeoutSeconds, maxIntentTimeoutSeconds)
	if intentTimeout == 0 { // 空值與越界（已被當未設）一律 5 秒
		intentTimeout = defaultIntentTimeoutSeconds
	}
	return LimitsSettings{
		QADaily:           n(c.QADaily, minDailyLimit, maxDailyLimit),
		PhotoDaily:        n(c.PhotoDaily, minDailyLimit, maxDailyLimit),
		IntentDaily:       n(c.IntentDaily, minDailyLimit, maxDailyLimit),
		MealTextDaily:     n(c.MealTextDaily, minDailyLimit, maxDailyLimit),
		RecordEditDaily:   n(c.RecordEditDaily, minDailyLimit, maxDailyLimit),
		StrengthDaily:     n(c.StrengthDaily, minDailyLimit, maxDailyLimit),
		StrengthAITimeout: time.Duration(n(c.StrengthAITimeoutSeconds, minStrengthAITimeoutSeconds, maxStrengthAITimeoutSeconds)) * time.Second,
		IntentTimeout:     time.Duration(intentTimeout) * time.Second,
		SearchDaily:       n(c.SearchDaily, minDailyLimit, maxDailyLimit),
		SearchOwnerDaily:  n(c.SearchOwnerDaily, minDailyLimit, maxDailyLimit),
		SearchTotalDaily:  n(c.SearchTotalDaily, minDailyLimit, maxDailyLimit),
	}
}
