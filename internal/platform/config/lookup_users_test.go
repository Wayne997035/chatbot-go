package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// [F1209-12] AC-3：白名單解析保留大小寫、去空白、去重；含空白或超長的項目丟棄；空 = 沒有人能用.
func TestLookupUserIDs(t *testing.T) {
	long65 := "U" + strings.Repeat("a", 64)
	long64 := "U" + strings.Repeat("b", 63)
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"spaces and duplicates keep upper U", " Uabc1, Udef2,Uabc1 ", []string{"Uabc1", "Udef2"}},
		{"empty means nobody", "", nil},
		{"only commas and blanks", " , ,, ", nil},
		{"inner space dropped", "U a,Uabc1", []string{"Uabc1"}},
		{"65 runes dropped", long65 + ",Uabc1", []string{"Uabc1"}},
		{"64 runes kept", long64, []string{long64}},
		{"control char dropped", "U\tx,U\x00y,Uok", []string{"Uok"}},
		{"case sensitive distinct", "Uabc1,uabc1", []string{"Uabc1", "uabc1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SplitUserIDs(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("SplitUserIDs(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
	// 對照：SplitList 會小寫化，上面的大寫斷言才不是空轉.
	if got := SplitList("Uabc1"); !reflect.DeepEqual(got, []string{"uabc1"}) {
		t.Fatalf("setup: SplitList should lower-case, got %q", got)
	}
}

// [F1209-12a] 驗證階段只 warn 數量：log 不含任何 userId，被丟棄的項目不留在設定值裡；形狀不符的保留.
func TestSanitizeLookupUsersLogsCountsOnly(t *testing.T) {
	logs := captureLogs(t)
	shaped := "U" + strings.Repeat("0", 32)
	c := &Config{AI: AIConfig{LookupUserIDs: shaped + ", Uabc1 ,U a, " + strings.Repeat("Z", 65)}}
	sanitizeLookupUsers(c)

	if got, want := c.AI.LookupUserIDs, shaped+",Uabc1"; got != want {
		t.Errorf("LookupUserIDs = %q, want %q", got, want)
	}
	out := logs.String()
	if !strings.Contains(out, "dropped=2") || !strings.Contains(out, "count=1") {
		t.Errorf("want counts dropped=2 and count=1 in log: %s", out)
	}
	for _, leak := range []string{"Uabc1", shaped, "U a", "ZZZZ"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q: %s", leak, out)
		}
	}

	quiet := captureLogs(t)
	sanitizeLookupUsers(&Config{AI: AIConfig{LookupUserIDs: shaped}})
	sanitizeLookupUsers(&Config{})
	if quiet.Len() != 0 {
		t.Errorf("well-formed or empty list must be silent: %s", quiet.String())
	}
}

// [F1209-12] production.yaml 的 lookup_user_ids 對應環境變數 AI_LOOKUP_USER_IDS；沒設 = 沒有人能用.
func TestProductionYAMLMapsLookupUsers(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "production.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	parse := func() *Config {
		c := &Config{}
		if err := yaml.Unmarshal(data, c); err != nil {
			t.Fatalf("parse: %v", err)
		}
		expandEnvFields(reflect.ValueOf(c).Elem())
		return c
	}
	t.Setenv("AI_LOOKUP_USER_IDS", "Uabc1,Udef2")
	a := parse().AI
	if a.LookupUserIDs == "" {
		t.Fatal("AI_LOOKUP_USER_IDS did not reach ai.lookup_user_ids")
	}
	if got := SplitUserIDs(a.LookupUserIDs); !reflect.DeepEqual(got, []string{"Uabc1", "Udef2"}) {
		t.Errorf("SplitUserIDs = %q, want [Uabc1 Udef2] (upper-case U kept)", got)
	}
	if err := os.Unsetenv("AI_LOOKUP_USER_IDS"); err != nil {
		t.Fatal(err)
	}
	a = parse().AI
	if a.LookupUserIDs != "" || len(SplitUserIDs(a.LookupUserIDs)) != 0 {
		t.Errorf("unset env must mean nobody can use it, got %q", a.LookupUserIDs)
	}
}
