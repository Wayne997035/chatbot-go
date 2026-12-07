package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/intent"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// bareGeocoder [F38-02] 依查詢字回結果的假地名服務：記錄每一次呼叫的查詢字；err 非 nil 時一律回錯誤.
type bareGeocoder struct {
	byQuery map[string][]geocoding.GeocodeResult
	err     error
	calls   []string
	// budgets [F38-07] 每次呼叫收到的 ctx 剩多少時間；沒有 deadline 記 -1.
	budgets []time.Duration
}

func (g *bareGeocoder) Geocode(ctx context.Context, text string) ([]geocoding.GeocodeResult, error) {
	g.calls = append(g.calls, text)
	if dl, ok := ctx.Deadline(); ok {
		g.budgets = append(g.budgets, time.Until(dl))
	} else {
		g.budgets = append(g.budgets, -1)
	}
	if g.err != nil {
		return nil, g.err
	}
	return g.byQuery[text], nil
}

// 夾具照 Nominatim 真實回傳的 category：天母 place/suburb、陽明山 place/village + highway/bus_stop、日月潭 water/reservoir、幸福只有車站與站牌.
var (
	tianmuArea    = geocoding.GeocodeResult{City: "台北市", District: "士林區", DisplayName: "天母, 士林區, 台北市"}
	yangmingArea  = geocoding.GeocodeResult{City: "台北市", District: "北投區", DisplayName: "陽明山, 北投區, 台北市"}
	kinmenStop    = geocoding.GeocodeResult{City: "金門縣", District: "金湖鎮", DisplayName: "陽明山公車站, 金湖鎮, 金門縣", NeedsConfirm: true}
	riyuetanArea  = geocoding.GeocodeResult{City: "南投縣", District: "魚池鄉", DisplayName: "日月潭, 魚池鄉, 南投縣"}
	xingfuStation = geocoding.GeocodeResult{City: "台東縣", District: "關山鎮", DisplayName: "幸福車站, 關山鎮, 台東縣"}
	lukangPlace   = geocoding.GeocodeResult{City: "彰化縣", District: "鹿港鎮", DisplayName: "彰化縣鹿港鎮"}
	shilinOffice  = geocoding.GeocodeResult{City: "台北市", District: "士林區", DisplayName: "台北市士林區"}
	// [F39-18] 「北投」Lead 實測回 3 筆區域類結果(北投區、淡水區、草屯鎮),取 2 筆:2 個以上區域類選項才出卡.
	beitouArea = geocoding.GeocodeResult{City: "台北市", District: "北投區", DisplayName: "北投, 北投區, 台北市"}
	tamsuiArea = geocoding.GeocodeResult{City: "新北市", District: "淡水區", DisplayName: "北投, 淡水區, 新北市"}
)

func bareGeo() *bareGeocoder {
	return &bareGeocoder{byQuery: map[string][]geocoding.GeocodeResult{
		"天母":  {tianmuArea},
		"陽明山": {yangmingArea, kinmenStop},
		"日月潭": {riyuetanArea},
		"北投":  {beitouArea, tamsuiArea},
		"幸福":  {xingfuStation},
		"鹿港":  {lukangPlace},
		// [F38-09] 單一非區域類結果，區名「士林區」就在使用者原文裡（驗證「問 士林區公所」不被當成選了士林區）.
		"士林區公所": {shilinOffice},
		// [F38-09] 多筆非區域類結果（Lead 實測「辦公室」回 4 筆建築，取 2 筆）：沒有區域景點類時卡上要列全部.
		"辦公室": {
			{City: "台北市", District: "信義區", DisplayName: "辦公室, 信義區, 台北市"},
			{City: "台北市", District: "北投區", DisplayName: "辦公室, 北投區, 台北市"},
		},
	}}
}

// [F1204-09] AI 問答停用時打「鹿港」：不送地名服務（決策 ca1567e6；舊斷言：送地名服務、出候選卡），落到查無地點的固定句.
func TestBarePlaceNoNotWeatherButtonWithoutAI(t *testing.T) {
	geo := bareGeo()
	f := newBareFixture(t, geo, "", false)
	reply := f.say(t, "鹿港")
	mustContain(t, reply, "找不到「鹿港」的天氣資料")
	if len(geo.calls) != 0 || strings.Contains(reply, "不是要查天氣") {
		t.Errorf("geocoder calls = %v reply = %s, want no call and no not-weather button", geo.calls, reply)
	}
}

// newBareFixture 官方地名只有「大安區」、geocoder 用 geo；withAI=false 時問答與意圖 AI 都停用.
func newBareFixture(t *testing.T, geo *bareGeocoder, intentAnswer string, withAI bool) *intentFixture {
	t.Helper()
	f := newIntentFixture(t, intentAnswer)
	repo := &namedWeatherRepo{byDistrict: map[string][]weatherstore.WeatherForecast{"大安區": {forecastOf("台北市", "大安區")}}}
	f.h = NewWebhookHandlerWithOptions(f.api.client, nil, weather.NewLookup(repo, nil, 60), f.alert, f.conv, geo, repo)
	if withAI {
		f.h = f.h.WithAssistant(assistant.New(&assistant.Config{Completer: f.qa}), nil).WithIntent(intent.New(f.ai))
	}
	return f
}

func (f *intentFixture) clarifyState(t *testing.T) *conversation.State {
	t.Helper()
	st, err := f.conv.Get(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// [F44-09][F1204-09] user:不要在回覆秀出 OpenStreetMap 來源標示 —— AI 抽出地名後地名服務直接回天氣，回覆不帶它.
// 舊斷言另含單打「天母」「北投」候選卡路徑，隨決策 ca1567e6 移除.
func TestGeocodeForecastOmitsOSMAttribution(t *testing.T) {
	t.Run("direct single result", func(t *testing.T) {
		f := newBareFixture(t, bareGeo(), answerJSON("weather_query", "日月潭", "high"), true)
		if reply := f.say(t, "日月潭天氣"); !strings.Contains(reply, "降雨機率") || strings.Contains(reply, "OpenStreetMap") {
			t.Errorf("direct geocode forecast must not carry the OSM line: %s", reply)
		}
	})
	// [F1207-05] 多筆候選出卡、使用者點選後回的天氣也不帶署名（卡片按鈕是 message 型動作，點選 = 送出按鈕文字）.
	t.Run("candidate card click", func(t *testing.T) {
		geo := &bareGeocoder{byQuery: map[string][]geocoding.GeocodeResult{"中山": {yangmingArea, tianmuArea}}}
		f := newBareFixture(t, geo, answerJSON("weather_query", "中山", "high"), true)
		mustContain(t, f.say(t, "中山天氣"), "台北市北投區", "台北市士林區")
		if reply := f.say(t, "台北市北投區"); !strings.Contains(reply, "降雨機率") || strings.Contains(reply, "OpenStreetMap") {
			t.Errorf("forecast after a candidate card click must not carry the OSM line: %s", reply)
		}
	})
}

// failingCityRepo 依城市與行政區查天氣時回錯誤(err 非 nil)或查無資料(err 為 nil),其餘照 namedWeatherRepo.
type failingCityRepo struct {
	namedWeatherRepo
	err error
}

func (r *failingCityRepo) FindByDistrictAndCity(context.Context, string, string) (*weatherstore.WeatherForecast, error) {
	return nil, r.err
}

// [F39-18][F1204-09] 地名服務唯一結果直接回天氣時(意圖路徑唯一結果；單打路徑已隨決策 ca1567e6 移除),查天氣失敗或查無資料要回對應的錯誤句,
// 不出卡、不留選地點狀態、不落到問答.
func TestGeocodeForecastLookupFailureReplies(t *testing.T) {
	for _, tc := range []struct {
		name, text, answer string
		err                error
		want               string
	}{
		{"intent place, lookup error", "日月潭天氣", answerJSON("weather_query", "日月潭", "high"), errors.New("mongo down"), "查詢天氣資料時發生錯誤"},
		{"intent place, no forecast", "日月潭天氣", answerJSON("weather_query", "日月潭", "high"), nil, "抱歉找不到該地點的天氣資料"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntentFixture(t, tc.answer)
			repo := &failingCityRepo{err: tc.err}
			f.h = NewWebhookHandlerWithOptions(f.api.client, nil, weather.NewLookup(repo, nil, 60), f.alert, f.conv, bareGeo(), repo).
				WithAssistant(assistant.New(&assistant.Config{Completer: f.qa}), nil).WithIntent(intent.New(f.ai))
			reply := f.say(t, tc.text)
			mustContain(t, reply, tc.want)
			if strings.Contains(reply, "降雨機率") || strings.Contains(reply, candidateConfirmAltText) {
				t.Errorf("a failed lookup must not show a forecast or a card: %s", reply)
			}
			if st := f.clarifyState(t); st != nil {
				t.Errorf("no clarify state expected, got %+v", st)
			}
			if len(f.qa.asked) != 0 {
				t.Errorf("QA asked %d times, want 0", len(f.qa.asked))
			}
		})
	}
}

// [F38-09][F1204-09] 「問 鹿港」（卡片「不是要查天氣」按鈕送出的字）是固定指令文法：直接問答 1 次且問題為「鹿港」，不查天氣、不叫分類器、地名服務 0 次.
func TestBarePlaceNotWeatherButtonRoutesToQA(t *testing.T) {
	geo := bareGeo()
	f := newBareFixture(t, geo, answerJSON("none", "", "high"), true)
	reply := f.say(t, "問 鹿港")
	if strings.Contains(reply, "降雨機率") {
		t.Errorf("the not-weather button must not return a forecast: %s", reply)
	}
	if len(f.qa.asked) != 1 || !strings.Contains(f.qa.asked[0], "【問題】\n鹿港") {
		t.Errorf("QA asked = %q, want exactly one with question 鹿港", f.qa.asked)
	}
	if f.ai.count() != 0 || len(geo.calls) != 0 {
		t.Errorf("classifier = %d, geocoder = %v, want 0/none", f.ai.count(), geo.calls)
	}
}

// [F38-09] 意圖路徑（「X天氣」→ handleGeocodingFallback）的多筆卡沒有「不是要查天氣」.
func TestIntentPathCandidateCardHasNoNotWeatherButton(t *testing.T) {
	geo := &bareGeocoder{byQuery: map[string][]geocoding.GeocodeResult{"中山": {yangmingArea, tianmuArea}}}
	f := newBareFixture(t, geo, answerJSON("weather_query", "中山", "high"), true)
	reply := f.say(t, "中山天氣")
	mustContain(t, reply, "台北市北投區", "台北市士林區")
	if strings.Contains(reply, "不是要查天氣") {
		t.Errorf("the intent-path card must not have the not-weather button: %s", reply)
	}
	if !slices.Equal(geo.calls, []string{"中山"}) {
		t.Errorf("geocoder calls = %v, want [中山]", geo.calls)
	}
}

// [F38-09][F1204-09] 原文含區名的「問 士林區公所」不會被當成選了士林區（不回天氣）、問答 1 次、沒有候選狀態.
func TestBarePlaceNotWeatherButtonNotEatenByDistrictNameInText(t *testing.T) {
	f := newBareFixture(t, bareGeo(), answerJSON("none", "", "high"), true)
	reply := f.say(t, "問 士林區公所")
	if strings.Contains(reply, "降雨機率") {
		t.Errorf("the not-weather button must not be read as picking 士林區: %s", reply)
	}
	if st := f.clarifyState(t); st != nil {
		t.Errorf("no state expected, got %+v", st)
	}
	if len(f.qa.asked) != 1 || !strings.Contains(f.qa.asked[0], "【問題】\n士林區公所") {
		t.Errorf("QA asked = %q, want exactly one with question 士林區公所", f.qa.asked)
	}
}

// [F38-09] AI 停用時，0 筆的詞回 F38-10 的查無句（舊 TestBarePlaceNonAreaWithoutAIRepliesNotFound 用幸福，現在幸福出卡）.
func TestBarePlaceZeroResultWithoutAIRepliesNotFound(t *testing.T) {
	f := newBareFixture(t, bareGeo(), "", false)
	mustContain(t, f.say(t, "謝謝"), "找不到「謝謝」的天氣資料，請改打所在鄉鎮區（如：大安區）或直接傳送位置")
}

// [F38-02][F1204-09] AI 停用時官方鄉鎮名「大安區」直接回天氣（本地精確比對），地名服務 0 次.
func TestBarePlaceOfficialNameSkipsGeocoder(t *testing.T) {
	geo := bareGeo()
	f := newBareFixture(t, geo, answerJSON("none", "", "high"), true)
	f.h.WithIntent(nil)
	mustContain(t, f.say(t, "大安區"), "降雨機率")
	if len(geo.calls) != 0 {
		t.Errorf("geocoder calls = %v, want none", geo.calls)
	}
}

// [F38-02] 記餐與固定指令不進單打路徑：地名服務 0 次.
func TestBarePlaceMealAndKeywordSkipGeocoder(t *testing.T) {
	geo := bareGeo()

	mf := newMealFixture(t, noodleText)
	mf.h.geocoder = geo
	mustContain(t, mf.say(t, "午餐吃了牛肉麵"), "紅燒牛肉麵")

	ff := newFitnessFixture(t)
	ff.h.geocoder = geo
	mustContain(t, ff.say(t, "今日統計"), "今日熱量收支")

	if len(geo.calls) != 0 {
		t.Errorf("geocoder calls = %v, want none", geo.calls)
	}
}

// [F38-02] 含意圖提示字的「日月潭天氣」：原文不先送地名服務，只送意圖 AI 抽出的「日月潭」一次（清單恰為 [日月潭]）.
func TestBarePlaceHintWordTextIsNotGeocodedRaw(t *testing.T) {
	geo := bareGeo()
	f := newBareFixture(t, geo, answerJSON("weather_query", "日月潭", "high"), true)
	mustContain(t, f.say(t, "日月潭天氣"), "降雨機率")
	if !slices.Equal(geo.calls, []string{"日月潭"}) {
		t.Errorf("geocoder calls = %v, want exactly [日月潭]", geo.calls)
	}
}

// [F38-03] 意圖 AI 抽出「陽明山」、唯一非公車站結果 → 直接回天氣、不出卡（行為不變）.
func TestIntentExtractedPlaceStillRepliesForecastDirectly(t *testing.T) {
	geo := &bareGeocoder{byQuery: map[string][]geocoding.GeocodeResult{"陽明山": {yangmingArea}}}
	f := newBareFixture(t, geo, answerJSON("weather_query", "陽明山", "high"), true)
	reply := f.say(t, "陽明山天氣")
	mustContain(t, reply, "降雨機率")
	if strings.Contains(reply, "請確認") {
		t.Errorf("an AI-extracted unique place must not show a card: %s", reply)
	}
	if !slices.Equal(geo.calls, []string{"陽明山"}) {
		t.Errorf("geocoder calls = %v, want [陽明山]", geo.calls)
	}
}

// [F38-11] 運動詞「健身房」不送地名服務（地名服務對它會回 1 筆非區域類結果）：geocoder 0 次.
// [F1203-38] 改寫：沒有紀錄訊號的運動詞不再回教學句，往下走問答（本 fixture 沒有問答，落到查無地點的回覆）；依據：決策 3dba7147 第 3 項.
func TestBarePlaceWorkoutWordSkipsGeocoder(t *testing.T) {
	geo := &bareGeocoder{byQuery: map[string][]geocoding.GeocodeResult{
		"健身房": {{City: "台北市", District: "大安區", DisplayName: "健身房, 大安區, 台北市"}},
	}}
	ff := newFitnessFixture(t)
	ff.h.geocoder = geo
	if reply := ff.say(t, "健身房"); strings.Contains(reply, workoutGuideMessage) {
		t.Errorf("a sport word without a record signal must not get the teaching sentence: %s", reply)
	}
	if len(geo.calls) != 0 {
		t.Errorf("geocoder calls = %v, want none for a workout word", geo.calls)
	}
}

// [F1204-09] 退路（AI 停用）不再把任何單打短句原文送地名服務（決策 ca1567e6，取代只修游/走別名的 7334212e）：
// 「游30分鐘嗎」「走1小時嗎」「我是要你分析」「天母」地名服務 0 次、落問答；官方縣市鄉鎮名仍走本地比對回天氣、地名服務也是 0 次.
func TestBareQuestionNotGeocoded(t *testing.T) {
	// 實際落點：「我是要你分析」由 stepAssistant 前的分析路由回「想分析哪一部分?」（問答 0 次），其餘落問答 1 次.
	for _, tc := range []struct {
		text, landing string
		wantQA        int
	}{
		{"游30分鐘嗎", assistantAnswer, 1},
		{"走1小時嗎", assistantAnswer, 1},
		{"我是要你分析", "想分析哪一部分", 0},
		{"天母", assistantAnswer, 1},
	} {
		t.Run(tc.text, func(t *testing.T) {
			geo := bareGeo()
			f := newBareFixture(t, geo, "", true)
			f.h.WithIntent(nil) // 分類器 nil = AI 停用，走退路
			reply := f.say(t, tc.text)
			if len(geo.calls) != 0 {
				t.Errorf("geocoder calls = %v, want none (the raw short text must not leave the process)", geo.calls)
			}
			if len(f.qa.asked) != tc.wantQA {
				t.Errorf("assistant asked %d times, want %d", len(f.qa.asked), tc.wantQA)
			}
			mustContain(t, reply, tc.landing)
			if st := f.clarifyState(t); st != nil {
				t.Errorf("no candidate card state expected, got %+v", st)
			}
		})
	}
	t.Run("official county name still answers from the local match", func(t *testing.T) {
		// 名稱出處：TestBarePlaceOfficialNameSkipsGeocoder 的「大安區」（newBareFixture 的官方地名資料）.
		geo := bareGeo()
		f := newBareFixture(t, geo, "", true)
		f.h.WithIntent(nil)
		mustContain(t, f.say(t, "大安區"), "降雨機率")
		if len(geo.calls) != 0 {
			t.Errorf("geocoder calls = %v, want none", geo.calls)
		}
		if len(f.qa.asked) != 0 {
			t.Errorf("assistant asked %d times, want 0", len(f.qa.asked))
		}
	})
}

// [F1204-09] 單打短詞（含地標、車站名、帶數字的字串、8 與 9 字）在 AI 開啟與停用兩條路徑都不送地名服務、不出候選卡、不留選地點狀態（決策 ca1567e6）.
// 取代舊的單打候選卡系列測試（卡片、單一區域直回天氣、字數上限、每日次數、逾時、純數字…）.
func TestBareWordsNeverReachGeocoder(t *testing.T) {
	words := []string{"天母", "陽明山", "日月潭", "北投", "鹿港", "幸福", "謝謝", "西門", "西門町", "台北101", "一二三四五六七八", "一二三四五六七八九", "123456"}
	for _, aiOn := range []bool{true, false} {
		name := "AI off"
		if aiOn {
			name = "AI on"
		}
		t.Run(name, func(t *testing.T) {
			geo := bareGeo()
			f := newBareFixture(t, geo, answerJSON("none", "", "high"), aiOn)
			if !aiOn {
				f.h.WithAssistant(assistant.New(&assistant.Config{Completer: f.qa}), nil)
			}
			for _, word := range words {
				reply := f.say(t, word)
				if strings.Contains(reply, candidateConfirmAltText) || strings.Contains(reply, "不是要查天氣") {
					t.Errorf("%s: no candidate card expected: %s", word, reply)
				}
				if st := f.clarifyState(t); st != nil {
					t.Errorf("%s: no clarify state expected, got %+v", word, st)
				}
			}
			if len(geo.calls) != 0 {
				t.Errorf("geocoder calls = %v, want none", geo.calls)
			}
			if len(f.qa.asked) != len(words) {
				t.Errorf("QA asked %d times, want %d (every word lands in the assistant)", len(f.qa.asked), len(words))
			}
		})
	}
}
