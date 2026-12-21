package intent

import "testing"

// [F1207-02] update_profile 的 sex 必須等於規則從原文抽到的性別：「我男友」不是傳訊者自己的性別，
// 模型回 female 或 male 都不能寫進身體資料；原文明確寫自己性別時照常通過.
func TestUpdateProfileSexMustMatchText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		text   string
		args   string
		wantOK bool
	}{
		{"boyfriend text, model says female", "體重 70 我男友 30歲", `{"weight_kg":"70","age":"30","sex":"female"}`, false},
		{"boyfriend text, model says male", "體重 70 我男友 30歲", `{"weight_kg":"70","age":"30","sex":"male"}`, false},
		{"text says female, model says male", "性別女 體重50", `{"weight_kg":"50","sex":"male"}`, false},
		{"text says female, model says female", "性別女 體重50", `{"weight_kg":"50","sex":"female"}`, true},
		{"text says male, model says male", "我是男生 體重70", `{"weight_kg":"70","sex":"male"}`, true},
		// [F1208-67] 否定句兩個值都拒.
		{"negated female, model says female", "性別不是女", `{"sex":"female"}`, false},
		{"negated female, model says male", "性別不是女", `{"sex":"male"}`, false},
		// [F1208-74] 後置否定、方言否定、反問兩個值都拒.
		{"trailing negation, model says female", "性別男女都不是", `{"sex":"female"}`, false},
		{"trailing negation, model says male", "性別男女都不是", `{"sex":"male"}`, false},
		{"dialect negation, model says female", "性別毋是女", `{"sex":"female"}`, false},
		{"dialect negation, model says male", "性別毋是女", `{"sex":"male"}`, false},
		{"rhetorical, model says female", "性別哪是女", `{"sex":"female"}`, false},
		{"rhetorical, model says male", "性別哪是女", `{"sex":"male"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := aiT1Raw("update_profile", "", "high", false, tc.args)
			if _, ok := Parse(raw, tc.text); ok != tc.wantOK {
				t.Errorf("Parse(%q, %q) ok = %v, want %v", tc.args, tc.text, ok, tc.wantOK)
			}
		})
	}
}
