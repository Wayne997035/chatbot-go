package fitness

import (
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// [F1208-67] 性別否定句不讀成被否定的性別：整句 ok=false；混其他欄位時只採其他欄位；非否定的寫法照常.
func TestParseProfileSexNegationNotAdopted(t *testing.T) {
	t.Run("negation", func(t *testing.T) {
		for _, text := range []string{
			"性別不是女", "性別不是男", "我性別不是女的", "性別非女", "性別沒有女", "性別並不是女", "性別絕對不是女", "性別非男非女",
			// [F1208-74] 後置否定、方言否定、反問、問句、無標點的「男女」.
			"性別男女都不是", "性別男或女都不是", "性別毋是女", "性別唔係女", "性別没有女", "性別无女",
			"性別冇女", "性別哪是女", "性別是女嗎", "性別是女吗", "性別男女",
			// [F1208-78] 允許集合外的間隔與注音／符號否定；[F1208-79] 後文改口或另一性別字（決策 463a596b 寧可問）.
			"性別ㄅ是女", "性別怎是女", "性別!=女", "性別≠女", "性別是女ㄇ", "性別是女么", "性別女≠", "性別女ㄅ",
			"性別就是女", "性別我是女", "性別填女", "性別女，不是男", "性別女，不對，是男", "性別女，打錯，男",
		} {
			u, ok := ParseProfile(text)
			if ok || u.Sex != "" {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want ok=false and Sex empty", text, u, ok)
			}
		}
	})

	t.Run("control", func(t *testing.T) {
		for _, tc := range []struct {
			text, wantSex string
		}{
			{"性別女", "female"},
			{"性別：男", "male"},
			{"性別是女", "female"},
			{"性別為男", "male"},
			{"性別 女", "female"},
			// [F1208-74] 「性」後綴照收；[F1208-78] 允許集合內的空白、括號、等號、簡體「为」照收.
			{"性別女性", "female"},
			{"性別 是女", "female"},
			{"性別是 女", "female"},
			{"性別(女)", "female"},
			{"性別（男）", "male"},
			{"性別＝女", "female"},
			{"性別为女", "female"},
			{"性別　女", "female"},
			{"性別是女生", "female"},
		} {
			u, ok := ParseProfile(tc.text)
			if !ok || u.Sex != tc.wantSex {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want ok=true and Sex=%q", tc.text, u, ok, tc.wantSex)
			}
		}
	})

	t.Run("mixed_negation", func(t *testing.T) {
		for _, tc := range []struct {
			text string
			want ProfileUpdate
		}{
			{"性別不是女 體重70", ProfileUpdate{WeightKG: 70}},
			{"性別不是女 體重70 身高170 30歲", ProfileUpdate{WeightKG: 70, HeightCM: 170}},
			{"性別女 體重70", ProfileUpdate{WeightKG: 70, Sex: "female"}},
			{"性別女 體重70 身高170 30歲", ProfileUpdate{WeightKG: 70, HeightCM: 170, Age: 30, Sex: "female"}},
			// [F1208-74] 後置否定只丟性別；整句不是純身體資料故年齡單位型不補.
			{"性別男女都不是 體重70 身高170 30歲", ProfileUpdate{WeightKG: 70, HeightCM: 170}},
			{"性別女 體重70 我沒吃早餐", ProfileUpdate{WeightKG: 70}},
			// [F1208-79] 後文另一性別字只丟性別，其他欄位照採.
			{"性別女 體重70，男友體重80", ProfileUpdate{WeightKG: 70}},
			// [F1208-88] 純身體資料句同時出現男與女時不採用性別，其他欄位照採.
			{"70公斤 男，女", ProfileUpdate{WeightKG: 70}},
			{"70公斤 男", ProfileUpdate{WeightKG: 70, Sex: "male"}},
		} {
			u, ok := ParseProfile(tc.text)
			if !ok || u != tc.want {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (%+v, true)", tc.text, u, ok, tc.want)
			}
		}
	})

	// [F1208-74] 子句界：逗號、句號切開照收；同一子句（空白不算界）後有男女或否定字則寧可多問（決策 463a596b）；[F1208-79] 整句後文出現另一性別字也不採用（改口與否定無法機械區分）.
	t.Run("clause_scope", func(t *testing.T) {
		for _, tc := range []struct {
			text   string
			wantOK bool
			want   ProfileUpdate
		}{
			{"性別女，不是男", false, ProfileUpdate{}},
			{"性別女。體重70", true, ProfileUpdate{WeightKG: 70, Sex: "female"}},
			{"性別女 體重70 身高170 30歲", true, ProfileUpdate{WeightKG: 70, HeightCM: 170, Age: 30, Sex: "female"}},
			{"性別女", true, ProfileUpdate{Sex: "female"}},
			{"性別女 男友30歲", false, ProfileUpdate{}},
			{"性別女 沒有運動", false, ProfileUpdate{}},
			{"性別女，不對，是男", false, ProfileUpdate{}},
			{"性別女，打錯，男", false, ProfileUpdate{}},
			{"性別女，男", false, ProfileUpdate{}},
			{"性別男，女", false, ProfileUpdate{}},
			{"性別男，女兒5歲", false, ProfileUpdate{}},
			// [F1208-90] 決策 9d19e813：整句多了「女兒5歲」不是純身體資料，不寫性別（原預期 true + female）.
			{"性別女，女兒5歲", false, ProfileUpdate{}},
			// [F1208-82][F1208-84] 改口不再講性別、或關鍵字前出現另一性別字也不採用（決策 463a596b）；sexRejected 的 opp 判斷拿掉對錯都在此表上紅.
			{"性別女，不對", false, ProfileUpdate{}},
			{"性別女。打錯了", false, ProfileUpdate{}},
			{"我是男生，性別女", false, ProfileUpdate{}},
			{"性別女，錯了", false, ProfileUpdate{}},
			// [F1208-85] 簡體「错」、跨子句「ㄅ」、改口「反／誤」、關鍵字前同子句否定也不採用；前一子句的「打錯了」不算.
			{"性別女，打错了", false, ProfileUpdate{}},
			{"性別女，ㄅ對", false, ProfileUpdate{}},
			{"性別女，打反了", false, ProfileUpdate{}},
			{"性別女，筆誤", false, ProfileUpdate{}},
			{"我沒說性別女", false, ProfileUpdate{}},
			// [F1208-90] 決策 9d19e813：前一子句的「剛剛打錯了」也是多出來的字，不寫性別（原預期 true + female）；子句切法由 TestKeywordFieldsSexClauseScope 鎖.
			{"剛剛打錯了，性別女", false, ProfileUpdate{}},
		} {
			u, ok := ParseProfile(tc.text)
			if ok != tc.wantOK || u != tc.want {
				t.Errorf("ParseProfile(%q) = (%+v, %v), want (%+v, %v)", tc.text, u, ok, tc.want, tc.wantOK)
			}
		}
	})
}

// [F1208-69][F1208-73] HasNumeral：半形、全形、normalize 認得的中文數字都算；一百五、百七十這類 normalize 因歧義保留的中文數字字元也算；沒有數字、空字串不算.
func TestHasNumeral(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"70", true},
		{"台北101", true},
		{"台北１０１", true},
		{"九份", true},
		{"三峽", true},
		{"陽明山", false},
		{"", false},
		// [F1208-73] 一百五 改為 true（fur5 規格列 9 作廢）.
		{"一百五", true},
		{"身高一百七", true},
		{"百七十公分", true},
		{"千里", true},
		// [F1208-89] 決策 dc4326fb D：字集加入大寫與口語數字（壹貳參…萬億廿卅），萬華 由 false 翻成 true（本地鄉鎮清單照查，外送被擋）.
		{"萬華", true},
		// [F1208-89] 決策 9843a45c：逐 rune 判斷 unicode.IsNumber 與中文數字字集，不再依賴 normalize.
		{"〇", true},
		{"两", true},
		{"①", true},
		{"²", true},
		{"７０", true},
		{"壹佰", true},
		{"廿", true},
		{"億", true},
		{"一百多斤", true},
		{"120　斤", true},
		{"大安區", false},
		// [F1208-98] 決策 9843a45c
		{"⼋⼗", true},
		{"贰", true},
		{"陆", true},
		{"参", true},
		{"卌", true},
		{"皕", true},
		// [F1208-100] 決策 9843a45c：羅馬數字與 〹 在 NFKC 會變成字母或字集外的字，原文那份要保住
		{"Ⅻ", true},
		{"ⅬⅩⅩ", true},
		{"ⅰ", true},
		{"〹", true},
		// [F1208-104] 長輸入：數字落在第 16 byte 之後也要認得（截斷型回歸）.
		{strings.Repeat("陽", 49) + "7", true},
		{"台北市大安區復興南路一段", true},
	} {
		if got := HasNumeral(tc.text); got != tc.want {
			t.Errorf("HasNumeral(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// decidedNumeralRunes [F1208-103] 決策 dc4326fb D、d4bd1421 的字集字面：測試自己的判準，不讀產品常數 numeralRunes，字集被縮減時逐碼點測試才會紅.
const decidedNumeralRunes = "零〇一二兩两三四五六七八九十百千" + "壹貳參叁肆伍陸柒捌玖拾佰仟萬億廿卅" + "贰陆参卌皕"

// TestHasNumeralNeverNarrower [F1208-101][F1208-103] 決策 9843a45c：數字字元 = unicode.IsNumber 或決策字面字集 decidedNumeralRunes（dc4326fb D）；
// 原文或 NFKC 相容形任一份含數字字元，HasNumeral 就要回 true（只會變寬）。逐碼點掃過，另測殘缺 UTF-8 接縫.
func TestHasNumeralNeverNarrower(t *testing.T) {
	isNumeralChar := func(r rune) bool { return unicode.IsNumber(r) || strings.ContainsRune(decidedNumeralRunes, r) }
	anyNumeral := func(s string) bool { return strings.IndexFunc(s, isNumeralChar) >= 0 }
	var numerals []rune
	lost := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		s := string(r)
		if !isNumeralChar(r) && !anyNumeral(norm.NFKC.String(s)) {
			continue
		}
		numerals = append(numerals, r)
		if !HasNumeral(s) {
			lost++
			if lost <= 5 {
				t.Errorf("HasNumeral(%q U+%04X) = false, want true", s, r)
			}
		}
	}
	if lost > 0 {
		t.Fatalf("lost %d numeral code points", lost)
	}
	// 長輸入、空白後面的片段也要認得：只對短字串做 NFKC、或只看第一個空白前面，都會漏掉.
	long := strings.Repeat("陽", 48) + " "
	for _, r := range numerals {
		if s := long + string(r); !HasNumeral(s) {
			t.Fatalf("HasNumeral(48 runes, space, U+%04X) = false, want true", r)
		}
		for _, pre := range []string{"\x85", "\x80\x80", "\xbf\xbf\xbf"} {
			for _, suf := range []string{"\xe2", "\xf0", "\xe2\x85", "\xf0\x9f\x98", "\xc3"} {
				if s := pre + string(r) + suf; !HasNumeral(s) {
					t.Fatalf("HasNumeral(%q) = false, want true", s)
				}
			}
		}
	}
}
