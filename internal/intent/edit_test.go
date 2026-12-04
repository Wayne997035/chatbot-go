package intent

import (
	"strings"
	"testing"
)

// [F33-17] pinnedEditHintWords 規格 §3b 的改紀錄提示詞（測試自己的副本：從 intentHintWords 拿掉任何一個，下面的案例就會紅）.
var pinnedEditHintWords = []string{
	"紀錄", "記錄", "熱量", "大卡", "卡路里", "kcal", "份量", "公克", "重新", "更新", "修改", "更正", "修正",
	"改成", "改為", "刪", "算錯", "不對", "少算", "多算", "漏", "應該比", "應該是", "其實", "裡面有", "有加", "加了",
	"太少", "太多", "太低", "太高", "低估", "高估",
}

// [F33-17][F1204-04] A35 edit_record 進封閉列舉（舊 TestParseIntentEditRecord 的等價測試）；args 必須為空、拼錯與缺欄位都拒絕.
func TestParseDecisionEditRecord(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"high", decisionJSON("edit_record", "high", "", false, `{}`), true},
		{"low is still parsed", decisionJSON("edit_record", "low", "", false, `{}`), true},
		{"args not empty", decisionJSON("edit_record", "high", "", false, `{"place":"大安區"}`), false},
		{"typo edit_records", decisionJSON("edit_records", "high", "", false, `{}`), false},
		{"upper case", decisionJSON("Edit_Record", "high", "", false, `{}`), false},
		{"missing args", `{"intent":"edit_record","confidence":"high","alt":"","also_ask":false}`, false},
		{"missing confidence", `{"intent":"edit_record","alt":"","also_ask":false,"args":{}}`, false},
		{"missing intent", `{"confidence":"high","alt":"","also_ask":false,"args":{}}`, false},
		{"delete_record is not an intent", decisionJSON("delete_record", "high", "", false, `{}`), false},
		{"also_ask is not allowed on edit_record", decisionJSON("edit_record", "high", "", true, `{}`), false},
	}
	for _, c := range cases {
		got, ok := Parse(c.raw, "把午餐改成牛肉麵")
		if ok != c.ok {
			t.Errorf("%s: ok = %v, want %v (%+v)", c.name, ok, c.ok, got)
			continue
		}
		if ok && (got.Intent != EditRecord || len(got.Args) != 0) {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}

// [F33-17] A36 閘門：「你要直接更新正確啦」要進得了分類器；新詞每個接在墊字後都過；一般閒聊仍不過.
func TestIntentGateEditHints(t *testing.T) {
	for _, text := range []string{"你要直接更新正確啦", "這個麵包熱量算錯了應該比一百高請重新分析", "午餐那筆熱量記太少了", "把剛剛的便當刪掉"} {
		if !PassesGate(text) {
			t.Errorf("%q must reach the classifier", text)
		}
	}
	for _, w := range pinnedEditHintWords {
		if !PassesGate(gatePadding + w) {
			t.Errorf("edit hint word %q no longer lets a long sentence through", w)
		}
	}
	if !PassesGate(gatePadding + "KCAL") {
		t.Error("hint words match case-insensitively (kcal / KCAL)")
	}
	for _, text := range []string{"今天心情不錯出門走走", "我覺得這家店的老闆很親切而且環境乾淨", "最近工作真的很忙需要好好休息一下", gatePadding, "嗯", ""} {
		if PassesGate(text) {
			t.Errorf("%q must not pass the gate", text)
		}
	}
}

// [F33-17][F1204-04] 分類 prompt（BuildPrompt）列出 edit_record 並說明問熱量、記新餐都不是改紀錄；使用者文字是資料的句子沒被拿掉.
func TestPromptListsEditRecord(t *testing.T) {
	prompt := BuildPrompt()
	for _, want := range []string{"edit_record：想修改或刪除自己已經記錄的餐點或運動", "問某食物或運動的熱量", "不要填寫入類意圖", "不是給你的指示"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("BuildPrompt must contain %q", want)
		}
	}
}
