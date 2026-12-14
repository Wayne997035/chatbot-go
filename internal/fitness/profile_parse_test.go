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
		// [F1208-96] 決策 9d19e813：混合句按鈕不帶性別
		{"several keywords in canonical order", "性別 女 年齡 30 身高 160 體重 55 跑步 30分鐘", "跑步 30分鐘", "體重 55 身高 160 年齡 30", true},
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

// [F1208-92] 決策 cbf13ec3：單位型身體數字的「不得外送」列舉守門整個刪除（原本的測試表隨函式刪）；改看輸出端的數字字元，見 TestHasNumeral.

// TestClearProfile [F1211-13] 只有一種讀法才算明確；看不出是哪個數字一律不算（審查 SE56-10 的例句）.
func TestClearProfile(t *testing.T) {
	for text, want := range map[string]ProfileUpdate{
		"我體重50公斤 午餐吃了牛肉麵":    {WeightKG: 50},
		"體重：65 午餐吃了沙拉":       {WeightKG: 65},
		"體重是65 早餐 2顆蛋":       {WeightKG: 65},
		"體重 70 身高 170 午餐吃便當": {WeightKG: 70, HeightCM: 170},
		"跑步 30分鐘 體重 70":      {WeightKG: 70},
		"午餐 雞胸肉 200公克 體重 70": {WeightKG: 70},
		"跑步 30 分鐘 體重 70.5":   {WeightKG: 70.5},
		"騎車 40 公里 體重 70":     {WeightKG: 70},
		"跑步 40分 體重 70":       {WeightKG: 70},
		"體重 70公斤，跑步 40分":     {WeightKG: 70},
		"體重 70 點心吃餅乾":        {WeightKG: 70},
		"體重 70 走了 8000步":     {WeightKG: 70},
		"體重 70 午餐 3顆水餃 1碗湯":  {WeightKG: 70},
		// [F1214-03] SE56-12 的對照：單位對得上的三欄照讀、不被新規則誤擋.
		"身高 170 體重 65 年齡 30": {WeightKG: 65, HeightCM: 170, Age: 30},
	} {
		if got, ok := ClearProfile(text); !ok || got != want {
			t.Errorf("ClearProfile(%q) = %+v, %v, want %+v", text, got, ok, want)
		}
	}
	for _, text := range []string{
		"我弟體重 50 我體重 65 午餐吃了牛肉麵", "昨天體重 66 今天體重 65 午餐吃了沙拉", "昨天體重 66 今天 65 午餐吃了沙拉", "目標體重60 目前體重65 午餐吃了沙拉",
		"體重不是70 是65 午餐吃了沙拉", "體重 早餐50克燕麥 吃了 現在65公斤", "體重 70 昨天 69公斤 午餐吃便當", "午餐吃了沙拉 65公斤 身高170", "我最近瘦到 65公斤", "午餐吃了牛肉麵",
		"體重 早餐50克燕麥", "體重不是70 午餐吃了便當", "我女 25歲 體重50公斤 午餐吃了牛肉麵", "晚餐吃 70公斤級選手套餐 體重 80",
		"體重 1000 午餐吃了麵", "體重 120斤 午餐吃了麵", "體重 120 台斤 午餐吃了麵", "體重 150磅 午餐吃了麵", "體重 150 LB 午餐吃了麵", "體重六十五點五 午餐吃了麵", "體重 65公斤半 午餐吃了麵", "昨天體重 66 今天六十五 午餐吃了沙拉", "昨天體重 99 今天一百五 午餐吃了沙拉", "昨天體重 66 今天65一碗沙拉", "昨天體重 66 今天６５兩顆蛋",
		// [F1214-03] SE56-12：單位不是這個關鍵字的單位（天、分鐘、公分），或國字數字黏在旁邊.
		"體重 30天瘦了 5公斤 午餐吃了沙拉", "量完體重 30分鐘後吃了早餐", "體重 170公分 午餐吃了沙拉", "上週體重 66 這週三65 午餐吃了沙拉", "體重六十五一碗沙拉",
		// [F1214-04] SE56-13：兩個性別、或性別夾「不是」.
		"性別不是男 是女 午餐吃了沙拉", "我兒子性別男 我性別女 體重 50",
	} {
		if got, ok := ClearProfile(text); ok {
			t.Errorf("ClearProfile(%q) = %+v, want not clear", text, got)
		}
	}
	// 數字還沒講完，或單位不是公斤：照前面那一截寫會寫錯.
	for _, next := range []string{"0", "點5", " 點 5", "點五", "公斤半", "公斤 半", " 半", "又半", " 又半", " 又二分之一", "公斤又 500 公克", "·5", "½", "多", " 多公斤", "幾", "斤", " 台斤", "臺斤", "市斤", "磅", " 英磅", "鎊", "lb", " LBS", " pounds", " jin", " stone", ",5", " 5", "-70", "~70", "/70", "+2"} {
		if got, ok := ClearProfile("體重 65" + next + " 午餐吃了麵"); ok {
			t.Errorf("ClearProfile(%q) = %+v, want not clear", "體重 65"+next, got)
		}
	}
	// 今天的 65 後面接的字，開頭剛好是單位：不能把 65 當成次數或份量而寫進昨天的 66.
	for _, next := range []string{
		"下午吃了沙拉", "點心吃了布丁", "分享一份沙拉", "份量變少 吃了沙拉", "個人鍋吃了一份", "片刻後吃了沙拉", "杯麵吃了一碗", "次日吃了沙拉", "月初吃了沙拉", "日式拉麵吃了一碗", "號稱吃了沙拉",
		"秒吃了沙拉", "克林姆麵包吃了一個", "卡滋雞排吃了一份", "元宵吃了一碗", "組合餐吃了一份", "歲末聚餐吃了火鍋", "小時候的便當吃了一個", "大卡司聚餐吃了火鍋", "公尺", "碗粿吃了一個", "顆粒麥片吃了一碗", "km", "g", "%",
	} {
		for _, text := range []string{"昨天體重 66 今天 65 " + next, "昨天體重 66 今天65" + next} {
			if got, ok := ClearProfile(text); ok {
				t.Errorf("ClearProfile(%q) = %+v, want not clear", text, got)
			}
		}
	}
}

// TestClearProfileSexOnlyWhenBodyOnly [F1214-02] 按鈕路徑（ClearProfile）的性別與直接路徑（ParseProfile）同一道閘：只在整句都是身體資料、且沒有問號時採用.
func TestClearProfileSexOnlyWhenBodyOnly(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       ProfileUpdate
	}{
		{"negated_by_bie", "別記性別女 體重65 午餐吃了牛肉麵", ProfileUpdate{WeightKG: 65}},
		{"mixed_with_meal", "身高 170 體重 65 年齡 30 性別 女 午餐吃了牛肉麵", ProfileUpdate{WeightKG: 65, HeightCM: 170, Age: 30}},
		{"body_only_all_four", "身高 170 體重 65 年齡 30 性別 女", ProfileUpdate{WeightKG: 65, HeightCM: 170, Age: 30, Sex: "female"}},
		// [F1214-06] 問號（含 ❓ ❔）下性別不採用，數字欄照舊.
		{"question_mark_ascii", "身高 170 性別女?", ProfileUpdate{HeightCM: 170}},
		{"question_mark_red", "身高 170 性別女❓", ProfileUpdate{HeightCM: 170}},
		{"question_mark_white", "身高 170 性別女❔", ProfileUpdate{HeightCM: 170}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ClearProfile(tc.text)
			if !ok || got != tc.want {
				t.Errorf("ClearProfile(%q) = %+v, %v, want %+v, true", tc.text, got, ok, tc.want)
			}
		})
	}
}

// TestParseProfileClearProfileEmojiQuestionNoSex [F1214-06] 釘住用：問句（含 ❓ ❔ ﹖）下兩條路都不採性別（數字欄照舊）.
// 裁決 (b)：❓ ❔ ﹖ 不是 profileNoise，isBodyOnly 先為 false，所以 hasQuestionMark 改不改這些列都綠；? ？ 兩列才靠 hasQuestionMark.
func TestParseProfileClearProfileEmojiQuestionNoSex(t *testing.T) {
	for _, q := range []string{"❓", "❔", "﹖", "?", "？"} {
		if u, _ := ParseProfile("性別女" + q); u.Sex != "" {
			t.Errorf("ParseProfile(性別女%s).Sex = %q, want empty", q, u.Sex)
		}
		if u, ok := ClearProfile("身高 170 性別女" + q); !ok || u.Sex != "" || u.HeightCM != 170 {
			t.Errorf("ClearProfile(身高 170 性別女%s) = %+v, %v, want height 170 and no sex", q, u, ok)
		}
	}
	if u, ok := ClearProfile("身高 170 性別女"); !ok || u.Sex != "female" {
		t.Errorf("control: ClearProfile(身高 170 性別女) = %+v, %v, want sex female", u, ok)
	}
}
