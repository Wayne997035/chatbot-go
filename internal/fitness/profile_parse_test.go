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

// [F1203-49] 任何運動句（重訓句，或規則抓得到運動與時間/距離/熱量的句子）ParseProfile 一律不當身體資料，連帶關鍵字的也是.
func TestParseProfileWorkoutSentenceNeverProfile(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{"row1 bench", "臥推 50公斤 5下"},
		{"row2 squat sets", "深蹲 60kg 5組"},
		{"row3 deadlift", "硬舉 100公斤 3組5下"},
		{"row4 upper-case KG", "臥推 50KG 5下"},
		{"row5 mixed-case Kg", "臥推 50Kg 5下"},
		{"row6 full-width digits", "臥推 ５０公斤 ５下"},
		{"row7 chinese numerals", "深蹲 六十公斤 5組"},
		{"row12 chest day", "今天練胸 臥推 60公斤 4組8下 上斜 40公斤 3組10下"},
		{"row14 lift with weight keyword", "今天深蹲 60公斤 5下 體重 70"},
		{"row20 keyword first then lift", "體重 70 公斤 今天臥推 50公斤 5下"},
		{"row35 spaced digits", "深蹲 80 公斤 3 組 5 下"},
		{"row44 sport with weight keyword", "跑步 30分鐘 體重 70"},
		{"sport with height keyword", "跑步 30分鐘 身高 175"},
		{"three-way sentence", "體重 70 公斤 吃了牛肉麵 跑步 30分鐘"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok := ParseProfile(tt.text); ok {
				t.Errorf("ParseProfile(%q) = %+v, want ok=false", tt.text, got)
			}
		})
	}
}

// [F1203-50] HasProfileKeyword：有範圍內的 體重/身高/年齡/性別 關鍵字片段才算；單位型與單獨男/女不算.
func TestHasProfileKeyword(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"體重 70", true},
		{"身高 175", true},
		{"年齡 30", true},
		{"性別 女", true},
		{"今天深蹲 60公斤 5下 體重 70", true},
		{"我體重50公斤 午餐吃了牛肉麵", true},
		{"體重 999", false},
		{"65公斤", false},
		{"男", false},
		{"30歲", false},
		{"跑步 30分鐘", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			if got := HasProfileKeyword(tt.text); got != tt.want {
				t.Errorf("HasProfileKeyword(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

// [F1203-60] SplitMixedSport：只有「非重訓運動句 + 關鍵字」才拆；profileText 重組後一定被 ParseProfile 當整句身體資料.
func TestSplitMixedSport(t *testing.T) {
	tests := []struct {
		name        string
		text        string
		wantWorkout string
		wantProfile string
		wantMixed   bool
	}{
		{"row44 sport with weight", "跑步 30分鐘 體重 70", "跑步 30分鐘", "體重 70", true},
		{"row51 sport with height", "跑步 30分鐘 身高 175 30歲", "跑步 30分鐘 30歲", "身高 175", true},
		{"weight with unit is removed whole", "跑步 30分鐘 體重 70公斤", "跑步 30分鐘", "體重 70", true},
		{"keyword first", "體重 70.5 公斤 跑步 30分鐘", "跑步 30分鐘", "體重 70.5", true},
		{"several keywords in canonical order", "性別 女 年齡 30 身高 160 體重 55 跑步 30分鐘", "跑步 30分鐘", "體重 55 身高 160 年齡 30 性別 女", true},
		{"three-way sentence", "體重 70 公斤 吃了牛肉麵 跑步 30分鐘", "吃了牛肉麵 跑步 30分鐘", "體重 70", true},
		{"lift sentence is not mixed (row14)", "今天深蹲 60公斤 5下 體重 70", "", "", false},
		{"lift sentence keyword first (row20)", "體重 70 公斤 今天臥推 50公斤 5下", "", "", false},
		{"no keyword (row32 run)", "跑步 30分鐘", "", "", false},
		{"no keyword (row32 weights)", "重訓 1小時", "", "", false},
		{"unit weight is not a keyword", "我 65公斤 跑步 30分鐘", "", "", false},
		{"keyword without a sport", "體重 70", "", "", false},
		{"sport without an amount", "我今天跑步 體重 70", "", "", false},
		{"keyword out of range", "跑步 30分鐘 體重 999", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workoutText, profileText, mixed := SplitMixedSport(tt.text)
			if workoutText != tt.wantWorkout || profileText != tt.wantProfile || mixed != tt.wantMixed {
				t.Fatalf("SplitMixedSport(%q) = %q, %q, %v; want %q, %q, %v",
					tt.text, workoutText, profileText, mixed, tt.wantWorkout, tt.wantProfile, tt.wantMixed)
			}
			if !mixed {
				return
			}
			if p := Parse(workoutText); p.Activity == nil || !p.HasAmount() {
				t.Errorf("workoutText %q must still parse as a workout", workoutText)
			}
			if _, ok := ParseProfile(profileText); !ok || !isBodyOnly(normalize(profileText)) {
				t.Errorf("profileText %q must be accepted as a whole-sentence profile", profileText)
			}
		})
	}
}

// [F1203-55] 拿掉關鍵字片段（含單位）與贅字，讓記餐判斷看得到句首的餐別詞.
func TestStripProfileKeywords(t *testing.T) {
	tests := []struct {
		name, text, want, wantNoFiller string
	}{
		{"prefix keyword", "我體重50公斤 晚餐吃便當", "我 晚餐吃便當", "晚餐吃便當"},
		{"suffix keyword", "晚餐吃便當 體重 50", "晚餐吃便當", "晚餐吃便當"},
		{"out-of-range keyword is stripped too", "體重 999 午餐吃了牛肉麵", "午餐吃了牛肉麵", "午餐吃牛肉麵"},
		{"no keyword stays", "午餐吃了牛肉麵", "午餐吃了牛肉麵", "午餐吃牛肉麵"},
		{"several keywords", "性別 女 身高 160 跑步 30分鐘", "跑步 30分鐘", "跑步 30分鐘"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := StripProfileKeywords(tt.text); got != tt.want {
				t.Errorf("StripProfileKeywords(%q) = %q, want %q", tt.text, got, tt.want)
			}
			if got := StripProfileKeywordsAndFillers(tt.text); got != tt.wantNoFiller {
				t.Errorf("StripProfileKeywordsAndFillers(%q) = %q, want %q", tt.text, got, tt.wantNoFiller)
			}
		})
	}
}

// [F1203-56] SE-R2-01：「不得外送第三方」的判斷，單位型身體數字也算（重訓重量也會命中，不能拿來判斷是不是身體資料設定）；單獨男/女不算.
func TestHasBodyData(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"65公斤嗎", true},
		{"65kg嗎", true},
		{"175公分嗎", true},
		{"30歲嗎", true},
		{"體重70嗎", true},
		{"性別女", true},
		{"深蹲 60公斤", true}, // 重訓重量也命中：此函式只給「不外送」判斷用
		{"女王頭", false},
		{"中山", false},
		{"台北101", false},
		{"跑步 30分鐘", false},
		{"體重 999", false}, // 超出範圍不算
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			if got := HasBodyData(tc.text); got != tc.want {
				t.Errorf("HasBodyData(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}
