package fitness

import "testing"

// [F1208-90] 決策 9d19e813：性別（關鍵字路徑與單獨男/女路徑）只在整句除了身體資料以外沒有其他字時寫入；體重身高照舊採用.
func TestParseProfileSexOnlyWhenBodyOnly(t *testing.T) {
	// 多了字（別記、幫我記、客套字、前一子句的改口、其他資料）就不寫性別、整句 ok=false.
	t.Run("not_written", func(t *testing.T) {
		for _, text := range []string{
			"別記性別女", "ㄅ要記性別女", "幫我記性別女", "性別女，女兒5歲", "剛剛打錯了，性別女", "其他資料 我性別女",
		} {
			u, ok := ParseProfile(text)
			if ok || u != (ProfileUpdate{}) {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (ProfileUpdate{}, false)", text, u, ok)
			}
		}
	})

	// 對照：本來就被 sexRejected 擋下的句子，修後仍不寫.
	t.Run("control_already_rejected", func(t *testing.T) {
		for _, text := range []string{"我沒說性別女", "性別女，不對", "性別女 打错了", "性別女 打误了"} {
			u, ok := ParseProfile(text)
			if ok || u != (ProfileUpdate{}) {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (ProfileUpdate{}, false)", text, u, ok)
			}
		}
	})

	// 對照：純身體資料句照寫（規則過嚴時這裡紅）.
	t.Run("control_written", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			want ProfileUpdate
		}{
			{"性別女 50公斤", ProfileUpdate{WeightKG: 50, Sex: "female"}},
			{"性別女 體重70", ProfileUpdate{WeightKG: 70, Sex: "female"}},
			{"性別女。體重70", ProfileUpdate{WeightKG: 70, Sex: "female"}},
			{"性別女", ProfileUpdate{Sex: "female"}},
			{"70公斤 男", ProfileUpdate{WeightKG: 70, Sex: "male"}},
			// 1121bfe 實測：整句仍是純身體資料（我、是 是贅字）.
			{"我是女生 體重50", ProfileUpdate{WeightKG: 50, Sex: "female"}},
			// 非純身體句：體重照採、性別不寫.
			{"性別女 體重70 我沒吃早餐", ProfileUpdate{WeightKG: 70}},
		} {
			u, ok := ParseProfile(tc.text)
			if !ok || u != tc.want {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (%+v, true)", tc.text, u, ok, tc.want)
			}
		}
	})

	// 規格 S3 覆寫（本單「規格的定案與覆寫」）：「我是女的」句中沒有 profileTokens，1121bfe 與修後都不是身體資料（實測）.
	t.Run("control_no_profile_token", func(t *testing.T) {
		if u, ok := ParseProfile("我是女的"); ok || u != (ProfileUpdate{}) {
			t.Errorf("ParseProfile(我是女的) = (%+v, %v), want (ProfileUpdate{}, false)", u, ok)
		}
	})
}

// [F1208-90] 決策 dc4326fb B：sexRejected 家族保留；GTD:2f3ac572（子句切法）與 GTD:bc6eafe2（簡體「误」）在 keywordFields 層鎖住.
// 特性測試：釘住 1121bfe 已有的行為，修前修後都綠.
func TestKeywordFieldsSexClauseScope(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		// 關鍵字前的否定只看同一子句：逗號、句號是界，空白不是.
		{"剛剛打錯了，性別女", "female"},
		{"剛剛打錯了。性別女", "female"},
		{"我沒說，性別女", "female"},
		{"我沒說。性別女", "female"},
		{"我沒說 性別女", ""},
		// 關鍵字後的另一性別字：逗號、句號切開不算同一子句，空白不切.
		{"性別女，女兒5歲", "female"},
		{"性別女。女兒5歲", "female"},
		{"性別女 女兒5歲", ""},
		// 整句後文的改口與否定字不看子句界（含簡體「错」「误」）.
		{"性別女，打误了", ""},
		{"性別女，打错了", ""},
		{"性別女，我沒吃", ""},
	} {
		if got := keywordFields(normalize(tc.text)).Sex; got != tc.want {
			t.Errorf("keywordFields(%q).Sex = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// [F1208-93] 決策 9d19e813 / dc4326fb J：整句含 ? 或 ？ 就不採用性別（體重身高照寫）；問句不是自述.
func TestParseProfileSexQuestionNotAdopted(t *testing.T) {
	t.Run("weight_kept_sex_dropped", func(t *testing.T) {
		for _, text := range []string{"70公斤 男？", "70公斤 男?", "70公斤 男 ?", "70公斤 女？", "70公斤 男生？"} {
			u, ok := ParseProfile(text)
			if !ok || u != (ProfileUpdate{WeightKG: 70}) {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want ({WeightKG:70}, true)", text, u, ok)
			}
		}
	})

	t.Run("keyword_question_not_written", func(t *testing.T) {
		for _, text := range []string{"性別女？", "性別女?", "性別是女？"} {
			u, ok := ParseProfile(text)
			if ok || u != (ProfileUpdate{}) {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (ProfileUpdate{}, false)", text, u, ok)
			}
		}
	})

	// dc4326fb J：問號在整句任何位置都不採用性別，體重照寫（規格 Q4 的期望改成這樣）.
	t.Run("question_anywhere_drops_sex_only", func(t *testing.T) {
		u, ok := ParseProfile("性別女 體重70？")
		if !ok || u != (ProfileUpdate{WeightKG: 70}) {
			t.Errorf("ParseProfile(性別女 體重70？) = (%+v, %v), want ({WeightKG:70}, true)", u, ok)
		}
	})

	t.Run("control_no_question", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			want ProfileUpdate
		}{
			{"70公斤 男", ProfileUpdate{WeightKG: 70, Sex: "male"}},
			{"70公斤 女", ProfileUpdate{WeightKG: 70, Sex: "female"}},
		} {
			u, ok := ParseProfile(tc.text)
			if !ok || u != tc.want {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (%+v, true)", tc.text, u, ok, tc.want)
			}
		}
	})
}

// [F1208-96] 決策 9d19e813：混合句不是純身體資料句，拆出的按鈕文字不帶性別（sexRejected 認不得 別/勿/莫，不能靠它）.
func TestSplitMixedSportDropsSex(t *testing.T) {
	for _, tc := range []struct {
		name, text, wantProfile string
		wantMixed               bool
	}{
		{"negated_sex_with_weight", "別記性別女 跑步30分鐘 體重70", "體重 70", true},
		{"sex_with_weight", "性別女 跑步30分鐘 體重70", "體重 70", true},
		{"sex_only", "性別女 跑步30分鐘", "", true},
		// 對照：沒有性別的混合句照舊.
		{"control_no_sex", "跑步 30分鐘 體重 70", "體重 70", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, profileText, mixed := SplitMixedSport(tc.text)
			if profileText != tc.wantProfile || mixed != tc.wantMixed {
				t.Errorf("SplitMixedSport(%q) profile = %q, mixed = %v; want %q, %v", tc.text, profileText, mixed, tc.wantProfile, tc.wantMixed)
			}
		})
	}
}
