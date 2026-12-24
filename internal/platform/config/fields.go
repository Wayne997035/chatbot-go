package config

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// secretTag 標在必須加密的 string 欄位上，值是 production.yaml 引用的環境變數名.
const secretTag = "secret"

// 不可加密的原因.
const (
	reasonTwice      = "referenced more than once"
	reasonNoField    = "not a decryptable field"
	reasonPartial    = "not the whole value"
	reasonHasDefault = "default syntax not supported"
)

// walkStringFields [F1226-20] 帶 yaml 路徑走訪每個可設定的 string 欄位；啟動解密與 cmd/secrets 共用，路徑規則只有這一份.
// security.keyset 不走訪.
func walkStringFields(v reflect.Value, path string, fn func(path string, s reflect.Value) error) error {
	switch v.Kind() {
	case reflect.Ptr:
		if v.IsNil() {
			return nil
		}
		return walkStringFields(v.Elem(), path, fn)
	case reflect.Struct:
		for i := range v.NumField() {
			field := v.Type().Field(i)
			name := yamlName(&field)
			if name == "" {
				continue
			}
			child := joinPath(path, name)
			if child == keysetPath {
				continue
			}
			if err := walkStringFields(v.Field(i), child, fn); err != nil {
				return err
			}
		}
	case reflect.String:
		if v.CanSet() {
			return fn(path, v)
		}
	}
	return nil
}

func joinPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// secretFieldsOf [F1226-22] 依宣告順序收集型別裡帶 secret 標記的欄位（走型別不走值，nil 指標欄位也找得到）.
// 標記放在解密走不到的地方、或名字重複 → panic.
func secretFieldsOf(t reflect.Type) []SecretField {
	var out []SecretField
	seen := map[string]bool{}
	var walk func(t reflect.Type, path string, reachable bool)
	walk = func(t reflect.Type, path string, reachable bool) {
		switch t.Kind() {
		case reflect.Ptr:
			walk(t.Elem(), path, reachable)
		case reflect.Slice, reflect.Array, reflect.Map:
			walk(t.Elem(), path, false)
		case reflect.Struct:
			for i := range t.NumField() {
				field := t.Field(i)
				name := yamlName(&field)
				child := joinPath(path, name)
				env := field.Tag.Get(secretTag)
				if env == "" {
					walk(field.Type, child, reachable && name != "")
					continue
				}
				if !reachable || name == "" || field.Type.Kind() != reflect.String {
					panic(fmt.Sprintf("config: secret tag %s on a field that is never decrypted", env))
				}
				if seen[env] {
					panic(fmt.Sprintf("config: secret tag %s used twice", env))
				}
				seen[env] = true
				out = append(out, SecretField{Env: env, Path: child})
			}
		}
	}
	walk(t, "", true)
	return out
}

// EncryptableFields [F1226-21] 找出設定檔裡可用 cmd/secrets 加密的參數：名字只引用一次、且是某個解密欄位的整個值.
// 不展開環境變數. fields 依 SecretFields 在前、其餘按欄位順序；rejected 是環境變數名對原因.
func EncryptableFields(data []byte) (fields []SecretField, rejected map[string]string, err error) {
	c := &Config{}
	if err := yaml.Unmarshal(data, c); err != nil {
		return nil, nil, fmt.Errorf("parse config: %w", err)
	}
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse config: %w", err)
	}
	whole, partial, err := fieldRefs(c)
	if err != nil {
		return nil, nil, err
	}
	total, defaulted := countRefs(doc)

	rejected = map[string]string{}
	accepted := map[string]bool{}
	for name, n := range total {
		if reason := rejectReason(n, len(whole.paths[name]), partial[name], defaulted[name]); reason != "" {
			rejected[name] = reason
			continue
		}
		accepted[name] = true
	}

	for _, sf := range SecretFields {
		if accepted[sf.Env] {
			fields = append(fields, SecretField{Env: sf.Env, Path: whole.paths[sf.Env][0]})
			delete(accepted, sf.Env)
		}
	}
	for _, name := range whole.order {
		if accepted[name] {
			fields = append(fields, SecretField{Env: name, Path: whole.paths[name][0]})
		}
	}
	return fields, rejected, nil
}

// wholeRefs 是「整個值就是一個引用」的欄位：order 按欄位順序，paths 是名字對 yaml 路徑.
type wholeRefs struct {
	order []string
	paths map[string][]string
}

// fieldRefs 走解密欄位，分出整值引用與只佔部分值的引用.
func fieldRefs(c *Config) (whole wholeRefs, partial map[string]bool, err error) {
	whole.paths = map[string][]string{}
	partial = map[string]bool{}
	err = walkStringFields(reflect.ValueOf(c).Elem(), "", func(path string, s reflect.Value) error {
		var names []string
		// 用啟動時同一個 os.Expand 判定：展開後只剩一個佔位字元 = 整值引用.
		out := os.Expand(s.String(), func(name string) string {
			names = append(names, name)
			return "\x00"
		})
		if len(names) == 1 && strings.TrimSpace(out) == "\x00" {
			if !slices.Contains(whole.order, names[0]) {
				whole.order = append(whole.order, names[0])
			}
			whole.paths[names[0]] = append(whole.paths[names[0]], path)
			return nil
		}
		for _, name := range names {
			partial[name] = true
		}
		return nil
	})
	return whole, partial, err
}

// countRefs 數整份 yaml（含清單、未知 key、alias）裡每個名字被引用幾次；`NAME:-x` 記在 NAME 並標為預設值語法.
func countRefs(doc any) (total map[string]int, defaulted map[string]bool) {
	total, defaulted = map[string]int{}, map[string]bool{}
	count := func(ref string) string {
		name, _, hasDefault := strings.Cut(ref, ":")
		total[name]++
		if hasDefault {
			defaulted[name] = true
		}
		return ""
	}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Interface:
			walk(v.Elem())
		case reflect.Map:
			for iter := v.MapRange(); iter.Next(); {
				walk(iter.Value())
			}
		case reflect.Slice:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.String:
			os.Expand(v.String(), count)
		}
	}
	walk(reflect.ValueOf(doc))
	return total, defaulted
}

// rejectReason 回空字串代表可加密.
func rejectReason(total, wholePaths int, partial, defaulted bool) string {
	switch {
	case defaulted:
		return reasonHasDefault
	case total > 1:
		return reasonTwice
	case wholePaths == 1:
		return ""
	case partial:
		return reasonPartial
	default:
		return reasonNoField
	}
}
