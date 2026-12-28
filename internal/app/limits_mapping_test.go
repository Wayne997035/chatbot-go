package app

import (
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/webhook"
	"testing"
	"time"
)

// [F1203-24] LimitsConfig → webhook.DailyLimits 的映射：八欄填不同值，六個上限與分類逾時一一對應（photo/intent 對調會紅）[F1204-08].
func TestLimitsMapping(t *testing.T) {
	tests := []struct {
		name string
		in   *config.LimitsConfig
		want webhook.DailyLimits
	}{
		{"every field distinct", &config.LimitsConfig{
			QADaily: "11", PhotoDaily: "12", IntentDaily: "13", MealTextDaily: "14",
			RecordEditDaily: "15", StrengthDaily: "17", StrengthAITimeoutSeconds: "18", IntentTimeoutSeconds: "9",
			SearchDaily: "19", SearchOwnerDaily: "21", SearchTotalDaily: "23",
		}, webhook.DailyLimits{
			Question: 11, Photo: 12, Intent: 13, MealText: 14, RecordEdit: 15, Strength: 17, IntentTimeout: 9 * time.Second,
			Search: 19, SearchOwner: 21, SearchTotal: 23,
		}},
		{"empty means defaults", &config.LimitsConfig{}, webhook.DailyLimits{IntentTimeout: 5 * time.Second}},
		{
			"invalid values act as unset", &config.LimitsConfig{QADaily: "abc", PhotoDaily: "0", StrengthDaily: "10001", IntentTimeoutSeconds: "11"},
			webhook.DailyLimits{IntentTimeout: 5 * time.Second},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := *limitsOf(tc.in); got != tc.want {
				t.Errorf("limitsOf = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// [F1203-24] 接線守衛：經 app 實際組裝路徑（build），config 的重訓上限與逾時真的到達 webhook 與 parser.
// 必須帶 AI 金鑰：沒金鑰時 newAIRouter 回 nil、parser 為 nil，逾時斷言永遠不可能綠.
func TestBuildWiresLimits(t *testing.T) {
	cfg := &config.Config{
		AI:     config.AIConfig{GroqAPIKey: "test-key"},
		Limits: config.LimitsConfig{StrengthDaily: "7", StrengthAITimeoutSeconds: "25"},
	}
	a, err := build(cfg, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.webhook.StrengthDailyLimit(); got != 7 {
		t.Errorf("effective strength daily limit = %d, want 7", got)
	}
	p := a.webhook.StrengthParser()
	if p == nil {
		t.Fatal("strength parser is nil: AI key was not honored")
	}
	if got := p.Timeout(); got != 25*time.Second {
		t.Errorf("strength AI timeout = %v, want 25s", got)
	}

	def, err := build(&config.Config{AI: config.AIConfig{GroqAPIKey: "test-key"}}, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if def.webhook.StrengthDailyLimit() != 20 || def.webhook.StrengthParser().Timeout() != 18*time.Second {
		t.Errorf("unset limits must keep defaults 20 / 18s, got %d / %v", def.webhook.StrengthDailyLimit(), def.webhook.StrengthParser().Timeout())
	}
}
