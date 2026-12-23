package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/region"
	weatherstore "chatbot-go/internal/storage/database/weather"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// newPlacesFixture [F1215-60][F1215-61] 官方地名照正式資料的長相：鄉鎮資料集的「台北市 + XX區」、與台北同名的基隆市中山區 / 台中市大安區、
// 全台資料集的縣市級一筆（City 台灣、District 臺北市 —— 正式資料 District 不轉「臺」）. 意圖 AI 固定回 answer；withAI=false 時意圖與問答都停用.
func newPlacesFixture(t *testing.T, answer string, withAI bool) *intentFixture {
	t.Helper()
	entries := []weatherstore.DistrictEntry{
		{City: "台北市", District: "士林區"},
		{City: "台北市", District: "內湖區"},
		{City: "台北市", District: "中山區"},
		{City: "台北市", District: "大安區"},
		{City: "台北市", District: "信義區"},
		{City: "台北市", District: "北投區"},
		{City: "台北市", District: "松山區"},
		{City: "台北市", District: "中正區"},
		{City: "基隆市", District: "中山區"},
		{City: "台中市", District: "大安區"},
		{City: "台灣", District: "臺北市"},
	}
	return newPlacesFixtureWith(t, answer, withAI, entries)
}

// newPlacesFixtureWith 同 newPlacesFixture，官方地名用 entries.
func newPlacesFixtureWith(t *testing.T, answer string, withAI bool, entries []weatherstore.DistrictEntry) *intentFixture {
	t.Helper()
	f := newIntentFixture(t, answer)
	byDistrict := make(map[string][]weatherstore.WeatherForecast)
	for _, e := range entries {
		byDistrict[e.District] = append(byDistrict[e.District], forecastOf(e.City, e.District))
	}
	repo := &namedWeatherRepo{byDistrict: byDistrict, districts: entries}
	f.h = NewWebhookHandlerWithOptions(f.api.client, nil, weather.NewLookup(repo, nil, 60), f.alert, f.conv, bareGeo(), repo)
	if withAI {
		f.h = f.h.WithAssistant(assistant.New(&assistant.Config{Completer: f.qa}), nil).WithIntent(intent.New(f.ai))
	}
	return f
}

// assertWeatherOnly 回覆是天氣（每個 want 地點都在），沒有落到問答.
func (f *intentFixture) assertWeatherOnly(t *testing.T, reply string, want ...string) {
	t.Helper()
	mustContain(t, reply, append([]string{"降雨機率"}, want...)...)
	if len(f.qa.asked) != 0 || strings.Contains(reply, assistantAnswer) {
		t.Errorf("must not fall to the assistant: asked=%d reply=%s", len(f.qa.asked), reply)
	}
	if len(f.api.replies) != 1 {
		t.Errorf("replies = %d, want 1 (one reply per event)", len(f.api.replies))
	}
}

// [F1215-60] 正式環境:「士林」「內湖」「士林區」被意圖 AI 判成 none/low、落到問答，問答只記得上次查的中正區 —— 只有官方地名的訊息不經 AI 直接回天氣.
func TestPlaceOnlyRepliesWeatherWithoutAI(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"士林", []string{"士林區"}},
		{"內湖", []string{"內湖區"}},
		{"士林區", []string{"士林區"}},
		{"臺北市士林區", []string{"士林區"}},
		{"台北士林", []string{"士林區"}},
		{"士林 內湖", []string{"士林區", "內湖區"}},
		{"士林、內湖", []string{"士林區", "內湖區"}},
		{"士林跟內湖", []string{"士林區", "內湖區"}},
		{"士林內湖", []string{"士林區", "內湖區"}},
		{"士林\n內湖", []string{"士林區", "內湖區"}},   // [F1215-65] 手機換行分隔
		{"士林\r\n內湖", []string{"士林區", "內湖區"}}, // [F1215-65]
	} {
		t.Run(tc.text, func(t *testing.T) {
			f := newPlacesFixture(t, answerJSON("none", "", "low"), true)
			f.ai.failNow = true // 只有地名的訊息 NEVER 送意圖 AI
			reply := f.say(t, tc.text)
			f.assertWeatherOnly(t, reply, tc.want...)
			if strings.Contains(reply, "中正區") {
				t.Errorf("must not answer with another district: %s", reply)
			}
		})
	}
}

// [F1215-60] AI 停用（退路）時一樣：只有地名就回天氣.
func TestPlaceOnlyWithoutAI(t *testing.T) {
	f := newPlacesFixture(t, "", false)
	mustContain(t, f.say(t, "內湖"), "內湖區", "降雨機率")
}

// [F1215-60] 同名鄉鎮在不同縣市（中山：台北、基隆）→ 照舊出候選卡讓使用者選，不猜、不落問答.
func TestPlaceOnlyAmbiguousShowsCard(t *testing.T) {
	f := newPlacesFixture(t, answerJSON("none", "", "low"), true)
	f.ai.failNow = true
	reply := f.say(t, "中山")
	mustContain(t, reply, "台北市中山區", "基隆市中山區")
	if len(f.qa.asked) != 0 {
		t.Errorf("ambiguous place must show the card, not ask the assistant: %s", reply)
	}
}

// [F1215-60] 句子不是只有地名（聊天提到地名、或根本不是地名）→ 不搶，照舊交給 AI 與問答.
func TestPlaceOnlyLeavesOtherTextToAI(t *testing.T) {
	for _, text := range []string{"我住在士林", "大雨", "真假", "士林夜市好吃嗎"} {
		t.Run(text, func(t *testing.T) {
			f := newPlacesFixture(t, answerJSON("none", "", "low"), true)
			f.assertFellThroughToAssistant(t, f.say(t, text), 1)
			if f.ai.calls == 0 {
				t.Errorf("%q must still go to the intent AI", text)
			}
		})
	}
}

// [F1215-61] 正式環境:「士林跟內湖得天氣都給我」「士林內湖得天氣如何」判成查天氣卻落到問答 —— 句中每個官方地名都回，不論 AI 抽出的地名是哪一段.
func TestWeatherQueryWithSeveralPlaces(t *testing.T) {
	for _, tc := range []struct{ text, aiPlace string }{
		{"士林跟內湖得天氣都給我", "士林"},
		{"士林跟內湖得天氣都給我", "內湖"},
		{"士林跟內湖得天氣都給我", "士林跟內湖"},
		{"士林內湖得天氣如何", "士林內湖"},
		{"士林內湖得天氣如何", ""},
		{"士林和北投的天氣", "陽明山"}, // AI 抽了不在原文的地名：退回原文的官方地名
	} {
		t.Run(tc.text+"/"+tc.aiPlace, func(t *testing.T) {
			f := newPlacesFixture(t, answerJSON("weather_query", tc.aiPlace, "high"), true)
			want := []string{"士林區", "內湖區"}
			if strings.Contains(tc.text, "北投") {
				want = []string{"士林區", "北投區"}
			}
			f.assertWeatherOnly(t, f.say(t, tc.text), want...)
		})
	}
}

// [F1215-61] AI 只抽出一個地名而原句也只有它：照舊精確 → 模糊回單一地點（不受多地名分支影響）.
func TestWeatherQuerySinglePlaceUnchanged(t *testing.T) {
	// [F1221-14] 夾具帶明天時段（降雨機率 70）：卡只講今天（30%），不含明天段與明天的 70%.
	f := newFollowUpFixturePoP(t, &promptRecorder{answer: answerJSON("weather_query", "士林", "high")}, "30", "70")
	if fc, err := f.h.weatherLookup.ByCityAndDistrict(context.Background(), "台北市", "士林區"); err != nil || fc == nil || len(fc.NextDays) == 0 {
		t.Fatalf("the fixture forecast must carry tomorrow's periods, got %+v err=%v", fc, err)
	}
	reply := f.say(t, "士林天氣如何")
	f.assertWeatherOnly(t, reply, "士林區", "30%")
	if strings.Contains(reply, "內湖區") {
		t.Errorf("only 士林 was asked: %s", reply)
	}
	if strings.Contains(reply, "明天天氣預報") || strings.Contains(reply, "70%") {
		t.Errorf("the weather card is about today only: %s", reply)
	}
}

// [F1215-61] 多個地名都只在同一縣市（大安、信義 → 台北市）時不列台中的大安；共同縣市不只一個（中山、信義：台北與基隆的中山）照舊全列.
func TestSeveralPlacesPreferCommonCity(t *testing.T) {
	f := newPlacesFixture(t, answerJSON("none", "", "low"), true)
	reply := f.say(t, "大安跟信義")
	f.assertWeatherOnly(t, reply, "台北市 大安區", "台北市 信義區")
	if strings.Contains(reply, "台中市") {
		t.Errorf("台中市大安區 must be dropped when every place is in 台北市: %s", reply)
	}
}

// [F1215-61] 一次最多回 maxPlaceForecasts 個地點，多的附一行說明.
func TestSeveralPlacesCapped(t *testing.T) {
	f := newPlacesFixture(t, answerJSON("none", "", "low"), true)
	reply := f.say(t, "士林 內湖 大安 信義 北投 松山")
	if got := strings.Count(reply, "天氣預報"); got != maxPlaceForecasts {
		t.Errorf("forecasts = %d, want %d: %s", got, maxPlaceForecasts, reply)
	}
	mustContain(t, reply, tooManyPlacesNote)
}

// allTownshipEntries 全台官方鄉鎮（internal/region 戶政清單，22 縣市）+ 全台資料集的縣市級各一筆（City 台灣、District 保留「臺」，照正式資料）.
func allTownshipEntries() []weatherstore.DistrictEntry {
	var out []weatherstore.DistrictEntry
	for _, county := range region.Counties {
		for _, town := range region.Townships(county) {
			out = append(out, weatherstore.DistrictEntry{City: county, District: town})
		}
		out = append(out, weatherstore.DistrictEntry{City: "台灣", District: strings.Replace(county, "台", "臺", 1)})
	}
	return out
}

// townshipWritings 一個鄉鎮使用者會單打的寫法：全名、去行政區字尾（至少 2 字）、縣市 + 全名、兩者都去字尾.
func townshipWritings(county, town string) []string {
	strip := func(s string) string {
		r := []rune(s)
		if strings.ContainsRune("市縣區鄉鎮", r[len(r)-1]) {
			return string(r[:len(r)-1])
		}
		return s
	}
	out := []string{town, county + town, strip(county) + strip(town)}
	if short := strip(town); short != town && utf8.RuneCountInString(short) >= 2 {
		out = append(out, short)
	}
	return out
}

// [F1215-60] 全台每一個官方鄉鎮、每一種單打寫法：都回天氣（或同名多處的候選卡），NEVER 送意圖 AI、NEVER 落到問答.
func TestEveryTownshipWritingRepliesWeather(t *testing.T) {
	entries := allTownshipEntries()
	n := 0
	for _, county := range region.Counties {
		for _, town := range region.Townships(county) {
			for _, text := range townshipWritings(county, town) {
				n++
				f := newPlacesFixtureWith(t, answerJSON("none", "", "low"), true, entries)
				f.ai.failNow = true
				reply := f.say(t, text)
				if !strings.Contains(reply, town) || len(f.qa.asked) != 0 || len(f.api.replies) != 1 {
					t.Errorf("%s(%s %s): want a weather reply or card naming %s, asked=%d replies=%d: %.200s",
						text, county, town, town, len(f.qa.asked), len(f.api.replies), reply)
				}
			}
		}
	}
	if n < 368*3 { // 22 縣市 368 鄉鎮，每個至少 3 種寫法；清單被改空時這支不能空跑過關
		t.Fatalf("only %d writings checked", n)
	}
}

// [F1215-60][F1215-61] 意圖語料庫（真實句子，T5 也用它）逐句：不是查天氣的句子，NEVER 被「只有地名」步驟搶走；
// AI 不可用時的退路（句中有天氣字眼 + 官方地名）也 NEVER 搶走非查天氣的句子.
func TestCorpusSentencesNotTakenAsPlaces(t *testing.T) {
	raw, err := os.ReadFile("../intent/testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		ID         string `json:"id"`
		Text       string `json:"text"`
		WantIntent string `json:"want_intent"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) < 100 {
		t.Fatalf("corpus rows = %d, want the full corpus", len(rows))
	}
	entries := allTownshipEntries()
	for _, r := range rows {
		if r.WantIntent == intent.WeatherQuery {
			continue
		}
		_, only := scanPlaces(r.Text, entries)
		if only {
			t.Errorf("%s %q (want %s) would be answered as a place-only weather query", r.ID, r.Text, r.WantIntent)
		}
		if len(weather.WeatherQueryPlaces(r.Text, entries)) > 0 {
			t.Errorf("%s %q (want %s) would be taken by the no-AI weather fallback", r.ID, r.Text, r.WantIntent)
		}
	}
}

// chatWithPlaces [F1215-60] 提到地名、但不是查天氣的句子（反向清單）：NEVER 被「只有地名」步驟或無 AI 退路搶走.
var chatWithPlaces = []string{
	"我住在士林", "士林夜市好吃嗎", "明天要去內湖上班", "中山站附近有什麼好吃的", "板橋到台北要多久",
	"我在台中出差", "大安森林公園人多嗎", "今天去北投泡溫泉", "信義區的房價好貴", "我老家在台東成功",
	"士林的雞排很好吃", "下班去南港展覽館", "內湖科學園區塞車", "週末去淡水看夕陽", "鹿港有什麼小吃",
	"士林區公所幾點開", "中正紀念堂怎麼去", "我朋友住三重", "去宜蘭三星買蔥", "觀音山好爬嗎",
}

// [F1215-60] 反向清單逐句：不是「只有地名」；也沒有天氣字眼，無 AI 退路不碰.
func TestChatWithPlacesNotTaken(t *testing.T) {
	entries := allTownshipEntries()
	for _, text := range chatWithPlaces {
		tokens, only := scanPlaces(text, entries)
		if only {
			t.Errorf("%q is a chat sentence but scanned as place-only (tokens %v)", text, tokens)
		}
		if weather.MentionsWeather(text) {
			t.Errorf("%q must not carry a weather word (fix the list)", text)
		}
	}
	// 經完整路由：AI 判 none/low → 交給問答，不回天氣.
	for _, text := range chatWithPlaces[:5] {
		f := newPlacesFixtureWith(t, answerJSON("none", "", "low"), true, entries)
		f.assertFellThroughToAssistant(t, f.say(t, text), 1)
	}
}

// [F1215-60][F1215-61] 隨機組句（固定種子，全台地名）性質測試：
// ①只由地名與分隔字組成 → 回天氣或候選卡、不送意圖 AI、不落問答、恰好一則；
// ②摻了閒聊字（不含任何地名）→ 不是只有地名，照舊交給 AI 與問答；
// ③AI 判成查天氣、句中有 2~5 個不同縣市唯一的鄉鎮全名 → 每個都在回覆裡.
func TestPlacesRandomized(t *testing.T) {
	entries := allTownshipEntries()
	type place struct{ county, town string }
	var towns []place
	for _, county := range region.Counties {
		for _, town := range region.Townships(county) {
			towns = append(towns, place{county, town})
		}
	}
	unique := make(map[string]int)
	for _, p := range towns {
		unique[p.town]++
	}
	seps := []string{" ", "、", "，", "跟", "和", "/", "　"}
	fillers := []string{"請問", "謝謝", "嗎", "啊", "我要", "看看", "還好", "😀", "!", "早安", "哈哈", "ok", "好喔", "然後"}
	rng := rand.New(rand.NewSource(1217))
	pick := func() place { return towns[rng.Intn(len(towns))] }
	writing := func(p place) string {
		ws := townshipWritings(p.county, p.town)
		return ws[rng.Intn(len(ws))]
	}

	for i := range 400 { // ① 只有地名
		k := 1 + rng.Intn(4)
		var b strings.Builder
		var ps []place
		for j := range k {
			if j > 0 {
				b.WriteString(seps[rng.Intn(len(seps))])
			}
			p := pick()
			ps = append(ps, p)
			b.WriteString(writing(p))
		}
		text := b.String()
		f := newPlacesFixtureWith(t, answerJSON("none", "", "low"), true, entries)
		f.ai.failNow = true
		reply := f.say(t, text)
		if len(f.qa.asked) != 0 || len(f.api.replies) != 1 || strings.Contains(reply, assistantAnswer) {
			t.Errorf("#%d %q: place-only must reply weather once without the assistant: asked=%d replies=%d %.160s",
				i, text, len(f.qa.asked), len(f.api.replies), reply)
		}
		if k == 1 && !strings.Contains(reply, ps[0].town) {
			t.Errorf("#%d %q: reply must name %s: %.160s", i, text, ps[0].town, reply)
		}
	}

	skipped := 0
	for i := range 300 { // ② 摻閒聊字
		p := pick()
		text := fillers[rng.Intn(len(fillers))] + writing(p) + fillers[rng.Intn(len(fillers))]
		if tokens, _ := scanPlaces(text, entries); len(tokens) != 1 {
			skipped++ // 閒聊字跟地名黏成別的地名：這一句不算數
			continue
		}
		f := newPlacesFixtureWith(t, answerJSON("none", "", "low"), true, entries)
		f.assertFellThroughToAssistant(t, f.say(t, text), 1)
		if f.ai.calls == 0 {
			t.Errorf("#%d %q: a chat sentence must still go to the intent AI", i, text)
		}
	}
	if skipped > 30 {
		t.Errorf("skipped %d of 300 mixed sentences; the generator no longer tests what it claims", skipped)
	}

	for i := range 200 { // ③ AI 判查天氣、多個唯一鄉鎮全名
		k := 2 + rng.Intn(4)
		seen := make(map[string]bool)
		var names []string
		for len(names) < k {
			p := pick()
			if unique[p.town] != 1 || seen[p.town] {
				continue
			}
			seen[p.town] = true
			names = append(names, p.town)
		}
		text := strings.Join(names, seps[rng.Intn(len(seps))]) + "的天氣"
		aiPlace := names[rng.Intn(len(names))]
		f := newPlacesFixtureWith(t, answerJSON("weather_query", aiPlace, "high"), true, entries)
		reply := f.say(t, text)
		for _, n := range names {
			if !strings.Contains(reply, n) {
				t.Errorf("#%d %q (AI place %s): reply must include %s: %.200s", i, text, aiPlace, n, reply)
			}
		}
		if len(f.qa.asked) != 0 || len(f.api.replies) != 1 {
			t.Errorf("#%d %q: asked=%d replies=%d", i, text, len(f.qa.asked), len(f.api.replies))
		}
	}
}

// [F1215-64] AI 不可用時的退路只接單純查天氣的句子：有天氣字眼、但還講了別的事（發燒、重訓、找吃的）→ 不回天氣，交給問答
// （security-engineer SE1215B-R3-01、testing-reality-checker TRC-S1215B-R3-03）；事故原句照回各地天氣.
func TestWeatherFallbackOnlyTakesWeatherQueries(t *testing.T) {
	entries := allTownshipEntries()
	for _, text := range []string{
		"我在內湖 體溫幾度算發燒", "外面下雨 在內湖健身房深蹲60公斤5組", "下雨天在內湖健身房臥推50公斤3組10下",
		"天氣好 下午去內湖騎腳踏車", "士林今天下雨 在家做伏地挺身", "深蹲60公斤 士林今天下雨",
		"天氣好冷 士林有什麼好吃的", "冷死了 內湖有健身房嗎 天氣", "天氣冷 午餐在士林吃了薑母鴨",
		// 整句只由地名與查天氣用語組成、但沒有天氣字眼 → 沒說要查天氣，不搶（spec-verifier s1215b r3fix r2 第 1 條）.
		"請問士林", "我想知道士林嗎", "士林呢", "我要看士林", "我想成功", "士林會不會", "請問內湖有沒有", "我要永和",
	} {
		f := newPlacesFixtureWith(t, "", false, entries)
		f.h.handleTextMessage(context.Background(), "U1", text, "tok")
		for _, r := range f.api.replies {
			if b, _ := json.Marshal(r); strings.Contains(string(b), "降雨機率") {
				t.Errorf("%q is not just a weather query, must not reply a forecast: %.160s", text, b)
			}
		}
	}
	for text, want := range map[string][]string{
		"士林內湖得天氣如何":   {"士林區", "內湖區"},
		"士林跟內湖得天氣都給我": {"士林區", "內湖區"},
		"今天士林會下雨嗎":    {"士林區"},
		"內湖明天天氣怎麼樣？":  {"內湖區"},
		"士林\n內湖的天氣預報": {"士林區", "內湖區"},
		// spec-verifier s1215b r3fix 第 3、5 條:現況回天氣的說法照收,不含「天氣」兩字的常見問法也收.
		"請問士林天氣": {"士林區"},
		"查詢士林天氣": {"士林區"},
		"士林天氣好嗎": {"士林區"},
		"士林會冷嗎":  {"士林區"},
		"內湖要帶傘嗎": {"內湖區"},
	} {
		f := newPlacesFixtureWith(t, "", false, entries)
		mustContain(t, f.say(t, text), append([]string{"降雨機率"}, want...)...)
	}
}

// [F1215-64] 查天氣用語 NEVER 吃掉官方地名：全台每個鄉鎮寫法接查天氣句，都要切出那個鄉鎮.
func TestEveryTownshipWritingSurvivesWeatherWords(t *testing.T) {
	entries := allTownshipEntries()
	for _, county := range region.Counties {
		for _, town := range region.Townships(county) {
			for _, w := range townshipWritings(county, town) {
				for _, text := range []string{w + "天氣", "今天" + w + "會下雨嗎", w + "的天氣如何"} {
					found := false
					for _, p := range weather.WeatherQueryPlaces(text, entries) {
						for _, e := range p.Entries {
							found = found || weather.NormalizePlace(e.District) == weather.NormalizePlace(town)
						}
					}
					if !found {
						t.Errorf("%q must keep %s%s as a place", text, county, town)
					}
				}
			}
		}
	}
}
