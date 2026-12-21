package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/profile"
	"reflect"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// fur5Fixture 真 Parse 的夾具：answer 空 = AI 停用.
func fur5Fixture(t *testing.T, answer string) *legacyGoldenFixture {
	t.Helper()
	return aiT3cParseFixture(t, answer)
}

// [F1208-67] 性別否定句三情境（AI 停用、模型回 female、模型回 male）都 0 寫入、落問答；非否定句三情境都寫對應值.
func TestSexNegationNotWritten(t *testing.T) {
	scenarios := []struct{ name, answer string }{
		{"ai_off", ""},
		{"model_female", aiT3cProfileAnswer(`{"sex":"female"}`)},
		{"model_male", aiT3cProfileAnswer(`{"sex":"male"}`)},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			// [F1208-74] 後置否定、方言否定、反問、問句.
			for _, text := range []string{
				"性別不是女", "性別非男",
				"性別男女都不是", "性別毋是女", "性別唔係女", "性別没有女", "性別哪是女", "性別是女嗎",
				// [F1208-78][F1208-79] 允許集合外的間隔、注音／符號否定、改口（決策 463a596b 寧可問）.
				"性別ㄅ是女", "性別是女ㄇ", "性別≠女", "性別女，不對，是男", "性別女，不是男",
				// [F1208-82] 改口不再講性別、關鍵字前有另一性別字.
				"性別女，不對", "我是男生，性別女",
				// [F1208-85] 簡體「错」、關鍵字前同子句否定.
				"性別女，打错了", "我沒說性別女",
				// [F1208-90] 決策 9d19e813：非純身體資料句（多了別記、ㄅ要記、幫我記）不寫性別，三情境都落問答.
				"別記性別女", "ㄅ要記性別女", "幫我記性別女",
				// ai_fu34_test.go 的 qita_my_sex 列用固定假分類器（不經 Parse 的 validSex），翻不了面；真 Parse 的三情境在這裡證明「其他資料 我性別女」不寫.
				"其他資料 我性別女",
				// [F1208-93] 決策 dc4326fb J：整句有問號不採用性別.
				"性別女？",
			} {
				f := fur5Fixture(t, sc.answer)
				f.send(t, text)
				if got := aiT3cProfile(f); got != (profile.Profile{}) || f.qa.count() != 1 {
					t.Errorf("%q: profile=%+v qa=%d, want empty profile and qa=1", text, got, f.qa.count())
				}
			}
		})
	}

	t.Run("control_write", func(t *testing.T) {
		for _, tc := range []struct {
			text, answer string
			want         string
		}{
			{"性別女", "", profile.SexFemale},
			{"性別：男", "", profile.SexMale},
			{"性別女", aiT3cProfileAnswer(`{"sex":"female"}`), profile.SexFemale},
			{"性別：男", aiT3cProfileAnswer(`{"sex":"male"}`), profile.SexMale},
			// [F1208-74] 非否定寫法三情境照寫.
			{"性別是女生", "", profile.SexFemale},
			{"性別是女生", aiT3cProfileAnswer(`{"sex":"female"}`), profile.SexFemale},
		} {
			f := fur5Fixture(t, tc.answer)
			f.send(t, tc.text)
			if got := aiT3cProfile(f); got.Sex != tc.want || f.qa.count() != 0 {
				t.Errorf("%q (answer=%q): sex=%q qa=%d, want sex=%q qa=0", tc.text, tc.answer, got.Sex, f.qa.count(), tc.want)
			}
		}
	})
}

// fur5CacheKeys 分類快取鍵（intentcls:）的個數.
func fur5CacheKeys(mr *miniredis.Miniredis) int {
	n := 0
	for _, k := range mr.Keys() {
		if strings.HasPrefix(k, intentCachePrefix) {
			n++
		}
	}
	return n
}

// fur5WeatherFixture 真 Parse + miniredis（當 h.limiter）的夾具：分類器固定回 weather_query 與指定 place.
func fur5WeatherFixture(t *testing.T, place string) (*legacyGoldenFixture, *legacyGoldenCompleter, *miniredis.Miniredis) {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	mr := miniredis.RunT(t)
	f.h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = f.h.limiter.Close() })
	c := &legacyGoldenCompleter{answer: answerJSON("weather_query", place, "high")}
	f.h.WithIntent(intent.New(c))
	return f, c, mr
}

// [F1208-92] 決策 cbf13ec3：整句快取守門拆掉，原 TestIntentCacheBodySentenceNotStored 與 TestIntentCacheBodySentenceNotServed（身體句不存、不讀）作廢；
// 新行為（乾淨地名進快取、舊值命中）由 TestIntentCacheBodySentenceCleanPlaceStored 鎖住，含數字的參數由 TestIntentCacheNumeralArgsNotStored 與 TestIntentCacheNumeralArgsNotServed 鎖住.

// [F1208-69] 身體句被切出的數字片段、帶數字（含全形、中文數字）的地名不送地名服務、不進快取、落問答；乾淨地名與無身體數值的句子照查.
func TestBodySentenceNumericFragmentNotEgressed(t *testing.T) {
	for _, tc := range []struct {
		name, text, place string
		wantGeo           []string
		wantKeys          int // -1 = 不檢查
		wantQA            int // -1 = 不檢查
	}{
		{"fragment_70", "體重70公斤天氣", "70", nil, 0, 1},
		{"fragment_body7", "體重75公斤天氣", "體重7", nil, 0, 1},
		// [F1208-92] 決策 cbf13ec3 A：整句守門拆掉，乾淨地名進快取（原 wantKeys 0）.
		{"clean_place_in_body_sentence", "體重70公斤 陽明山天氣", "陽明山", []string{"陽明山"}, 1, -1},
		{"control_no_body", "陽明山天氣", "陽明山", []string{"陽明山"}, 1, -1},
		{"digit_place_refused", "體重70公斤 台北101天氣", "台北101", nil, 0, 1},
		// 入口摺疊後原文是「台北101」，全形 place 過不了原文子字串比對（分類結果作廢，不走本單的新條件）；spec 列 8 只斷言地名服務 0 次.
		{"fullwidth_refused", "體重70公斤 台北１０１天氣", "台北１０１", nil, 0, -1},
		{"chinese_numeral_refused", "體重七十公斤 九份天氣", "九份", nil, 0, 1},
		// [F1208-89] 決策 9843a45c：地名含任何數字字元一律不送地名服務、不進快取、落問答（原預期外送 ["台北101"]，不論原文有沒有身體數值）.
		{"digit_place_refused_without_body", "台北101天氣", "台北101", nil, 0, 1},
		// [F1208-73] 中文數字片段（含 normalize 因歧義保留的）不外送；含百千的地名一起被拒（決策 600bd8b5）.
		{"cn_fragment", "身高一百七十公分天氣", "身高一百七", nil, 0, 1},
		{"cn_ambiguous_fragment", "體重一百五十公斤天氣", "一百五", nil, 0, 1},
		{"chinese_unit_place_refused", "體重70公斤 千里天氣", "千里", nil, 0, 1},
		// [F1208-80] 列舉認不出的口語身體數值：帶關鍵字的片段與裸片段都不外送、不進快取、落問答；乾淨地名照查但原文帶身體數值不存.
		{"amb_fragment", "身高一百七天氣", "身高一百七", nil, 0, 1},
		{"mi_fragment", "身高一米七天氣", "身高一米七", nil, 0, 1},
		{"ling_fragment", "身高一七〇公分天氣", "身高一七〇公分", nil, 0, 1},
		{"amb_bare", "身高一百七天氣", "一百七", nil, 0, 1},
		{"mi_bare", "身高一米七天氣", "一米七", nil, 0, 1},
		{"ling_bare", "身高一七〇公分天氣", "一七〇", nil, 0, 1},
		// [F1208-92] 決策 cbf13ec3 A：同上（原 wantKeys 0）.
		{"amb_clean_place", "身高一百七 陽明山天氣", "陽明山", []string{"陽明山"}, 1, -1},
		// [F1208-83] 間隔 4 字、簡體關鍵字、無關鍵字的「一米七」片段同樣不外送、不進快取、落問答.
		{"gap4_bare", "身高現在大概一百七天氣", "一百七", nil, 0, 1},
		{"simp_fragment", "体重70天氣", "体重70", nil, 0, 1},
		{"mi_nokw_bare", "我一米七天氣", "一米七", nil, 0, 1},
		// [F1208-86] 斤、個子、斜線寫法的片段同樣不外送、不進快取、落問答.
		{"jin_bare", "我一百二十斤天氣", "一百二十斤", nil, 0, 1},
		{"gezi_bare", "個子一百七天氣", "一百七", nil, 0, 1},
		{"slash_bare", "170/60天氣", "170/60", nil, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, mr := fur5WeatherFixture(t, tc.place)
			f.send(t, tc.text)
			if got := f.geo.queries(); !reflect.DeepEqual(got, tc.wantGeo) && (len(got) != 0 || len(tc.wantGeo) != 0) {
				t.Errorf("geocoder queries = %q, want %q", got, tc.wantGeo)
			}
			if got := fur5CacheKeys(mr); tc.wantKeys >= 0 && got != tc.wantKeys {
				t.Errorf("intentcls keys = %d, want %d", got, tc.wantKeys)
			}
			if tc.wantQA >= 0 && f.qa.count() != tc.wantQA {
				t.Errorf("qa calls = %d, want %d", f.qa.count(), tc.wantQA)
			}
		})
	}
}

// [F1208-70] 全形數字與全形小數點的第三人句（AI 開）被否決、0 寫入、落問答；自述句照寫；AI 停用的自述句照寫（正對照）.
func TestFullwidthDigitsThirdPersonVeto(t *testing.T) {
	for _, tc := range []struct {
		name, text, answer string
		want               profile.Profile
		wantQA             int
	}{
		{"friend_digits", "朋友體重６５", `{"weight_kg":65}`, profile.Profile{}, 0},
		{"friend_kg", "朋友體重６５公斤", `{"weight_kg":65}`, profile.Profile{}, 0},
		{"friend_decimal", "朋友體重６５．５", `{"weight_kg":65.5}`, profile.Profile{}, 0},
		{"self_digits_control", "我體重６５", `{"weight_kg":65}`, profile.Profile{WeightKG: 65}, 0},
		{"self_decimal_control", "我體重６５．５", `{"weight_kg":65.5}`, profile.Profile{WeightKG: 65.5}, 0},
		{"ai_off_self_control", "我體重６５", "", profile.Profile{WeightKG: 65}, 0},
		// [F1208-75] 數字間的「。・･」摺成小數點：朋友句走第三人否決，自述句寫對 65.5；AI 停用的朋友句不斷言（GTD:d65e7a92）.
		{"friend_cjk_stop", "朋友體重65。5", `{"weight_kg":65.5}`, profile.Profile{}, 0},
		{"friend_middle_dot", "朋友體重65・5", `{"weight_kg":65.5}`, profile.Profile{}, 0},
		{"friend_halfwidth_dot", "朋友體重65･5", `{"weight_kg":65.5}`, profile.Profile{}, 0},
		{"self_cjk_stop_control", "我體重65。5", `{"weight_kg":65.5}`, profile.Profile{WeightKG: 65.5}, 0},
		{"ai_off_self_cjk_stop_control", "我體重65。5", "", profile.Profile{WeightKG: 65.5}, 0},
		// [F1208-77] 「｡」(U+FF61)同樣摺成小數點後走否決.
		{"friend_halfwidth_ideo_stop", "朋友體重65｡5", `{"weight_kg":65.5}`, profile.Profile{}, 0},
		// [F1208-81] 朋友句的兩個身體數值不併數：模型回 {65,170} 仍走第三人否決、0 寫入.
		{"friend_merge_veto", "朋友體重65。170公分", `{"weight_kg":65,"height_cm":170}`, profile.Profile{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := ""
			if tc.answer != "" {
				answer = aiT3cProfileAnswer(tc.answer)
			}
			f := fur5Fixture(t, answer)
			f.send(t, tc.text)
			if got := aiT3cProfile(f); got.WeightKG != tc.want.WeightKG || got.HeightCM != 0 || got.Age != 0 || f.qa.count() != tc.wantQA {
				t.Errorf("profile=%+v qa=%d, want %+v qa=%d", got, f.qa.count(), tc.want, tc.wantQA)
			}
			// [F1214-12] 決策 1ea7564e：AI 開、欄位全被否決（朋友句）回固定句、不轉問答（原 wantQA=1）.
			if tc.answer != "" && tc.want.WeightKG == 0 {
				if reply, _ := lastMessage(t, f.api)["text"].(string); reply != g1NotYoursReply {
					t.Errorf("reply = %q, want %q", reply, g1NotYoursReply)
				}
			}
		})
	}
}

// [F1208-70] foldFullwidthNumber：全形數字與全形小數點轉半形；中文數字、全形字母與標點、半形原文不動.
func TestFoldFullwidthNumber(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"６５．５公斤", "65.5公斤"},
		{"朋友體重６５", "朋友體重65"},
		{"三峽 ABC 台北", "三峽 ABC 台北"},
		{"ＡＢＣ，、", "ＡＢＣ，、"},
		{"體重65.5", "體重65.5"},
		{"", ""},
		// [F1208-75] 數字夾「。・･」摺成「.」（非重疊）；不夾數字的不動.
		{"65。5公斤", "65.5公斤"},
		{"65・5", "65.5"},
		{"65･5", "65.5"},
		{"６５。５", "65.5"},
		{"朋友體重65。5", "朋友體重65.5"},
		{"。5", "。5"},
		{"5。", "5。"},
		{"一。二", "一。二"},
		{"1。2。3", "1.2。3"},
		// [F1208-77] 「。」後接多位數不摺（不併數）；補「｡」.
		{"體重65。170公分", "體重65。170公分"},
		{"身高170。65公斤", "身高170。65公斤"},
		{"我170。70公斤", "我170。70公斤"},
		{"午餐吃了2。5碗飯 500。300大卡", "午餐吃了2.5碗飯 500。300大卡"},
		{"65｡5", "65.5"},
	} {
		if got := foldFullwidthNumber(tc.in); got != tc.want {
			t.Errorf("foldFullwidthNumber(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// [F1208-77] 「體重65。170公分」入口摺疊不把兩個獨立數字併成 65.17：AI 停用與模型回 {65,170} 兩情境都寫 體重 65、身高 170.
func TestFoldDoesNotMergeBodyValues(t *testing.T) {
	for _, tc := range []struct{ name, answer string }{
		{"ai_off", ""},
		{"ai_on", aiT3cProfileAnswer(`{"weight_kg":65,"height_cm":170}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fur5Fixture(t, tc.answer)
			f.send(t, "體重65。170公分")
			if got := aiT3cProfile(f); got.WeightKG != 65 || got.HeightCM != 170 {
				t.Errorf("profile=%+v, want WeightKG 65 HeightCM 170", got)
			}
		})
	}
}
