package config

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func readProductionYAML(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "production.yaml"))
	if err != nil {
		t.Fatalf("read production.yaml: %v", err)
	}
	return data
}

// [F1226-21] 重複、清單內、未知 key、拼接、預設值語法、keyset 都拒絕並講明原因；只有整值且唯一的引用可加密.
func TestEncryptableFields_Rejects(t *testing.T) {
	const doc = `server:
  trusted_proxies: a-${PREFIXED}
database:
  mongo:
    uri: ${DUP}
    name: ${DUP}
  redis:
    addr: ${C:-d}
    password: ${MIXED}
line:
  channel_secret: x-${MIXED}
  channel_token: ${PAIR_A}:${PAIR_B}
weather:
  cron: &aliased ${ALIAS}
  cwa_base_url: *aliased
unknown_list:
  - ${IN_LIST}
unknown_key: ${UNKNOWN}
logging:
  level: $E
security:
  keyset: ${KS}
`
	tests := []struct {
		name     string
		doc      string
		fields   []SecretField
		rejected map[string]string
		wantErr  bool
	}{
		{
			name:   "every shape",
			doc:    doc,
			fields: []SecretField{{Env: "E", Path: "logging.level"}},
			rejected: map[string]string{
				"PREFIXED": "not the whole value",
				"DUP":      "referenced more than once",
				"C":        "default syntax not supported",
				"MIXED":    "referenced more than once",
				"PAIR_A":   "not the whole value",
				"PAIR_B":   "not the whole value",
				"ALIAS":    "referenced more than once",
				"IN_LIST":  "not a decryptable field",
				"UNKNOWN":  "not a decryptable field",
				"KS":       "not a decryptable field",
			},
		},
		{name: "broken yaml", doc: "server: [", wantErr: true},
		{name: "wrong type", doc: "server:\n  port: abc\n", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fields, rejected, err := EncryptableFields([]byte(tc.doc))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !slices.Equal(fields, tc.fields) {
				t.Errorf("accepted = %v, want %v", fields, tc.fields)
			}
			if !maps.Equal(rejected, tc.rejected) {
				t.Errorf("rejected = %v, want %v", rejected, tc.rejected)
			}
		})
	}
}

// [F1226-21] 真實 production.yaml：只有 keyset 不可加密，多引用一次的名字會被拒絕.
func TestEncryptableFields_ProductionYamlClean(t *testing.T) {
	data := readProductionYAML(t)
	fields, rejected, err := EncryptableFields(data)
	if err != nil {
		t.Fatalf("EncryptableFields: %v", err)
	}
	if want := map[string]string{"CRYPTO_KEYSET": "not a decryptable field"}; !maps.Equal(rejected, want) {
		t.Errorf("rejected = %v, want %v", rejected, want)
	}

	var refs []string
	for _, m := range regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`).FindAllStringSubmatch(string(data), -1) {
		if m[1] != "CRYPTO_KEYSET" {
			refs = append(refs, m[1])
		}
	}
	got := make([]string, len(fields))
	for i, sf := range fields {
		got[i] = sf.Env
	}
	slices.Sort(refs)
	sorted := slices.Sorted(slices.Values(got))
	if !slices.Equal(sorted, refs) {
		t.Errorf("accepted names = %v, want %v", sorted, refs)
	}
	if len(fields) < len(SecretFields) || !slices.Equal(fields[:len(SecretFields)], SecretFields) {
		t.Errorf("accepted fields must start with SecretFields in order, got %v", fields)
	}

	twice := append(slices.Clone(data), []byte("\nextra_copy: ${LIFF_ID}\n")...)
	_, rejected, err = EncryptableFields(twice)
	if err != nil {
		t.Fatalf("EncryptableFields: %v", err)
	}
	if got := rejected["LIFF_ID"]; got != "referenced more than once" {
		t.Errorf("rejected[LIFF_ID] = %q, want referenced more than once", got)
	}
}

// [F1226-22] 必須加密清單由欄位標記產生：順序是宣告順序、nil 指標欄位也找得到；放錯地方的標記直接 panic.
func TestSecretTags_BuildTheList(t *testing.T) {
	type inner struct {
		B string `yaml:"b" secret:"ENV_B"`
	}
	type sample struct {
		A       string `yaml:"a" secret:"ENV_A"`
		Pointer *inner `yaml:"pointer"`
		Plain   string `yaml:"plain"`
		Value   inner
	}
	want := []SecretField{
		{Env: "ENV_A", Path: "a"},
		{Env: "ENV_B", Path: "pointer.b"},
		{Env: "ENV_B2", Path: "value.c"},
	}
	type second struct {
		C string `yaml:"c" secret:"ENV_B2"`
	}
	type ordered struct {
		A       string `yaml:"a" secret:"ENV_A"`
		Pointer *inner `yaml:"pointer"`
		Value   second
	}
	if got := secretFieldsOf(reflect.TypeOf(ordered{})); !slices.Equal(got, want) {
		t.Errorf("secretFieldsOf = %v, want %v", got, want)
	}

	type tagged struct {
		X string `yaml:"x" secret:"ENV_X"`
	}
	bad := map[string]any{
		"non-string field": struct {
			N int `yaml:"n" secret:"ENV_N"`
		}{},
		"string pointer": struct {
			P *string `yaml:"p" secret:"ENV_P"`
		}{},
		"yaml dash": struct {
			S string `yaml:"-" secret:"ENV_S"`
		}{},
		"unexported": struct {
			hidden string `secret:"ENV_H"`
		}{},
		"under a skipped struct": struct {
			S tagged `yaml:"-"`
		}{},
		"slice element": struct {
			L []tagged `yaml:"l"`
		}{},
		"array element": struct {
			L [1]*tagged `yaml:"l"`
		}{},
		"map element": struct {
			M map[string]tagged `yaml:"m"`
		}{},
		"duplicate name": sample{},
	}
	for name, v := range bad {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("secretFieldsOf must panic")
				}
			}()
			secretFieldsOf(reflect.TypeOf(v))
		})
	}

	var doc map[string]any
	if err := yaml.Unmarshal(readProductionYAML(t), &doc); err != nil {
		t.Fatalf("parse production.yaml: %v", err)
	}
	if len(SecretFields) == 0 {
		t.Fatal("SecretFields is empty")
	}
	for _, sf := range SecretFields {
		if got := yamlScalar(doc, sf.Path); got != "${"+sf.Env+"}" {
			t.Errorf("tag %s: production.yaml %s = %q", sf.Env, sf.Path, strings.TrimSpace(got))
		}
	}
}
