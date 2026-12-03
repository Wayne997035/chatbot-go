package fitness

import (
	"chatbot-go/internal/storage/database/profile"
	"testing"
)

// [F1203-48] 整句都是身體資料才算設定；關鍵字（體重/身高/年齡/性別）片段一律採用，單位型與單獨男/女只在整句只有身體資料時採用.
func TestParseProfileWholeSentenceRule(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		want   ProfileUpdate
		wantOK bool
	}{
		{"full keyword sentence", "體重 70.5 身高170 30歲 男", ProfileUpdate{WeightKG: 70.5, HeightCM: 170, Age: 30, Sex: profile.SexMale}, true},
		{"keyword weight", "體重 58", ProfileUpdate{WeightKG: 58}, true},
		{"keyword weight with unit", "體重70公斤", ProfileUpdate{WeightKG: 70}, true},
		{"unit with filler 現在", "我現在 65公斤", ProfileUpdate{WeightKG: 65}, true},
		{"unit with filler 我", "我65公斤", ProfileUpdate{WeightKG: 65}, true},
		{"bare kg", "65kg", ProfileUpdate{WeightKG: 65}, true},
		{"weight and height units", "我 65公斤 175公分", ProfileUpdate{WeightKG: 65, HeightCM: 175}, true},
		{"age and sex", "我 30歲 男", ProfileUpdate{Age: 30, Sex: profile.SexMale}, true},
		{"age only", "我30歲", ProfileUpdate{Age: 30}, true},
		{"height keyword", "身高 175", ProfileUpdate{HeightCM: 175}, true},
		{"height unit", "175公分", ProfileUpdate{HeightCM: 175}, true},
		{"sex keyword", "性別 女", ProfileUpdate{Sex: profile.SexFemale}, true},
		{"keyword fragment adopted next to chatter", "體重 70 我男友 30歲", ProfileUpdate{WeightKG: 70}, true},
		{"keyword weight beside meal still adopted", "我體重50公斤 午餐吃了牛肉麵", ProfileUpdate{WeightKG: 50}, true},
		{"description around unit weight", "我最近瘦到 65公斤", ProfileUpdate{}, false},
		{"food weight", "晚餐吃了50公斤的西瓜", ProfileUpdate{}, false},
		{"boyfriend age", "我男友 30歲 請我吃飯", ProfileUpdate{}, false},
		{"weight out of range", "體重 999", ProfileUpdate{}, false},
		{"bare sex alone", "男", ProfileUpdate{}, false},
		{"workout text", "跑步 30分鐘", ProfileUpdate{}, false},
		{"meal with grams", "午餐 雞胸肉 200公克", ProfileUpdate{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseProfile(tt.text)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("ParseProfile(%q) = %+v, %v; want %+v, %v", tt.text, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
