package weather

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// placesRepo 官方地名 entries；依縣市 + 鄉鎮回一筆有降雨機率的預報.
type placesRepo struct{ entries []weatherstore.DistrictEntry }

func (r *placesRepo) FindByDistrict(context.Context, string) ([]weatherstore.WeatherForecast, error) {
	return nil, nil
}

func (r *placesRepo) FindByDistrictAndCity(_ context.Context, district, city string) (*weatherstore.WeatherForecast, error) {
	return &weatherstore.WeatherForecast{City: city, District: district, Elements: []weatherstore.ForecastElement{
		{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "60"},
	}}, nil
}

func (r *placesRepo) FindAllDistricts(context.Context) ([]weatherstore.DistrictEntry, error) {
	return r.entries, nil
}

func (r *placesRepo) Upsert(context.Context, *weatherstore.WeatherForecast) error { return nil }

func taipeiEntries() []weatherstore.DistrictEntry {
	return []weatherstore.DistrictEntry{
		{City: "台北市", District: "士林區"},
		{City: "台北市", District: "內湖區"},
		{City: "台北市", District: "中正區"},
		{City: "台北市", District: "大安區"},
		{City: "台中市", District: "大安區"},
		{City: "台灣", District: "臺北市"},
	}
}

// [F1215-62] 問答背景：問題提到的地點各自帶天氣；沒提到地點回空（F1215-70：問答也不帶上次查詢的地點）.
func TestForQuestionUsesPlacesInQuestion(t *testing.T) {
	u := NewUserLocations(nil, NewLookup(&placesRepo{entries: taipeiEntries()}, nil, 60))
	ctx := context.Background()
	got := u.ForQuestion(ctx, "士林內湖得天氣如何")
	for _, want := range []string{"這次問到的地點", "台北市士林區", "台北市內湖區", "降雨機率 60"} {
		if !strings.Contains(got, want) {
			t.Errorf("ForQuestion missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "中正區") {
		t.Errorf("a place the user did not ask about leaked in: %s", got)
	}
	if got := u.ForQuestion(ctx, "今天要帶傘嗎"); got != "" {
		t.Errorf("no place in the question must return empty, got %s", got)
	}
	// 大安只在台北有、也在台中有；與士林同問 → 只留共同縣市台北.
	if got := u.ForQuestion(ctx, "士林跟大安會下雨嗎"); strings.Contains(got, "台中市") || !strings.Contains(got, "台北市大安區") {
		t.Errorf("common city must win: %s", got)
	}
}

// [F1215-63] 沒有天氣字眼的問題不算問到地點的天氣：成功、永和、大同、清水是同形字（reviewer s1215b R3-01）.
func TestForQuestionNeedsWeatherWord(t *testing.T) {
	entries := append(
		taipeiEntries(),
		weatherstore.DistrictEntry{City: "台東縣", District: "成功鎮"},
		weatherstore.DistrictEntry{City: "新北市", District: "永和區"},
		weatherstore.DistrictEntry{City: "台北市", District: "大同區"},
		weatherstore.DistrictEntry{City: "台中市", District: "清水區"},
	)
	u := NewUserLocations(nil, NewLookup(&placesRepo{entries: entries}, nil, 60))
	ctx := context.Background()
	for _, q := range []string{"我要怎麼成功減重", "永和豆漿熱量", "大同電鍋煮飯要加多少水", "清水煮蛋熱量", "士林夜市有什麼好吃的"} {
		if got := u.ForQuestion(ctx, q); got != "" {
			t.Errorf("%q has no weather word, must not carry a place forecast: %s", q, got)
		}
	}
	for q, want := range map[string]string{
		"士林明天會下雨嗎": "台北市士林區", "永和天氣如何": "新北市永和區", "成功鎮現在幾度": "台東縣成功鎮",
		// spec-verifier s1215b r3fix 第 5 條：不含「天氣」兩字的常見問法也算問天氣.
		"士林會冷嗎": "台北市士林區", "內湖要帶傘嗎": "台北市內湖區", "士林颱風影響大嗎": "台北市士林區",
		"士林氣象": "台北市士林區", "士林預報": "台北市士林區", "士林濕度": "台北市士林區",
	} {
		if got := u.ForQuestion(ctx, q); !strings.Contains(got, want) {
			t.Errorf("%q asks the weather of %s: %s", q, want, got)
		}
	}
	for _, q := range []string{"士林夜市很熱門嗎", "內湖哪裡有冷凍水餃"} {
		if got := u.ForQuestion(ctx, q); got != "" {
			t.Errorf("%q is not a weather question: %s", q, got)
		}
	}
}

// [F1215-64] 地名與查天氣用語同字同長時地名勝：用語表裡就算混進一個地名，句中的地名也不會被當成用語吃掉.
func TestScanPrefersPlaceOverSameFiller(t *testing.T) {
	tokens, only := scanWith("士林天氣", taipeiEntries(), []string{"士林", "天氣"})
	if !only || len(tokens) != 1 || tokens[0].Name != "士林" {
		t.Errorf("tokens = %+v only = %v, want the place 士林 kept", tokens, only)
	}
}

// [F1215-62] 上次查詢的地點那一行要寫明「不一定是這次問的地點」：問答以前把它當成唯一的天氣資料.
func TestForUserSaysItIsTheLastQueriedPlace(t *testing.T) {
	ctx := context.Background()
	u := NewUserLocations(nil, locationLookup())
	u.Remember(ctx, "U1", "台北市", "信義區")
	if got := u.ForUser(ctx, "U1"); !strings.Contains(got, "上次查詢的地點") || !strings.Contains(got, "不一定是這次問的地點") {
		t.Errorf("ForUser must label the remembered place as last queried: %s", got)
	}
}

// [F1215-66] 「上一輪是查天氣」標記：取一次就沒了（只代表緊接在前的那一輪）；刪除資料一併刪.
func TestWeatherTurnIsTakenOnce(t *testing.T) {
	ctx := context.Background()
	u := NewUserLocations(nil, locationLookup())
	if u.TakeWeatherTurn(ctx, "U1") {
		t.Fatal("no weather reply yet, no mark")
	}
	u.MarkWeatherTurn(ctx, "U1")
	if !u.TakeWeatherTurn(ctx, "U1") {
		t.Fatal("marked after a weather reply, the next message must see it")
	}
	if u.TakeWeatherTurn(ctx, "U1") {
		t.Fatal("taken once, the message after that must not see it")
	}
	u.MarkWeatherTurn(ctx, "U1")
	if err := u.Forget(ctx, "U1"); err != nil {
		t.Fatal(err)
	}
	if u.TakeWeatherTurn(ctx, "U1") {
		t.Fatal("forget must drop the mark")
	}
	var nilU *UserLocations
	nilU.MarkWeatherTurn(ctx, "U1")
	if nilU.TakeWeatherTurn(ctx, "U1") {
		t.Fatal("nil locations never marks")
	}
}

// [F1215-66] 只換地點的追問：整句只由地名、分隔字與追問字組成才算.
func TestFollowUpPlaces(t *testing.T) {
	entries := taipeiEntries()
	for text, want := range map[string]int{"那士林呢": 1, "士林呢": 1, "內湖的呢": 1, "那士林跟內湖呢": 2, "那邊士林咧？": 1, "那士林明天呢": 1, "內湖明日呢": 1} {
		if got := FollowUpPlaces(text, entries); len(got) != want {
			t.Errorf("%q: places = %+v, want %d", text, got, want)
		}
	}
	for _, text := range []string{"那士林夜市呢", "士林好玩嗎", "那呢", "我要怎麼成功減重"} {
		if got := FollowUpPlaces(text, entries); got != nil {
			t.Errorf("%q is not a place-only follow-up: %+v", text, got)
		}
	}
}

// [F1215-68] 要附「查天氣」按鈕的地點：有天氣字眼，或整句只由地名與追問字組成且是問句（F1215-76）；同形字句與聊吃的不附.
func TestButtonPlaces(t *testing.T) {
	entries := append(
		taipeiEntries(),
		weatherstore.DistrictEntry{City: "台東縣", District: "成功鎮"},
		weatherstore.DistrictEntry{City: "台北市", District: "中山區"},
		weatherstore.DistrictEntry{City: "基隆市", District: "中山區"},
	)
	labels := func(es []weatherstore.DistrictEntry) []string {
		var out []string
		for _, e := range es {
			out = append(out, PlaceLabel(e))
		}
		return out
	}
	for text, want := range map[string]string{
		"我在內湖 體溫幾度算發燒": "台北市內湖區", "那士林呢": "台北市士林區", "請問內湖呢": "台北市內湖區", "台北天氣": "臺北市",
		"明天士林呢": "台北市士林區", "士林?": "台北市士林區", "內湖咧": "台北市內湖區",
	} {
		if got := labels(ButtonPlaces(text, entries)); !slices.Contains(got, want) {
			t.Errorf("%q: buttons = %v, want %s", text, got, want)
		}
	}
	if got := labels(ButtonPlaces("中山天氣", entries)); len(got) != 2 {
		t.Errorf("same-name townships each get a button: %v", got)
	}
	// [F1215-71] 沒有天氣字眼、由常見動詞加同形地名組成的句子不附（s1215c reviewer R1-01 的探針句）.
	entries = append(
		entries,
		weatherstore.DistrictEntry{City: "台中市", District: "清水區"},
		weatherstore.DistrictEntry{City: "台中市", District: "和平區"},
		weatherstore.DistrictEntry{City: "台北市", District: "大同區"},
	)
	// 問句版（有呢）也不附：F1215-76 的問句門檻擋不到它們，守的是 buttonNoWeatherWords 本身.
	for _, text := range []string{
		"我要怎麼成功減重", "士林夜市好吃嗎", "今天吃什麼", "我想成功", "我要清水", "我想看大同", "一下和平", "我要成功 好嗎", "查一下清水",
		"我想成功呢", "我要清水呢", "查一下清水呢", "我想看大同呢",
	} {
		if got := ButtonPlaces(text, entries); got != nil {
			t.Errorf("%q must not offer a weather button: %v", text, labels(got))
		}
	}
	// [F1215-76] 沒有天氣字眼又不是問句（沒有呢、咧、？）不附（決策 d740c7e9，s1215c reviewer R2-02 的探針句）：
	// 那、明天、請問加同形地名不是在問那個地點；代價是「請問內湖」「明天士林」也不附.
	for _, text := range []string{"明天成功", "明天清水", "明天大同", "請問成功", "請問清水", "那成功", "那清水", "請問內湖", "明天士林", "士林明天"} {
		if got := ButtonPlaces(text, entries); got != nil {
			t.Errorf("%q is not a question; must not offer a weather button: %v", text, labels(got))
		}
	}
	if got := ButtonPlaces("士林 內湖 大安 中正 天氣", entries); len(got) > maxButtonPlaces {
		t.Errorf("at most %d buttons, got %d", maxButtonPlaces, len(got))
	}
}

// [F1215-75] 「那明天呢」這類只換時間的追問：沒有地名、只由追問字、明天與查天氣用語組成，且一定有「明天」.
func TestTomorrowFollowUp(t *testing.T) {
	followUps := []string{
		"那明天呢", "明天呢", "那明天", "明天咧", "那明天的呢", "明日呢", "那明天會下雨嗎", "明天要帶傘嗎", "明天天氣如何", "明天？",
		"明天早上會下雨嗎", "明天下午會下雨嗎", "明早會下雨嗎", "那明早呢",
	}
	for _, text := range followUps {
		if !TomorrowFollowUp(text) {
			t.Errorf("%q must be a tomorrow follow-up", text)
		}
	}
	// 整句有明天以外的日子（今天、後天、週末…）不是只問明天：「明天後天會下雨嗎」只回明天卡等於丟掉後天.
	others := []string{
		"那呢", "那今天呢", "那士林明天呢", "明天吃什麼", "明天要去跑步", "明天見", "我明天會很忙", "",
		"明天後天會下雨嗎", "那今天明天呢", "明天週末呢", "後天明天呢", "現在跟明天呢", "明天今晚會冷嗎", "這週明天呢", "明晚會下雨嗎", "明天晚上會下雨嗎", "那明天晚上呢",
	}
	for _, text := range others {
		if TomorrowFollowUp(text) {
			t.Errorf("%q must not be a tomorrow follow-up", text)
		}
	}
	// [F1215-78] 明天類字出現兩次是後天（s1215c security-engineer R2-02），不是只問明天.
	for _, text := range []string{"明天的明天呢", "明日的明日呢", "那明天的明天會下雨嗎", "明天的明日呢"} {
		if TomorrowFollowUp(text) {
			t.Errorf("%q is the day after tomorrow, not a tomorrow follow-up", text)
		}
	}
}

// [F1215-78] 明天類字（明天、明日、明早）的出現次數：恰好一次才是在問明天.
func TestTomorrowMentions(t *testing.T) {
	for text, want := range map[string]int{
		"那明天呢": 1, "明日呢": 1, "那明早呢": 1, "那士林明天呢": 1, "明天的明天呢": 2, "明日的明日呢": 2, "明天明早": 2, "那今天呢": 0, "": 0,
	} {
		if got := TomorrowMentions(text); got != want {
			t.Errorf("TomorrowMentions(%q) = %d, want %d", text, got, want)
		}
	}
}

// tomorrowPlacesRepo 同 placesRepo，另外帶明天的時段.
type tomorrowPlacesRepo struct{ placesRepo }

func (r *tomorrowPlacesRepo) FindByDistrictAndCity(ctx context.Context, district, city string) (*weatherstore.WeatherForecast, error) {
	f, _ := r.placesRepo.FindByDistrictAndCity(ctx, district, city)
	f.NextDays = []weatherstore.ForecastElement{popAt("2024-01-16", "70")}
	return f, nil
}

// [F1215-75] 問答背景的地點天氣有明天的時段就接「（明天：…）」：「士林明天會下雨嗎」答得出明天.
func TestForQuestionIncludesTomorrow(t *testing.T) {
	ctx := context.Background()
	setDisplayNow(t, time.Date(2024, 1, 15, 21, 0, 0, 0, time.FixedZone("CST", 8*3600)))
	u := NewUserLocations(nil, NewLookup(&tomorrowPlacesRepo{placesRepo{entries: taipeiEntries()}}, nil, 60))
	got := u.ForQuestion(ctx, "士林明天會下雨嗎")
	if !strings.Contains(got, "台北市士林區：12小時降雨機率 60%（明天：12小時降雨機率 70%）") {
		t.Errorf("ForQuestion must carry tomorrow: %s", got)
	}
	plain := NewUserLocations(nil, NewLookup(&placesRepo{entries: taipeiEntries()}, nil, 60))
	if got := plain.ForQuestion(ctx, "士林明天會下雨嗎"); strings.Contains(got, "明天") {
		t.Errorf("no tomorrow data, no tomorrow part: %s", got)
	}
	setDisplayNow(t, time.Date(2024, 1, 16, 0, 30, 0, 0, time.FixedZone("CST", 8*3600)))
	if got := u.ForQuestion(ctx, "士林明天會下雨嗎"); strings.Contains(got, "明天") {
		t.Errorf("after midnight the stored 01-16 period is today, not tomorrow: %s", got)
	}
}
