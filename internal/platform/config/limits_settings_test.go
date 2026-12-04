package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// limitsLines 回傳擷取輸出中含 "invalid limits setting" 的行.
func limitsLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "invalid limits setting") {
			lines = append(lines, l)
		}
	}
	return lines
}

// [F1203-24] 每日上限 1–10000 整數、逾時 5–40 整數秒；邊界值有效.
func TestLimitsSettingsValid(t *testing.T) {
	tests := []struct {
		name string
		cfg  LimitsConfig
		want LimitsSettings
	}{
		{"empty is all zero", LimitsConfig{}, LimitsSettings{}},
		{"daily lower bound", LimitsConfig{QADaily: "1", StrengthDaily: "1"}, LimitsSettings{QADaily: 1, StrengthDaily: 1}},
		{"daily upper bound", LimitsConfig{PhotoDaily: "10000"}, LimitsSettings{PhotoDaily: 10000}},
		{"timeout lower bound", LimitsConfig{StrengthAITimeoutSeconds: "5"}, LimitsSettings{StrengthAITimeout: 5 * time.Second}},
		{"timeout upper bound", LimitsConfig{StrengthAITimeoutSeconds: "40"}, LimitsSettings{StrengthAITimeout: 40 * time.Second}},
		{"surrounding spaces", LimitsConfig{GeocodeDaily: " 7 "}, LimitsSettings{GeocodeDaily: 7}},
		{"all fields distinct", LimitsConfig{
			QADaily: "11", PhotoDaily: "12", IntentDaily: "13", MealTextDaily: "14",
			RecordEditDaily: "15", GeocodeDaily: "16", StrengthDaily: "17", StrengthAITimeoutSeconds: "18", IntentTimeoutSeconds: "9",
		}, LimitsSettings{QADaily: 11, PhotoDaily: 12, IntentDaily: 13, MealTextDaily: 14, RecordEditDaily: 15, GeocodeDaily: 16, StrengthDaily: 17, StrengthAITimeout: 18 * time.Second, IntentTimeout: 9 * time.Second}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want.IntentTimeout == 0 {
				want.IntentTimeout = 5 * time.Second // [F1204-08] 分類逾時未設 = 5 秒
			}
			if got := tc.cfg.Settings(); got != want {
				t.Errorf("Settings() = %+v, want %+v", got, want)
			}
		})
	}
}

// [F1203-24] 無效值：Settings 回 0、sanitize 清成 ""，每個無效欄位恰 1 行 Warn，含 limits.<key>，不含原值.
func TestLimitsSettingsInvalidWarnsWithoutValue(t *testing.T) {
	const leak = "9x9x9-LEAK"
	dailyBad := []string{"abc", "0", "-5", "1.5", "10001", leak}
	for _, f := range limitsFields() {
		bad := dailyBad
		switch f.key {
		case "strength_ai_timeout_seconds":
			bad = []string{"4", "41", "abc", leak}
		case "intent_timeout_seconds":
			bad = []string{"1", "11", "0", "abc", leak}
		}
		for _, v := range bad {
			t.Run(f.key+"="+v, func(t *testing.T) {
				logs := captureLogs(t)
				c := &Config{}
				*f.ptr(&c.Limits) = v

				if got := c.Limits.Settings(); got != (LimitsSettings{IntentTimeout: 5 * time.Second}) {
					t.Errorf("Settings() = %+v, want only the 5s intent timeout default for invalid %q", got, v)
				}
				sanitizeLimits(c)

				if *f.ptr(&c.Limits) != "" {
					t.Errorf("field not cleared: %q", *f.ptr(&c.Limits))
				}
				lines := limitsLines(logs.String())
				if len(lines) != 1 {
					t.Fatalf("warn lines = %d, want 1: %v", len(lines), lines)
				}
				if !strings.Contains(lines[0], "limits."+f.key) {
					t.Errorf("warn must name limits.%s: %s", f.key, lines[0])
				}
				if v == leak && strings.Contains(noTime(logs.String()), leak) {
					t.Errorf("log leaked the raw value: %s", logs.String())
				}
			})
		}
	}
	t.Run("valid and empty stay silent", func(t *testing.T) {
		logs := captureLogs(t)
		c := &Config{Limits: LimitsConfig{QADaily: "1", PhotoDaily: "10000", StrengthAITimeoutSeconds: "40"}}
		sanitizeLimits(c)
		if n := len(limitsLines(logs.String())); n != 0 {
			t.Errorf("warn lines = %d, want 0", n)
		}
	})
}

// [F1203-24] production.yaml 的 key 與環境變數名一致；一律 ${ENV} 佔位，未設時欄位為空（不寫死數值）.
func TestProductionYAMLMapsLimitsEnv(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "production.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	vars := []string{
		"LIMIT_QA_DAILY", "LIMIT_PHOTO_DAILY", "LIMIT_INTENT_DAILY", "LIMIT_MEAL_TEXT_DAILY",
		"LIMIT_RECORD_EDIT_DAILY", "LIMIT_GEOCODE_DAILY", "LIMIT_STRENGTH_DAILY", "LIMIT_STRENGTH_AI_TIMEOUT_SECONDS",
		"LIMIT_INTENT_TIMEOUT_SECONDS",
	}
	parse := func() LimitsConfig {
		c := &Config{}
		if err := yaml.Unmarshal(data, c); err != nil {
			t.Fatalf("parse: %v", err)
		}
		expandEnvFields(reflect.ValueOf(c).Elem())
		return c.Limits
	}
	asSlice := func(l LimitsConfig) []string {
		return []string{l.QADaily, l.PhotoDaily, l.IntentDaily, l.MealTextDaily, l.RecordEditDaily, l.GeocodeDaily, l.StrengthDaily, l.StrengthAITimeoutSeconds, l.IntentTimeoutSeconds}
	}
	want := make([]string, len(vars))
	for i, k := range vars {
		want[i] = "v" + string(rune('1'+i))
		t.Setenv(k, want[i])
	}
	if got := asSlice(parse()); !reflect.DeepEqual(got, want) {
		t.Errorf("mapped = %v, want %v", got, want)
	}
	for _, k := range vars {
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(asSlice(parse()), ""); got != "" {
		t.Errorf("unset env must yield empty fields, got %q", got)
	}
}

// [F1203-24] 接線：經過真正的 Load()，非法值被清掉、Load 不失敗、合法值生效.
func TestLoadSanitizesLimits(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o750); err != nil {
		t.Fatal(err)
	}
	yamlText := `database:
  mongo:
    uri: ${MONGO_URI}
line:
  channel_secret: ${LINE_CHANNEL_SECRET}
  channel_token: ${LINE_CHANNEL_TOKEN}
limits:
  qa_daily: ${LIMIT_QA_DAILY}
  strength_daily: ${LIMIT_STRENGTH_DAILY}
  strength_ai_timeout_seconds: ${LIMIT_STRENGTH_AI_TIMEOUT_SECONDS}
`
	if err := os.WriteFile(filepath.Join(dir, "configs", "testenv.yaml"), []byte(yamlText), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("APP_ENV", "testenv")
	t.Setenv("MONGO_URI", "mongodb://h")
	t.Setenv("LINE_CHANNEL_SECRET", "s")
	t.Setenv("LINE_CHANNEL_TOKEN", "t")
	t.Setenv("LIMIT_QA_DAILY", "0")
	t.Setenv("LIMIT_STRENGTH_DAILY", "5")
	t.Setenv("LIMIT_STRENGTH_AI_TIMEOUT_SECONDS", "41")
	logs := captureLogs(t)

	c, err := Load()
	if err != nil {
		t.Fatalf("Load must not fail on bad limits: %v", err)
	}
	if got := c.Limits.Settings(); got != (LimitsSettings{StrengthDaily: 5, IntentTimeout: 5 * time.Second}) {
		t.Errorf("Settings() = %+v, want only StrengthDaily=5 (plus the 5s intent timeout default)", got)
	}
	if c.Limits.QADaily != "" || c.Limits.StrengthAITimeoutSeconds != "" {
		t.Errorf("invalid fields not cleared: %+v", c.Limits)
	}
	if n := len(limitsLines(logs.String())); n != 2 {
		t.Errorf("limits warn lines = %d, want 2", n)
	}
}

// [F1204-08] limits.intent_timeout_seconds：範圍 2–10；空值與越界一律回 5 秒（越界另 warn 一行、不含原值）.
func TestLimitsSettingsIntentTimeout(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		want     time.Duration
		wantWarn int
	}{
		{"lower bound", "2", 2 * time.Second, 0},
		{"middle", "7", 7 * time.Second, 0},
		{"upper bound", "10", 10 * time.Second, 0},
		{"empty means 5s", "", 5 * time.Second, 0},
		{"below range falls back to 5s", "1", 5 * time.Second, 1},
		{"above range falls back to 5s", "11", 5 * time.Second, 1},
		{"not a number falls back to 5s", "abc", 5 * time.Second, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			c := &Config{Limits: LimitsConfig{IntentTimeoutSeconds: tc.in}}
			sanitizeLimits(c)
			if got := c.Limits.Settings().IntentTimeout; got != tc.want {
				t.Errorf("IntentTimeout = %v, want %v", got, tc.want)
			}
			if n := len(limitsLines(logs.String())); n != tc.wantWarn {
				t.Errorf("warn lines = %d, want %d", n, tc.wantWarn)
			}
		})
	}
}
