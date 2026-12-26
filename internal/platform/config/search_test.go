package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// [F1227-12] 上網查預設關閉：開關只認 true（不分大小寫、可有前後空白），而且要有 Claude 金鑰.
func TestSearchDisabledByDefault(t *testing.T) {
	const key = "SENTINEL-anthropic-key"
	tests := []struct {
		name    string
		enabled string
		key     string
		want    bool
	}{
		{"empty string", "", key, false},
		{"one", "1", key, false},
		{"yes", "yes", key, false},
		{"false", "false", key, false},
		{"true with key", "true", key, true},
		{"spaces and upper case", "  TRUE ", key, true},
		{"true but no key", "true", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &AIConfig{SearchEnabled: tt.enabled, AnthropicAPIKey: tt.key}
			if got := c.SearchOn(); got != tt.want {
				t.Errorf("SearchOn(%q, key set=%t) = %t, want %t", tt.enabled, tt.key != "", got, tt.want)
			}
		})
	}
}

// [F1227-16] 查詢次數：空、非整數、超出 1~5 一律 2；七個環境變數經 production.yaml 進到設定欄位.
func TestSearchConfigMapping(t *testing.T) {
	uses := []struct {
		name string
		in   string
		want int
	}{
		{"empty", "", 2},
		{"not a number", "abc", 2},
		{"decimal", "1.5", 2},
		{"negative", "-1", 2},
		{"zero", "0", 2},
		{"lower bound", "1", 1},
		{"surrounding spaces", " 4 ", 4},
		{"upper bound", "5", 5},
		{"six", "6", 2},
	}
	for _, tt := range uses {
		t.Run("uses "+tt.name, func(t *testing.T) {
			c := &AIConfig{SearchMaxUses: tt.in}
			if got := c.SearchUses(); got != tt.want {
				t.Errorf("SearchUses(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}

	t.Run("production yaml", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "production.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		vars := []string{
			"AI_SEARCH_ENABLED", "AI_SEARCH_MODEL", "AI_SEARCH_MAX_USES", "AI_SEARCH_OWNER_USER_IDS",
			"LIMIT_SEARCH_DAILY", "LIMIT_SEARCH_OWNER_DAILY", "LIMIT_SEARCH_TOTAL_DAILY",
		}
		values := []string{"true", "SENTINEL-model", "3", "SENTINEL-owner", "101", "102", "103"}
		parse := func() *Config {
			c := &Config{}
			if err := yaml.Unmarshal(data, c); err != nil {
				t.Fatalf("parse: %v", err)
			}
			expandEnvFields(reflect.ValueOf(c).Elem())
			return c
		}
		fields := func(c *Config) []string {
			return []string{
				c.AI.SearchEnabled, c.AI.SearchModel, c.AI.SearchMaxUses, c.AI.SearchOwnerUserIDs,
				c.Limits.SearchDaily, c.Limits.SearchOwnerDaily, c.Limits.SearchTotalDaily,
			}
		}
		for i, name := range vars {
			t.Setenv(name, values[i])
		}
		c := parse()
		if got := fields(c); !slices.Equal(got, values) {
			t.Errorf("mapped = %q, want %q", got, values)
		}
		s := c.Limits.Settings()
		if s.SearchDaily != 101 || s.SearchOwnerDaily != 102 || s.SearchTotalDaily != 103 {
			t.Errorf("Settings() search limits = %d/%d/%d, want 101/102/103", s.SearchDaily, s.SearchOwnerDaily, s.SearchTotalDaily)
		}
		for _, name := range vars {
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
		if got := strings.Join(fields(parse()), ""); got != "" {
			t.Errorf("unset env must yield empty fields, got %q", got)
		}
	})
}

// [F1227-14] [F1227-15] 壞的上限值清掉並記警告（不含值）；本人清單清洗後只記人數，log 不含任何 ID.
func TestSearchSettingsSanitized(t *testing.T) {
	t.Run("bad limits fall back with a warning", func(t *testing.T) {
		for _, bad := range []string{"0", "-5", "abc", "10001"} {
			logs := captureLogs(t)
			c := &Config{Limits: LimitsConfig{SearchDaily: bad, SearchOwnerDaily: bad, SearchTotalDaily: bad}}
			sanitizeLimits(c)
			if got := c.Limits.SearchDaily + c.Limits.SearchOwnerDaily + c.Limits.SearchTotalDaily; got != "" {
				t.Errorf("%q: fields not cleared: %q", bad, got)
			}
			lines := limitsLines(logs.String())
			if len(lines) != 3 {
				t.Fatalf("%q: warn lines = %d, want 3: %v", bad, len(lines), lines)
			}
			for i, key := range []string{"limits.search_daily", "limits.search_owner_daily", "limits.search_total_daily"} {
				if !strings.Contains(lines[i], key) {
					t.Errorf("%q: warn %d must name %s: %s", bad, i, key, lines[i])
				}
			}
		}
	})

	t.Run("a setting that does not take effect is named once", func(t *testing.T) {
		for _, tt := range []struct {
			name string
			ai   AIConfig
			want string
		}{
			{"uses out of range", AIConfig{SearchMaxUses: "10"}, "field=ai.search_max_uses reason=out_of_range"},
			{"uses not a number", AIConfig{SearchMaxUses: "SENTINEL"}, "field=ai.search_max_uses reason=not_integer"},
			{"switched on without a key", AIConfig{SearchEnabled: "true"}, "field=ai.search_enabled reason=no_claude_key"},
			{"on with a key", AIConfig{SearchEnabled: "true", AnthropicAPIKey: "SENTINEL", SearchMaxUses: "3"}, ""},
			{"off", AIConfig{SearchEnabled: "false"}, ""},
			{"off in capitals", AIConfig{SearchEnabled: " False "}, ""},
			{"not set", AIConfig{AnthropicAPIKey: "SENTINEL"}, ""},
			{"neither true nor false", AIConfig{SearchEnabled: "SENTINEL", AnthropicAPIKey: "SENTINEL"}, "field=ai.search_enabled reason=not_true_or_false"},
		} {
			logs := captureLogs(t)
			c := &Config{AI: tt.ai}
			sanitizeAI(c)
			var got []string
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, "ai.search_") {
					got = append(got, line)
				}
			}
			if want := min(len(tt.want), 1); len(got) != want || want == 1 && !strings.Contains(got[0], tt.want) {
				t.Errorf("%s: log = %q, want one line with %q", tt.name, got, tt.want)
			}
			if strings.Contains(logs.String(), "SENTINEL") {
				t.Errorf("%s: log leaks the value: %s", tt.name, logs)
			}
		}
	})

	t.Run("owner list logs counts only", func(t *testing.T) {
		logs := captureLogs(t)
		shaped := "U" + strings.Repeat("1", 32)
		long := strings.Repeat("Z", 65)
		c := &Config{AI: AIConfig{SearchOwnerUserIDs: " " + shaped + ",SENTINEL-owner,," + shaped + ",U a," + long}}
		sanitizeLookupUsers(c)

		if got, want := c.AI.SearchOwnerUserIDs, shaped+",SENTINEL-owner"; got != want {
			t.Errorf("SearchOwnerUserIDs = %q, want %q", got, want)
		}
		out := logs.String()
		for _, want := range []string{"ai.search_owner_user_ids", "dropped=2", "count=1"} {
			if !strings.Contains(out, want) {
				t.Errorf("log must contain %q: %s", want, out)
			}
		}
		for _, leak := range []string{"SENTINEL-owner", shaped, "U a", "ZZZZ"} {
			if strings.Contains(out, leak) {
				t.Errorf("log leaks %q: %s", leak, out)
			}
		}
	})
}
