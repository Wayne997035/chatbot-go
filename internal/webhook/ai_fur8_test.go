package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/profile"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// fur8AttachLimiter 把 miniredis 接成 h.limiter（意圖快取與每日計數都走它）.
func fur8AttachLimiter(t *testing.T, f *legacyGoldenFixture, mr *miniredis.Miniredis) {
	t.Helper()
	f.h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = f.h.limiter.Close() })
}

// fur8ProfileArgs 規則（ParseProfile）從原文抽到的欄位，組成 update_profile 的 args JSON；抽不到回 false.
func fur8ProfileArgs(text string) (string, bool) {
	u, ok := fitness.ParseProfile(text)
	if !ok {
		return "", false
	}
	var parts []string
	if u.WeightKG > 0 {
		parts = append(parts, `"weight_kg":`+strconv.FormatFloat(u.WeightKG, 'f', -1, 64))
	}
	if u.HeightCM > 0 {
		parts = append(parts, `"height_cm":`+strconv.FormatFloat(u.HeightCM, 'f', -1, 64))
	}
	if u.Age > 0 {
		parts = append(parts, `"age":`+strconv.Itoa(u.Age))
	}
	if u.Sex != "" {
		parts = append(parts, `"sex":"`+u.Sex+`"`)
	}
	return "{" + strings.Join(parts, ",") + "}", true
}

// fur8WeatherFixture 同 fur5WeatherFixture（真 Parse + miniredis），另把 locals 裡的名字裝進官方地名資料（精確比對查得到，不外送）.
func fur8WeatherFixture(t *testing.T, place string, locals ...string) (*legacyGoldenFixture, *legacyGoldenCompleter, *miniredis.Miniredis) {
	t.Helper()
	f, c, mr := fur5WeatherFixture(t, place)
	repo := &namedWeatherRepo{byDistrict: map[string][]weatherstore.WeatherForecast{}}
	for _, d := range locals {
		repo.byDistrict[d] = []weatherstore.WeatherForecast{forecastOf("測試市", d)}
	}
	f.h.weatherLookup = weather.NewLookup(repo, nil, 60)
	f.h.weatherRepo = repo
	return f, c, mr
}

// fur8Body 只留四個身體欄位（UserID、UpdateTime 不比）.
func fur8Body(f *legacyGoldenFixture) profile.Profile {
	p := aiT3cProfile(f)
	return profile.Profile{WeightKG: p.WeightKG, HeightCM: p.HeightCM, Age: p.Age, Sex: p.Sex}
}

// fur8AllText 一輪裡所有訊息的文字.
func fur8AllText(turn *legacyGoldenTurn) string {
	var parts []string
	for _, reply := range turn.Replies {
		for _, msg := range reply {
			parts = append(parts, msg.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// [F1208-89] 決策 9843a45c：AI 抽出的地名含任何數字字元（阿拉伯、全形、中文）一律不送地名服務、不進意圖快取、落問答；
// 守在輸出端，不看輸入句分類.「以呼叫 0 次間接證明」geocode3: 不寫入：唯一寫入點 cached_geocoder.go 的 fetchAndCache 只在 Geocode 內（決策 dc4326fb I）.
func TestNumeralPlaceNeverEgressed(t *testing.T) {
	for _, tc := range []struct {
		name, text, place string
		wantGeo           []string
		wantKeys, wantQA  int
	}{
		{"jin_duo", "我一百多斤天氣", "一百多斤", nil, 0, 1},
		{"jiu_shi_ji", "九十幾斤天氣", "九十幾斤", nil, 0, 1},
		{"yi_bai_lai", "一百來斤天氣", "一百來斤", nil, 0, 1},
		{"tai_jin", "120台斤天氣", "120台斤", nil, 0, 1},
		{"shi_jin", "120市斤天氣", "120市斤", nil, 0, 1},
		{"decimal_jin", "120.5斤天氣", "120.5斤", nil, 0, 1},
		{"slash", "60/170天氣", "60/170", nil, 0, 1},
		{"ideographic_space", "120　斤天氣", "120　斤", nil, 0, 1},
		{"digit_place", "台北101天氣", "台北101", nil, 0, 1},
		{"jiufen", "九份天氣", "九份", nil, 0, 1},
		{"qixingtan", "七星潭天氣", "七星潭", nil, 0, 1},
		{"kangxi", "我⼋⼗公斤天氣", "⼋⼗公斤", nil, 0, 1},
		{"roman", "我ⅬⅩⅩ公斤天氣", "ⅬⅩⅩ公斤", nil, 0, 1},
		// 對照：無數字地名照查、進快取（守門過寬時這裡紅）.
		{"control_yangmingshan", "陽明山天氣", "陽明山", []string{"陽明山"}, 1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, mr := fur5WeatherFixture(t, tc.place)
			f.send(t, tc.text)
			if got := f.geo.queries(); !reflect.DeepEqual(got, tc.wantGeo) && (len(got) != 0 || len(tc.wantGeo) != 0) {
				t.Errorf("geocoder queries = %q, want %q", got, tc.wantGeo)
			}
			if got := fur5CacheKeys(mr); got != tc.wantKeys {
				t.Errorf("intentcls keys = %d, want %d", got, tc.wantKeys)
			}
			if tc.wantQA >= 0 && f.qa.count() != tc.wantQA {
				t.Errorf("qa calls = %d, want %d", f.qa.count(), tc.wantQA)
			}
		})
	}
}

// [F1208-89] 決策 dc4326fb C：本地鄉鎮清單比對照舊允許含數字字元的地名（三峽、五股、八里、萬華），不外送、回該區天氣.
func TestLocalRosterNumeralPlaceStillServed(t *testing.T) {
	for _, place := range []string{"三峽", "五股", "八里", "萬華"} {
		t.Run(place, func(t *testing.T) {
			f, _, _ := fur8WeatherFixture(t, place, place)
			f.send(t, place+"天氣")
			if got := f.geo.queries(); len(got) != 0 {
				t.Errorf("geocoder queries = %q, want none (local roster hit)", got)
			}
			if f.qa.count() != 0 || !strings.Contains(strings.Join(aiT3cRawReplies(t, f), "\n"), "降雨機率") {
				t.Errorf("qa calls = %d, replies = %q, want a weather reply and qa=0", f.qa.count(), aiT3cRawReplies(t, f))
			}
		})
	}
}

// [F1208-92] 民國日期「113/12/08」不再因列舉誤判而擋地名：地名「台北」本地命中回天氣、不外送、不叫問答.
func TestRocDateWeatherStillAnswered(t *testing.T) {
	f, _, _ := fur8WeatherFixture(t, "台北", "台北")
	f.send(t, "113/12/08 台北天氣")
	if got := f.geo.queries(); len(got) != 0 {
		t.Errorf("geocoder queries = %q, want none", got)
	}
	if f.qa.count() != 0 || !strings.Contains(strings.Join(aiT3cRawReplies(t, f), "\n"), "降雨機率") {
		t.Errorf("qa calls = %d, replies = %q, want a weather reply and qa=0", f.qa.count(), aiT3cRawReplies(t, f))
	}
}

// fur8MealAnswer 分類器 add_to_meal 的原始回覆（args.food 必須是原文子字串）.
func fur8MealAnswer(food string) string {
	return fmt.Sprintf(`{"intent":"add_to_meal","confidence":"high","alt":"","also_ask":false,"args":{"food":%q}}`, food)
}

// [F1208-89] 決策 9843a45c：意圖快取的 args 含任何數字字元就不讀（預先塞同鍵的合法舊值也被拒、重新分類）；無數字的對照命中.
func TestIntentCacheNumeralArgsNotServed(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		decision   *intent.Decision
		wantCalls  int
	}{
		{"cn_numeral_food", "午餐吃三杯雞", &intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "三杯雞"}}, 1},
		{"digit_food", "午餐吃2顆蛋", &intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "2顆蛋"}}, 1},
		{"digit_place", "台北101天氣", &intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": "台北101"}}, 1},
		{"control_clean_place", "陽明山天氣", &intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": "陽明山"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c, mr := aiT2CacheFixture(t, tc.decision)
			val, err := encodeIntentCache(tc.decision)
			if err != nil {
				t.Fatal(err)
			}
			if err := mr.Set(intentCacheKey(tc.text), string(val)); err != nil {
				t.Fatal(err)
			}
			f.send(t, tc.text)
			if c.count() != tc.wantCalls {
				t.Errorf("classifier calls = %d, want %d", c.count(), tc.wantCalls)
			}
		})
	}
}

// [F1208-89] 決策 9843a45c：args 含數字字元的分類結果不存（同句送 2 次分類器 2 次、鍵 0）；無數字的對照 2 次只叫 1 次、鍵 1.
func TestIntentCacheNumeralArgsNotStored(t *testing.T) {
	for _, tc := range []struct {
		name, text, answer  string
		wantCalls, wantKeys int
	}{
		{"cn_numeral_food", "午餐吃三杯雞", fur8MealAnswer("三杯雞"), 2, 0},
		{"digit_food", "午餐吃2顆蛋", fur8MealAnswer("2顆蛋"), 2, 0},
		{"control_clean_food", "午餐吃牛肉麵", fur8MealAnswer("牛肉麵"), 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLegacyGoldenFixture(t)
			mr := miniredis.RunT(t)
			c := &legacyGoldenCompleter{answer: tc.answer}
			f.h.WithIntent(intent.New(c))
			fur8AttachLimiter(t, f, mr)
			f.send(t, tc.text)
			f.send(t, tc.text)
			if c.count() != tc.wantCalls {
				t.Errorf("classifier calls = %d, want %d", c.count(), tc.wantCalls)
			}
			if got := fur5CacheKeys(mr); got != tc.wantKeys {
				t.Errorf("intentcls keys = %d, want %d", got, tc.wantKeys)
			}
		})
	}
}

// [F1208-89] 決策 9843a45c：守門只看輸出端 args：cachableIntent 含數字字元（中文、阿拉伯）的值回 false，無數字回 true.
func TestCachableIntentNumeralArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  intent.Decision
		want bool
	}{
		{"cn_numeral_food", intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "三杯雞"}}, false},
		{"unit_food", intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "65公斤"}}, false},
		{"digit_food", intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "2顆蛋"}}, false},
		{"digit_place", intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": "台北101"}}, false},
		{"control_clean_food", intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "牛肉麵"}}, true},
		{"control_clean_place", intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": "陽明山"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cachableIntent(&tc.res); got != tc.want {
				t.Errorf("cachableIntent(%v) = %v, want %v", tc.res.Args, got, tc.want)
			}
		})
	}
}

// [F1208-92] 決策 cbf13ec3：整句快取守門拆掉，身體句切出的乾淨地名（args 無數字）照常進快取、命中時不叫分類器.
func TestIntentCacheBodySentenceCleanPlaceStored(t *testing.T) {
	for _, tc := range []struct {
		name, text, place   string
		wantCalls, wantKeys int
	}{
		{"body_sentence", "體重70公斤 陽明山天氣", "陽明山", 1, 1},
		{"amb_body_sentence", "身高一百七 陽明山天氣", "陽明山", 1, 1},
		{"roc_date", "113/12/08 台北天氣", "台北", 1, 1},
		{"control_no_body", "陽明山天氣", "陽明山", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c, mr := fur5WeatherFixture(t, tc.place)
			f.send(t, tc.text)
			f.send(t, tc.text)
			if c.count() != tc.wantCalls {
				t.Errorf("classifier calls = %d, want %d", c.count(), tc.wantCalls)
			}
			if got := fur5CacheKeys(mr); got != tc.wantKeys {
				t.Errorf("intentcls keys = %d, want %d", got, tc.wantKeys)
			}
		})
	}

	t.Run("served", func(t *testing.T) {
		weatherDecision := &intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": "陽明山"}}
		const text = "體重70公斤 陽明山天氣"
		f, c, mr := aiT2CacheFixture(t, weatherDecision)
		val, err := encodeIntentCache(weatherDecision)
		if err != nil {
			t.Fatal(err)
		}
		if err := mr.Set(intentCacheKey(text), string(val)); err != nil {
			t.Fatal(err)
		}
		f.send(t, text)
		if c.count() != 0 {
			t.Errorf("classifier calls = %d, want 0 (clean cached value is served)", c.count())
		}
	})
}

// [F1208-91] 決策 463a596b：AI 停用的退路也套同一個第三人否決；傳訊者資料不寫他人數值（W55/W57 見 legacy_golden_test.go）.
func TestLegacyThirdPersonVeto(t *testing.T) {
	for _, tc := range []struct {
		name, text      string
		wantOff, wantOn profile.Profile
	}{
		{"friend_weight_65", "朋友體重65", profile.Profile{}, profile.Profile{}},
		{"friend_weight_80kg", "朋友體重80公斤", profile.Profile{}, profile.Profile{}},
		{"mom_height", "媽媽身高160", profile.Profile{}, profile.Profile{}},
		{"coworker_weight", "同事體重90", profile.Profile{}, profile.Profile{}},
		{"mom_short_weight", "我媽體重80公斤", profile.Profile{}, profile.Profile{}},
		{"friend_height_my_weight", "朋友身高165，我65公斤", profile.Profile{}, profile.Profile{}},
		// 對照：自述與混合句只擋他人的欄位.
		{"control_self_weight", "我體重65", profile.Profile{WeightKG: 65}, profile.Profile{WeightKG: 65}},
		// [F1214-14] 決策 9e21065f：數字左邊同一子句有自述的我就不看右邊，退路與 AI 路徑都寫自己的 65（原預期退路 0 寫入；決策 6756ddbd 的右側規則加了「我」豁免）.
		{"mixed", "我體重65 朋友體重70", profile.Profile{WeightKG: 65}, profile.Profile{WeightKG: 65}},
		// [F1214-07] 決策 1ea7564e：AI 路徑也加右側歸屬（原預期 AI 路徑寫 70 / 80）；右側有第三人詞且左邊沒有自述的我，兩條路都 0 寫入.
		{"row41_control", "體重 70 我男友 30歲", profile.Profile{}, profile.Profile{}},
		{"right_friend", "體重80公斤是我朋友", profile.Profile{}, profile.Profile{}},
		{"right_friend_de", "體重80公斤 是朋友的", profile.Profile{}, profile.Profile{}},
		// 對照：右側是自述或詞表外的字，兩條路都照寫.
		{"right_self", "體重80公斤是我的", profile.Profile{WeightKG: 80}, profile.Profile{WeightKG: 80}},
		{"right_qita", "體重70 其他資料", profile.Profile{WeightKG: 70}, profile.Profile{WeightKG: 70}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			off := fur5Fixture(t, "")
			off.send(t, tc.text)
			if got := fur8Body(off); got != tc.wantOff {
				t.Errorf("AI off: profile = %+v, want %+v", got, tc.wantOff)
			}
			// 同一句 AI 開、模型回規則抽到的欄位：右側歸屬只在退路（決策 6756ddbd），其餘欄位兩條路同結果（詞表只有一份）.
			u, ok := fur8ProfileArgs(tc.text)
			if !ok {
				return
			}
			on := fur5Fixture(t, aiT3cProfileAnswer(u))
			on.send(t, tc.text)
			if got := fur8Body(on); got != tc.wantOn {
				t.Errorf("AI on with args %s: profile = %+v, want %+v", u, got, tc.wantOn)
			}
		})
	}
}

// [F1208-94] 決策 dc4326fb F：混合句「更新身體資料」按鈕出按鈕前跑同一個第三人否決；被否決的欄位不進按鈕、全被否決就不出這顆.
func TestMixedSportProfileButtonThirdPersonVeto(t *testing.T) {
	const profileButton = "更新身體資料"
	for _, tc := range []struct {
		name, text   string
		wantButton   bool
		wantInButton string // 按鈕 text（空 = 不檢查）
		notInButton  string // 回覆裡不得出現的字（空 = 不檢查）
	}{
		{"friend_weight", "朋友 跑步30分鐘 體重70", false, "", ""},
		{"friend_weight_height", "朋友 跑步30分鐘 體重70 身高170", false, "", ""},
		// [F1208-97] 決策 6756ddbd：按鈕與退路共用右側歸屬否決.
		// [F1214-14] 決策 9e21065f：數字左邊有自述的我就不看右邊，自述體重進按鈕（原預期 false：連自述體重也不進按鈕）；朋友的身高仍被左側否決、不進按鈕.
		{"self_weight_right_friend_height", "我體重65 朋友身高170 跑步30分鐘", true, profileButton + "|體重 65", "身高"},
		{"partial_friend_height_self_weight", "朋友身高170 我體重65 跑步30分鐘", true, profileButton + "|體重 65", "身高"},
		// 對照：自述照出按鈕、按鈕帶體重 70（否決過寬時這列紅）.
		{"control_self", "跑步30分鐘 體重70", true, profileButton + "|體重 70", ""},
		{"control_self_pronoun", "我 跑步30分鐘 體重70", true, profileButton + "|體重 70", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fur5Fixture(t, "")
			turn := f.send(t, tc.text)
			all := fmt.Sprint(turn.Replies)
			if got := strings.Contains(all, profileButton); got != tc.wantButton {
				t.Errorf("has %q button = %v, want %v; replies = %+v", profileButton, got, tc.wantButton, turn.Replies)
			}
			if tc.wantInButton != "" && !strings.Contains(all, tc.wantInButton) {
				t.Errorf("replies = %+v, want a button carrying %q", turn.Replies, tc.wantInButton)
			}
			if tc.notInButton != "" && strings.Contains(all, tc.notInButton+" 170") {
				t.Errorf("replies = %+v, want the vetoed field %q kept out of the button", turn.Replies, tc.notInButton)
			}
			if !strings.Contains(all, labelRecordWorkout) {
				t.Errorf("replies = %+v, want the %q button kept", turn.Replies, labelRecordWorkout)
			}
			if got := fur8Body(f); got != (profile.Profile{}) {
				t.Errorf("the ask card must write nothing, profile = %+v", got)
			}
		})
	}
}

// [F1208-93] 決策 dc4326fb J：「70公斤 男？」兩種情境都不寫性別.
// 對照性質：退路的問句判斷（nutrition.LooksLikeQuestion）本來就讓這句落問答、不寫任何身體資料，所以 1121bfe 就綠；
// 規則層的紅燈由 fitness 的 TestParseProfileSexQuestionNotAdopted 負責.
func TestBareSexQuestion(t *testing.T) {
	for _, sc := range []struct{ name, answer string }{
		{"control_ai_off", ""},
		{"control_model_male", aiT3cProfileAnswer(`{"sex":"male"}`)},
	} {
		t.Run(sc.name, func(t *testing.T) {
			f := fur5Fixture(t, sc.answer)
			f.send(t, "70公斤 男？")
			if got := aiT3cProfile(f); got.Sex != "" {
				t.Errorf("profile = %+v, want Sex empty", got)
			}
		})
	}
}

// fur8SexHint 提示文案逐字（決策 cbf13ec3 H）；測試用字面值，不引用產品常數.
const fur8SexHint = "\n（性別沒有更新；要設定請只傳「性別女」或「性別男」）"

// [F1208-95] 決策 cbf13ec3 H：句子有性別關鍵字、但根修規則拒寫時，回覆尾端附一句設定提示；性別有寫入或沒有性別關鍵字不附.
func TestSexNotUpdatedHint(t *testing.T) {
	const hintCore = "性別沒有更新"
	build := func(t *testing.T, kind string) *legacyGoldenFixture {
		t.Helper()
		switch kind {
		case "ai_model_female":
			return fur5Fixture(t, aiT3cProfileAnswer(`{"sex":"female"}`))
		case "assistant_off":
			f := fur5Fixture(t, "")
			f.h.assistant = nil
			return f
		case "ai_off":
			return fur5Fixture(t, "")
		case "log_meal":
			f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.LogMeal, intent.ConfidenceHigh, nil))
			return f
		case "log_meal_also_ask":
			return fur5Fixture(t, `{"intent":"log_meal","confidence":"high","alt":"","also_ask":true,"args":{}}`)
		}
		t.Fatalf("unknown fixture kind %q", kind)
		return nil
	}

	// 附提示：回覆尾端含提示、性別不變.
	for _, tc := range []struct {
		name, kind, text string
		wantWeight       float64
	}{
		{"qa_ai_on_bie_ji", "ai_model_female", "別記性別女", 0},
		{"qa_ai_on_bang_wo_ji", "ai_model_female", "幫我記性別女", 0},
		{"qa_assistant_off", "assistant_off", "別記性別女", 0},
		{"updated_reply_weight_only", "ai_off", "我沒說性別女 體重70", 70},
		// [F1208-99] 決策 cbf13ec3 H、d4bd1421：混合句反問卡附設定提示（反問卡什麼都不寫）
		{"mixed_ask_card", "ai_off", "性別女 跑步30分鐘", 0},
		{"mixed_ask_card_with_weight", "ai_off", "性別女 跑步30分鐘 體重70", 0},
	} {
		t.Run("hint_"+tc.name, func(t *testing.T) {
			f := build(t, tc.kind)
			turn := f.send(t, tc.text)
			got := aiT3cProfile(f)
			all := fur8AllText(&turn)
			if got.Sex != "" || got.WeightKG != tc.wantWeight {
				t.Errorf("profile = %+v, want Sex empty and WeightKG %v", got, tc.wantWeight)
			}
			if !strings.HasSuffix(all, fur8SexHint) || strings.Count(all, hintCore) != 1 {
				t.Errorf("reply = %q, want exactly one hint at the end", all)
			}
		})
	}

	// 記錄又問：合併回覆「性別沒有更新」恰 1 次、「身體資料沒有更新」恰 1 次（實際分布以實測為準）.
	t.Run("hint_log_also_ask", func(t *testing.T) {
		f := build(t, "log_meal_also_ask")
		turn := f.send(t, "性別女 午餐吃牛肉麵 熱量多少?")
		all := fur8AllText(&turn)
		if got := strings.Count(all, hintCore); got != 1 {
			t.Errorf("hint count = %d, want 1; replies = %+v", got, turn.Replies)
		}
		if got := strings.Count(all, "身體資料沒有更新"); got != 1 {
			t.Errorf("profile note count = %d, want 1; replies = %+v", got, turn.Replies)
		}
	})

	// 不附：性別有寫入、沒有性別關鍵字、記錄那則已有「身體資料沒有更新」、反問卡不是結果回覆.
	for _, tc := range []struct {
		name, kind, text string
		wantSex          string
	}{
		{"sex_written", "ai_off", "性別女 50公斤", profile.SexFemale},
		{"bare_sex_question_no_keyword", "ai_off", "70公斤 男？", ""},
		{"log_meal", "log_meal", "性別女 午餐吃牛肉麵", ""},
	} {
		t.Run("control_"+tc.name, func(t *testing.T) {
			f := build(t, tc.kind)
			turn := f.send(t, tc.text)
			if got := aiT3cProfile(f); got.Sex != tc.wantSex {
				t.Errorf("profile = %+v, want Sex %q", got, tc.wantSex)
			}
			if all := fur8AllText(&turn); strings.Contains(all, hintCore) {
				t.Errorf("reply = %q, want no %q", all, hintCore)
			}
		})
	}
}

// [F1208-96] 決策 9d19e813：混合句不是純身體資料句；「更新身體資料」按鈕不帶性別，點下去只更新體重、性別不變.
func TestMixedSportButtonNeverCarriesSex(t *testing.T) {
	const profileButton = "更新身體資料"
	for _, sc := range []struct{ name, answer string }{
		{"ai_off", ""},
		{"ai_on_model_female", aiT3cProfileAnswer(`{"weight_kg":"70","sex":"female"}`)},
	} {
		for _, text := range []string{"別記性別女 跑步30分鐘 體重70", "性別女 跑步30分鐘 體重70"} {
			t.Run(sc.name+"/"+text, func(t *testing.T) {
				f := fur5Fixture(t, sc.answer)
				turn := f.send(t, text)
				all := fmt.Sprint(turn.Replies)
				if !strings.Contains(all, profileButton+"|體重 70") {
					t.Fatalf("replies = %+v, want a button carrying %q", turn.Replies, profileButton+"|體重 70")
				}
				if strings.Contains(all, "性別 女") {
					t.Errorf("replies = %+v, the button must not carry the sex", turn.Replies)
				}
				f.send(t, "體重 70")
				if got := fur8Body(f); got != (profile.Profile{WeightKG: 70}) {
					t.Errorf("after the button profile = %+v, want only WeightKG 70", got)
				}
			})
		}
		t.Run(sc.name+"/sex_only", func(t *testing.T) {
			f := fur5Fixture(t, sc.answer)
			turn := f.send(t, "性別女 跑步30分鐘")
			all := fmt.Sprint(turn.Replies)
			if strings.Contains(all, profileButton) || !strings.Contains(all, "記成運動") {
				t.Errorf("replies = %+v, want the workout button only", turn.Replies)
			}
			if got := fur8Body(f); got != (profile.Profile{}) {
				t.Errorf("profile = %+v, want unchanged", got)
			}
		})
	}
}

// TestMixedSportProfileButtonThirdPersonVetoAI [F1214-38] 決策 1ea7564e：AI 路徑（log_workout / update_profile / log_meal 改寫）的混合句反問卡，
// 「更新身體資料」按鈕也先過第三人否決；每列都斷言問句在（證明真的走到 askMixedSport、不是落退路）.
func TestMixedSportProfileButtonThirdPersonVetoAI(t *testing.T) {
	const profileButton = "更新身體資料"
	for _, sc := range []struct{ name, answer string }{
		{"log_workout", `{"intent":"log_workout","confidence":"high","alt":"","also_ask":false,"args":{}}`},
		{"update_profile", aiT3cProfileAnswer(`{"weight_kg":70}`)},
		{"log_meal", `{"intent":"log_meal","confidence":"high","alt":"","also_ask":false,"args":{}}`},
	} {
		for _, tc := range []struct {
			name, text string
			wantButton bool
		}{
			{"friend", "朋友 跑步30分鐘 體重70", false},
			{"mother", "我媽 跑步30分鐘 體重70", false},
			{"control_self", "跑步30分鐘 體重70", true},
		} {
			t.Run(sc.name+"/"+tc.name, func(t *testing.T) {
				f := fur5Fixture(t, sc.answer)
				turn := f.send(t, tc.text)
				all := fmt.Sprint(turn.Replies)
				if !strings.Contains(all, workoutOrProfileAskMessage) {
					t.Fatalf("replies = %+v, want the ask card question %q", turn.Replies, workoutOrProfileAskMessage)
				}
				if !strings.Contains(all, labelRecordWorkout) {
					t.Errorf("replies = %+v, want the %q button kept", turn.Replies, labelRecordWorkout)
				}
				if got := strings.Contains(all, profileButton); got != tc.wantButton {
					t.Errorf("has %q button = %v, want %v; replies = %+v", profileButton, got, tc.wantButton, turn.Replies)
				}
				if tc.wantButton && !strings.Contains(all, profileButton+"|體重 70") {
					t.Errorf("replies = %+v, want a button carrying %q", turn.Replies, profileButton+"|體重 70")
				}
				if got := fur8Body(f); got != (profile.Profile{}) {
					t.Errorf("the ask card must write nothing, profile = %+v", got)
				}
			})
		}
	}
}

// TestLegacyThirdPersonVetoSimplified [F1214-40] 簡體寫法的第三人詞也否決：AI 開、手寫 args（不經 fur8ProfileArgs 的靜默 return）.
func TestLegacyThirdPersonVetoSimplified(t *testing.T) {
	for _, tc := range []struct {
		name, text, args string
		wantOn           profile.Profile
		wantNotYours     bool
	}{
		{"mother", "我妈体重60公斤", `{"weight_kg":60}`, profile.Profile{}, true},
		{"daughter", "女儿体重40", `{"weight_kg":40}`, profile.Profile{}, true},
		{"boss", "我老板体重80", `{"weight_kg":80}`, profile.Profile{}, true},
		{"classmate", "我同学体重60公斤", `{"weight_kg":60}`, profile.Profile{}, true},
		{"control_self_traditional", "我體重60公斤", `{"weight_kg":60}`, profile.Profile{WeightKG: 60}, false},
		{"control_self_simplified", "我体重60公斤", `{"weight_kg":60}`, profile.Profile{WeightKG: 60}, false},
	} {
		t.Run("ai_on/"+tc.name, func(t *testing.T) {
			f := fur5Fixture(t, aiT3cProfileAnswer(tc.args))
			turn := f.send(t, tc.text)
			if got := fur8Body(f); got != tc.wantOn {
				t.Errorf("AI on %q: profile = %+v, want %+v", tc.text, got, tc.wantOn)
			}
			if got := strings.Contains(fur8AllText(&turn), profileNotYoursMessage); got != tc.wantNotYours {
				t.Errorf("AI on %q: has not-yours message = %v, want %v; replies = %+v", tc.text, got, tc.wantNotYours, turn.Replies)
			}
		})
		// AI 關：ParseProfile 不認簡體「体重」，簡體列（含自述對照）本來就 0 寫入；繁體自述對照寫 60.
		t.Run("ai_off/"+tc.name, func(t *testing.T) {
			want := profile.Profile{}
			if tc.name == "control_self_traditional" {
				want = tc.wantOn
			}
			f := fur5Fixture(t, "")
			f.send(t, tc.text)
			if got := fur8Body(f); got != want {
				t.Errorf("AI off %q: profile = %+v, want %+v", tc.text, got, want)
			}
		})
	}
}
