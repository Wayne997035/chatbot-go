package intent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Parse [F1204-02] 解析並驗證模型輸出（封閉契約，防提示注入的邊界）：取最外層 {...}；
// 欄位 intent / confidence / alt / also_ask / args 永遠全給且不得多鍵；intent、alt 在註冊表且 alt≠intent；
// confidence 只有 high / low；also_ask 只有 Spec.AllowAlsoAsk 的意圖可為 true；
// args 只含該意圖宣告的鍵、必填齊、各鍵過自己的驗證（數字須出現在原文、地名與食物須為原文子字串）.
// 任何一項不符整筆作廢（ok=false），不做部分採用。text 是使用者原文（驗證用，不進結果）.
func Parse(raw, text string) (Decision, bool) {
	var o rawDecision
	if !decodeObject(raw, &o) {
		return Decision{}, false
	}
	out, spec, ok := o.decision()
	if !ok || !argsAllowed(spec, out.Args, text) {
		return Decision{}, false
	}
	return out, true
}

// rawDecision 模型輸出的五個必有欄位；指標為 nil = 缺欄位.
type rawDecision struct {
	Intent     *string         `json:"intent"`
	Confidence *string         `json:"confidence"`
	Alt        *string         `json:"alt"`
	AlsoAsk    *bool           `json:"also_ask"`
	Args       json.RawMessage `json:"args"`
}

// decodeObject 把最外層 {...} 解進 out：不得有多餘欄位，第一個物件之後不得再有內容.
func decodeObject(raw string, out any) bool {
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(raw[start : end+1]))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil {
		return false
	}
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

// decision 驗五欄齊全、args 形狀、意圖與信封；args 的內容由呼叫端決定驗或丟.
func (o *rawDecision) decision() (Decision, *Spec, bool) {
	if o.Intent == nil || o.Confidence == nil || o.Alt == nil || o.AlsoAsk == nil || o.Args == nil {
		return Decision{}, nil, false
	}
	args, ok := parseArgs(o.Args)
	if !ok {
		return Decision{}, nil, false
	}
	out := Decision{Intent: *o.Intent, Confidence: *o.Confidence, Alt: *o.Alt, AlsoAsk: *o.AlsoAsk, Args: args}
	spec, ok := lookup(out.Intent)
	if !ok || !validEnvelope(&out, spec) {
		return Decision{}, nil, false
	}
	return out, spec, true
}

// validEnvelope 檢查 args 以外的欄位：信心、alt、also_ask.
func validEnvelope(d *Decision, spec *Spec) bool {
	if d.Confidence != ConfidenceHigh && d.Confidence != ConfidenceLow {
		return false
	}
	if d.Alt != "" {
		if _, ok := lookup(d.Alt); !ok || d.Alt == d.Intent {
			return false
		}
	}
	return !d.AlsoAsk || spec.AllowAlsoAsk
}

// parseArgs args 必須是 JSON 物件，值只能是字串或數字（數字保留原文字面，之後仍要比對原文）；巢狀、布林、null 都作廢.
// 空字串是模型在說「沒有這一項」（問天氣沒講地名時回 "place":""），等同沒給這個鍵.
func parseArgs(raw json.RawMessage) (map[string]string, bool) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic map[string]any
	if dec.Decode(&generic) != nil {
		return nil, false
	}
	out := make(map[string]string, len(generic))
	for k, v := range generic {
		switch val := v.(type) {
		case string:
			if val != "" {
				out[k] = val
			}
		case json.Number:
			out[k] = val.String()
		default:
			return nil, false
		}
	}
	return out, true
}

// argsAllowed args 只能含 Spec 宣告的鍵、必填齊（全選填的意圖至少一個）、跨鍵檢查（Spec.Cross）通過、值沒有控制字元且不超過長度上限、各鍵過自己的驗證.
func argsAllowed(spec *Spec, args map[string]string, text string) bool {
	declared := make(map[string]ArgSpec, len(spec.Args))
	for _, a := range spec.Args {
		declared[a.Name] = a
	}
	for key, val := range args {
		a, ok := declared[key]
		if !ok || utf8.RuneCountInString(val) > maxArgRunes || strings.ContainsFunc(val, unicode.IsControl) {
			return false
		}
		if !a.Validate(val, text) {
			return false
		}
	}
	for _, a := range spec.Args {
		if _, ok := args[a.Name]; a.Required && !ok {
			return false
		}
	}
	if spec.NeedOne && len(args) == 0 {
		return false
	}
	return spec.Cross == nil || spec.Cross(args)
}
