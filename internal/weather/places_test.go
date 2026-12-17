package weather

import (
	"context"
	"strings"
	"testing"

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

// [F1215-62] 問答背景：問題提到的地點各自帶天氣；沒提到地點回空（呼叫端改帶上次查詢的地點）.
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

// [F1215-62] 上次查詢的地點那一行要寫明「不一定是這次問的地點」：問答以前把它當成唯一的天氣資料.
func TestForUserSaysItIsTheLastQueriedPlace(t *testing.T) {
	ctx := context.Background()
	u := NewUserLocations(nil, locationLookup())
	u.Remember(ctx, "U1", "台北市", "信義區")
	if got := u.ForUser(ctx, "U1"); !strings.Contains(got, "上次查詢的地點") || !strings.Contains(got, "不一定是這次問的地點") {
		t.Errorf("ForUser must label the remembered place as last queried: %s", got)
	}
}
