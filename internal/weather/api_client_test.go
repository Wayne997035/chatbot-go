package weather

import (
	"bytes"
	"chatbot-go/internal/models"
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/platform/cwa"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

var errUnexpectedFakeWeatherRepoCall = errors.New("unexpected fake weather repo call")

func TestExtractValue(t *testing.T) {
	tests := []struct {
		name string
		abbr string
		evs  []models.CWAElementValue
		want string
	}{
		{
			name: "temperature",
			abbr: "T",
			evs:  []models.CWAElementValue{{Temperature: "28"}},
			want: "28",
		},
		{
			name: "humidity",
			abbr: "RH",
			evs:  []models.CWAElementValue{{RelativeHumidity: "65"}},
			want: "65",
		},
		{
			name: "wind direction",
			abbr: "WD",
			evs:  []models.CWAElementValue{{WindDirection: "東北風"}},
			want: "東北風",
		},
		{
			name: "precipitation",
			abbr: "PoP12h",
			evs:  []models.CWAElementValue{{ProbabilityOfPrecipitation: "30"}},
			want: "30",
		},
		{
			name: "weather",
			abbr: "Wx",
			evs:  []models.CWAElementValue{{Weather: "晴"}},
			want: "晴",
		},
		{
			name: "empty slice",
			abbr: "T",
			evs:  nil,
			want: "",
		},
		{
			name: "unknown abbreviation",
			abbr: "UNKNOWN",
			evs:  []models.CWAElementValue{{Temperature: "28"}},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractValue(tt.abbr, tt.evs)
			if got != tt.want {
				t.Errorf("extractValue(%q) = %q, want %q", tt.abbr, got, tt.want)
			}
		})
	}
}

func TestParseTimeSafe(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantZero bool
	}{
		{"valid RFC3339", "2024-01-15T12:00:00+08:00", false},
		{"valid alt format", "2024-01-15T12:00:00+08:00", false},
		{"empty string", "", true},
		{"invalid format", "not-a-time", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parseTimeSafe(tt.input)
			if tt.wantZero && !result.IsZero() {
				t.Error("expected zero time")
			}
			if !tt.wantZero && result.IsZero() {
				t.Error("expected non-zero time")
			}
		})
	}
}

func TestFindClosestTime(t *testing.T) {
	now := time.Date(2024, 1, 15, 13, 0, 0, 0, time.FixedZone("CST", 8*3600))

	times := []models.CWATime{
		{StartTime: "2024-01-15T06:00:00+08:00"},
		{StartTime: "2024-01-15T12:00:00+08:00"},
		{StartTime: "2024-01-15T18:00:00+08:00"},
	}

	closest := findClosestTime(times, now)
	if closest == nil {
		t.Fatal("expected non-nil")
	}

	if closest.StartTime != "2024-01-15T12:00:00+08:00" {
		t.Errorf("got %s, want 12:00", closest.StartTime)
	}
}

// 下午 1 點要顯示「06:00–18:00」這段，不能因為 18:00 開始的那段比較近就顯示今晚的預報.
func TestFindClosestTimePrefersThePeriodContainingNow(t *testing.T) {
	now := time.Date(2024, 1, 15, 13, 0, 0, 0, time.FixedZone("CST", 8*3600))
	times := []models.CWATime{
		{StartTime: "2024-01-15T06:00:00+08:00", EndTime: "2024-01-15T18:00:00+08:00"},
		{StartTime: "2024-01-15T18:00:00+08:00", EndTime: "2024-01-16T06:00:00+08:00"},
	}
	if got := findClosestTime(times, now); got == nil || got.StartTime != "2024-01-15T06:00:00+08:00" {
		t.Errorf("got %+v, want the 06:00–18:00 period", got)
	}
	late := time.Date(2024, 1, 15, 23, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if got := findClosestTime(times, late); got == nil || got.StartTime != "2024-01-15T18:00:00+08:00" {
		t.Errorf("at 23:00 got %+v, want the 18:00–06:00 period", got)
	}
}

func TestUVIndexIsReadFromItsOwnField(t *testing.T) {
	elements := extractElements([]models.CWAWeatherElement{{
		ElementName: "紫外線指數",
		Time: []models.CWATime{{
			StartTime: "2024-01-15T06:00:00+08:00", EndTime: "2024-01-15T18:00:00+08:00",
			ElementValue: []models.CWAElementValue{{UVIndex: "7", ComfortIndex: "20"}},
		}},
	}}, time.Date(2024, 1, 15, 13, 0, 0, 0, time.FixedZone("CST", 8*3600)))
	if len(elements) != 1 || elements[0].ElementName != "UVI" || elements[0].Value != "7" {
		t.Errorf("elements = %+v", elements)
	}
}

func TestFindClosestTime_Empty(t *testing.T) {
	result := findClosestTime(nil, time.Now())
	if result != nil {
		t.Error("expected nil for empty input")
	}
}

func TestFetchAndStoreSendsAuthKeyInHeader(t *testing.T) {
	const authKey = "test-cwa-auth-key"

	repo := &fakeWeatherRepo{}
	responseBody, err := json.Marshal(testCWAResponse())
	if err != nil {
		t.Fatalf("marshal test response: %v", err)
	}

	requestCount := 0
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			requestCount++

			if got := r.Header.Get("Authorization"); got != authKey {
				t.Errorf("Authorization header = %q, want %q", got, authKey)
			}
			if got := r.URL.Query().Get("Authorization"); got != "" {
				t.Errorf("Authorization query parameter = %q, want empty", got)
			}
			if got := r.URL.Query().Get("format"); got != "JSON" {
				t.Errorf("format query parameter = %q, want JSON", got)
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(responseBody)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}
	client := testForecastClient("https://weather.example.test/api", authKey, httpClient)

	if _, err := FetchAndStore(context.Background(), client, 0, repo); err != nil {
		t.Fatalf("FetchAndStore() error = %v", err)
	}

	// 45 → 23：不再抓 4k+1 的 3 天資料集（F30-50）.
	if requestCount != 23 {
		t.Fatalf("request count = %d, want 23", requestCount)
	}
	if len(repo.forecasts) != 23 {
		t.Fatalf("stored forecast count = %d, want 23", len(repo.forecasts))
	}
}

// [F1215-75] 同步把明天、後天中午所在的時段存進每筆預報的 NextDays（s1215c reviewer R2-01）：
// 接線斷掉時「那明天呢」會靜默退成「明天的預報還在更新」，這支要叫. 時鐘固定在台灣 01-15 13:00.
func TestFetchAndStoreStoresNextDays(t *testing.T) {
	oldNow := forecastNow
	forecastNow = func() time.Time { return time.Date(2024, 1, 15, 13, 0, 0, 0, time.FixedZone("CST", 8*3600)) }
	t.Cleanup(func() { forecastNow = oldNow })
	pop := func(day, v string) models.CWATime {
		return models.CWATime{
			StartTime: day + "T06:00:00+08:00", EndTime: day + "T18:00:00+08:00",
			ElementValue: []models.CWAElementValue{{ProbabilityOfPrecipitation: v}},
		}
	}
	resp := models.CWAResponse{Success: "true", Records: models.CWARecords{Locations: []models.CWALocations{{
		LocationsName: "臺北市",
		Location: []models.CWALocation{{LocationName: "內湖區", WeatherElement: []models.CWAWeatherElement{{
			ElementName: "12小時降雨機率",
			Time:        []models.CWATime{pop("2024-01-15", "10"), pop("2024-01-16", "30"), pop("2024-01-17", "50")},
		}}}},
	}}}}
	body, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})}
	repo := &fakeWeatherRepo{}
	if _, err := FetchAndStore(context.Background(), testForecastClient("https://cwa.example", "k", httpClient), 0, repo); err != nil {
		t.Fatalf("FetchAndStore() error = %v", err)
	}
	if len(repo.forecasts) == 0 {
		t.Fatal("nothing stored")
	}
	for _, f := range repo.forecasts {
		if len(f.Elements) != 1 || f.Elements[0].Value != "10" {
			t.Errorf("%s%s: today = %+v, want the 01-15 period (10)", f.City, f.District, f.Elements)
		}
		var got []string
		for _, el := range f.NextDays {
			got = append(got, el.StartTime+"="+el.Value)
		}
		if want := "2024-01-16T06:00:00+08:00=30,2024-01-17T06:00:00+08:00=50"; strings.Join(got, ",") != want {
			t.Errorf("%s%s: NextDays = %v, want %s", f.City, f.District, got, want)
		}
	}
}

type fakeWeatherRepo struct {
	forecasts []*weatherstore.WeatherForecast
}

func (r *fakeWeatherRepo) FindByDistrict(context.Context, string) ([]weatherstore.WeatherForecast, error) {
	return nil, errUnexpectedFakeWeatherRepoCall
}

func (r *fakeWeatherRepo) FindByDistrictAndCity(context.Context, string, string) (*weatherstore.WeatherForecast, error) {
	return nil, errUnexpectedFakeWeatherRepoCall
}

func (r *fakeWeatherRepo) FindAllDistricts(context.Context) ([]weatherstore.DistrictEntry, error) {
	return nil, errUnexpectedFakeWeatherRepoCall
}

func (r *fakeWeatherRepo) Upsert(_ context.Context, forecast *weatherstore.WeatherForecast) error {
	r.forecasts = append(r.forecasts, forecast)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func testCWAResponse() models.CWAResponse {
	now := time.Now().Format(time.RFC3339)

	return models.CWAResponse{
		Success: "true",
		Records: models.CWARecords{
			Locations: []models.CWALocations{
				{
					LocationsName: "臺北市",
					Location: []models.CWALocation{
						{
							LocationName: "中正區",
							WeatherElement: []models.CWAWeatherElement{
								{
									ElementName: "平均溫度",
									Time: []models.CWATime{
										{
											StartTime: now,
											ElementValue: []models.CWAElementValue{
												{Temperature: "28"},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

// 授權碼錯誤（全部 401）時要回傳錯誤；以前會回傳成功、log 寫「同步完成」.
func TestFetchAndStoreFailsWhenEveryDatasetFails(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header), Request: r}, nil
	})}

	_, err := FetchAndStore(context.Background(), testForecastClient("https://cwa.example", "bad-key", httpClient), 0, &fakeWeatherRepo{})
	if err == nil || !strings.Contains(err.Error(), "all 23 weather datasets failed") {
		t.Errorf("err = %v", err)
	}
}

// testForecastClient 以假的 http client 建預報用客戶端（記憶體記帳、預設設定）.
func testForecastClient(baseURL, authKey string, httpClient *http.Client) *cwa.Client {
	settings := (&config.Config{}).CWASettings()
	return cwa.NewClient(cwa.ClientOptions{
		BaseURL: baseURL, AuthKey: authKey, HTTPClient: httpClient, AttemptTimeout: cwa.ForecastAttemptTimeout,
	}, cwa.NewLedger(nil, &settings, nil, time.Now), &settings)
}

// [F1215-75] 同步存明天、後天各一段「涵蓋台灣時間中午」的時段（帶 StartTime 給顯示端挑日期）；
// 資料沒有那天時寧可空著，NEVER 退回別天的時段.
func TestExtractNextDaysTakesTheNoonPeriods(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	pop := func(start, end, v string) models.CWATime {
		return models.CWATime{StartTime: start, EndTime: end, ElementValue: []models.CWAElementValue{{ProbabilityOfPrecipitation: v}}}
	}
	els := []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{
		pop("2024-01-15T06:00:00+08:00", "2024-01-15T18:00:00+08:00", "10"),
		pop("2024-01-15T18:00:00+08:00", "2024-01-16T06:00:00+08:00", "20"),
		pop("2024-01-16T06:00:00+08:00", "2024-01-16T18:00:00+08:00", "30"),
		pop("2024-01-16T18:00:00+08:00", "2024-01-17T06:00:00+08:00", "40"),
		pop("2024-01-17T06:00:00+08:00", "2024-01-17T18:00:00+08:00", "50"),
	}}}
	values := func(got []weatherstore.ForecastElement) string {
		var parts []string
		for _, el := range got {
			parts = append(parts, el.ElementName+"@"+el.StartTime+"="+el.Value)
		}
		return strings.Join(parts, ",")
	}
	want := "PoP12h@2024-01-16T06:00:00+08:00=30,PoP12h@2024-01-17T06:00:00+08:00=50"
	for _, now := range []time.Time{
		time.Date(2024, 1, 15, 13, 0, 0, 0, cst),
		time.Date(2024, 1, 15, 23, 40, 0, 0, cst),
		time.Date(2024, 1, 14, 16, 0, 0, 0, time.UTC), // 台灣 01-15 00:00（UTC 還是 01-14）：要換成台灣日期
	} {
		if got := values(extractNextDays(els, nextDaysNoons(now, cst))); got != want {
			t.Errorf("now %v: next days = %s, want %s", now, got, want)
		}
	}
	// 過了午夜（台灣 01-16 00:30）→ 明天 01-17 有、後天 01-18 沒有資料 → 只有一段，不拿別天頂替.
	if got := values(extractNextDays(els, nextDaysNoons(time.Date(2024, 1, 16, 0, 30, 0, 0, cst), cst))); got != "PoP12h@2024-01-17T06:00:00+08:00=50" {
		t.Errorf("after midnight: next days = %s", got)
	}
	// 中午所在時段沒有值 → 那天不收.
	empty := []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{pop("2024-01-16T06:00:00+08:00", "2024-01-16T18:00:00+08:00", "")}}}
	if got := extractNextDays(empty, nextDaysNoons(time.Date(2024, 1, 15, 13, 0, 0, 0, cst), cst)); got != nil {
		t.Errorf("a period without a value is not stored, got %+v", got)
	}
}

// [F1221-02] 一週資料的最高 / 最低溫度由 extractValue 取值；失敗訊息要指名哪個縮寫.
func TestExtractValueMaxMinTemperature(t *testing.T) {
	tests := []struct {
		name string
		abbr string
		evs  []models.CWAElementValue
		want string
	}{
		{"max temperature", "MaxT", []models.CWAElementValue{{MaxTemperature: "24"}}, "24"},
		{"min temperature", "MinT", []models.CWAElementValue{{MinTemperature: "18"}}, "18"},
		{"MaxT does not read MinTemperature", "MaxT", []models.CWAElementValue{{MinTemperature: "18"}}, ""},
		{"MinT does not read MaxTemperature", "MinT", []models.CWAElementValue{{MaxTemperature: "24"}}, ""},
		{"MaxT with no values", "MaxT", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractValue(tt.abbr, tt.evs); got != tt.want {
				t.Errorf("extractValue(%s) = %q, want %q", tt.abbr, got, tt.want)
			}
		})
	}
}

// [F1221-02] 今天天氣卡（extractElements）不會多出最高 / 最低溫度：它們只在 weekElementNameMap.
// 輸入只有一個元素、時段涵蓋 now、對應欄位有值 —— 否則突變下 extractValue 回空字串、元素被跳過，斷言照綠.
func TestTodayElementsExcludeMaxMinTemperature(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	start := now.Add(-time.Hour).Format(time.RFC3339)
	end := now.Add(time.Hour).Format(time.RFC3339)
	tests := []struct {
		name string
		we   models.CWAWeatherElement
	}{
		{"max", models.CWAWeatherElement{ElementName: "最高溫度", Time: []models.CWATime{{
			StartTime: start, EndTime: end, ElementValue: []models.CWAElementValue{{MaxTemperature: "24"}},
		}}}},
		{"min", models.CWAWeatherElement{ElementName: "最低溫度", Time: []models.CWATime{{
			StartTime: start, EndTime: end, ElementValue: []models.CWAElementValue{{MinTemperature: "18"}},
		}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, el := range extractElements([]models.CWAWeatherElement{tt.we}, now) {
				if el.ElementName == "MaxT" || el.ElementName == "MinT" {
					t.Errorf("today card gained %s (%s); max/min temperature belong only in weekElementNameMap", el.ElementName, el.Description)
				}
			}
		})
	}
}

// [F1221-02] weekElementNameMap = elementNameMap 全部 + 最高 / 最低溫度.
func TestWeekElementNameMapIncludesTodayAndMaxMin(t *testing.T) {
	for k, v := range elementNameMap {
		if got, ok := weekElementNameMap[k]; !ok || got != v {
			t.Errorf("weekElementNameMap[%q] = %q (present=%v), want %q", k, got, ok, v)
		}
	}
	for k, v := range map[string]string{"最高溫度": "MaxT", "最低溫度": "MinT"} {
		if got, ok := weekElementNameMap[k]; !ok || got != v {
			t.Errorf("weekElementNameMap[%q] = %q (present=%v), want %q", k, got, ok, v)
		}
	}
	if _, ok := elementNameMap["最高溫度"]; ok {
		t.Error("elementNameMap must not contain 最高溫度 (today card shares it)")
	}
}

// [F1221-02] 走真正的 JSON 解碼路徑：tag 打錯欄位會是空.
func TestCWAElementValueDecodesMaxMinTemperature(t *testing.T) {
	var ev models.CWAElementValue
	if err := json.Unmarshal([]byte(`{"MaxTemperature":"24","MinTemperature":"18"}`), &ev); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if ev.MaxTemperature != "24" {
		t.Errorf("MaxTemperature = %q, want 24", ev.MaxTemperature)
	}
	if ev.MinTemperature != "18" {
		t.Errorf("MinTemperature = %q, want 18", ev.MinTemperature)
	}
}

// weekPeriod 一週資料的一個 12 小時時段（以 hour 當天 06:00 起算的第 n 段，EndTime = StartTime + 12 小時）.
func weekPeriod(n int, ev *models.CWAElementValue) models.CWATime {
	start := time.Date(2024, 1, 15, 6, 0, 0, 0, time.FixedZone("CST", 8*3600)).Add(time.Duration(n) * 12 * time.Hour)
	return models.CWATime{
		StartTime:    start.Format(time.RFC3339),
		EndTime:      start.Add(12 * time.Hour).Format(time.RFC3339),
		ElementValue: []models.CWAElementValue{*ev},
	}
}

// [F1221-01] extractWeek：每列輸入只改該列要測的那一個條件.
func TestExtractWeek(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2024, 1, 15, 18, 0, 0, 0, cst) // 第 0 段（06:00-18:00）EndTime 恰等於 now
	pop := func(v string) *models.CWAElementValue { return &models.CWAElementValue{ProbabilityOfPrecipitation: v} }

	many := make([]models.CWATime, 0, 20)
	for i := 1; i <= 17; i++ {
		many = append(many, weekPeriod(i, pop("10")))
	}

	tests := []struct {
		name  string
		input []models.CWAWeatherElement
		check func(t *testing.T, got []weatherstore.ForecastElement)
	}{
		{
			name:  "keeps a future period with value and EndTime",
			input: []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{weekPeriod(1, pop("30"))}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 1 {
					t.Fatalf("len = %d, want 1: %+v", len(got), got)
				}
				want := weatherstore.ForecastElement{
					ElementName: "PoP12h", Description: "12小時降雨機率", Value: "30",
					StartTime: "2024-01-15T18:00:00+08:00", EndTime: "2024-01-16T06:00:00+08:00",
				}
				if got[0] != want {
					t.Errorf("got %+v, want %+v", got[0], want)
				}
			},
		},
		{
			name: "EndTime equal to now is dropped",
			input: []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{
				weekPeriod(0, pop("10")), weekPeriod(1, pop("20")),
			}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 1 || got[0].Value != "20" {
					t.Errorf("got %+v, want only the value 20 period", got)
				}
			},
		},
		{
			name:  "EndTime before now is dropped",
			input: []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{weekPeriod(-1, pop("10"))}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 0 {
					t.Errorf("got %+v, want none", got)
				}
			},
		},
		{
			name:  "17 periods capped at 16 per element",
			input: []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: many}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 16 {
					t.Errorf("len = %d, want 16", len(got))
				}
			},
		},
		{
			name: "includes max temperature",
			input: []models.CWAWeatherElement{{ElementName: "最高溫度", Time: []models.CWATime{
				weekPeriod(1, &models.CWAElementValue{MaxTemperature: "24"}),
			}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 1 || got[0].ElementName != "MaxT" || got[0].Value != "24" {
					t.Errorf("got %+v, want one MaxT=24", got)
				}
			},
		},
		{
			name: "includes min temperature",
			input: []models.CWAWeatherElement{{ElementName: "最低溫度", Time: []models.CWATime{
				weekPeriod(1, &models.CWAElementValue{MinTemperature: "15"}),
			}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 1 || got[0].ElementName != "MinT" || got[0].Value != "15" {
					t.Errorf("got %+v, want one MinT=15", got)
				}
			},
		},
		{
			name:  "unknown element skipped",
			input: []models.CWAWeatherElement{{ElementName: "不存在的元素", Time: []models.CWATime{weekPeriod(1, pop("30"))}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 0 {
					t.Errorf("got %+v, want none", got)
				}
			},
		},
		{
			name: "empty value period skipped",
			input: []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{
				weekPeriod(1, pop("")), weekPeriod(2, pop("40")),
			}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 1 || got[0].Value != "40" {
					t.Errorf("got %+v, want only the value 40 period", got)
				}
			},
		},
		{
			name: "unparseable EndTime skipped",
			input: []models.CWAWeatherElement{{ElementName: "12小時降雨機率", Time: []models.CWATime{
				{StartTime: "2024-01-16T06:00:00+08:00", EndTime: "garbage", ElementValue: []models.CWAElementValue{*pop("30")}},
			}}},
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if len(got) != 0 {
					t.Errorf("got %+v, want none", got)
				}
			},
		},
		{
			name:  "no elements returns nil",
			input: nil,
			check: func(t *testing.T, got []weatherstore.ForecastElement) {
				if got != nil {
					t.Errorf("got %+v, want nil", got)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, extractWeek(tt.input, now))
		})
	}
}

// [F1221-01] 同步時每筆預報存 Week（走 FetchAndStore 假伺服器，含最高 / 最低溫度）.
func TestFetchAndStoreStoresWeek(t *testing.T) {
	oldNow := forecastNow
	forecastNow = func() time.Time { return time.Date(2024, 1, 15, 13, 0, 0, 0, time.FixedZone("CST", 8*3600)) }
	t.Cleanup(func() { forecastNow = oldNow })
	resp := models.CWAResponse{Success: "true", Records: models.CWARecords{Locations: []models.CWALocations{{
		LocationsName: "臺北市",
		Location: []models.CWALocation{{LocationName: "內湖區", WeatherElement: []models.CWAWeatherElement{
			{ElementName: "12小時降雨機率", Time: []models.CWATime{weekPeriod(0, &models.CWAElementValue{ProbabilityOfPrecipitation: "10"})}},
			{ElementName: "最高溫度", Time: []models.CWATime{weekPeriod(0, &models.CWAElementValue{MaxTemperature: "24"})}},
			{ElementName: "最低溫度", Time: []models.CWATime{weekPeriod(0, &models.CWAElementValue{MinTemperature: "15"})}},
		}}},
	}}}}
	body, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})}
	repo := &fakeWeatherRepo{}
	if _, err := FetchAndStore(context.Background(), testForecastClient("https://cwa.example", "k", httpClient), 0, repo); err != nil {
		t.Fatalf("FetchAndStore() error = %v", err)
	}
	if len(repo.forecasts) == 0 {
		t.Fatal("nothing stored")
	}
	for _, f := range repo.forecasts {
		var hasMax, hasMin bool
		for _, el := range f.Week {
			hasMax = hasMax || (el.ElementName == "MaxT" && el.Value == "24" && el.EndTime != "")
			hasMin = hasMin || (el.ElementName == "MinT" && el.Value == "15" && el.EndTime != "")
		}
		if len(f.Week) != 3 || !hasMax || !hasMin {
			t.Errorf("%s%s: Week = %+v, want 3 entries including MaxT=24 and MinT=15", f.City, f.District, f.Week)
		}
	}
}

// [F1221-21] 明天時段維持不帶最高 / 最低溫度（extractNextDays 仍用 elementNameMap）.
func TestNextDaysExcludeMaxMinTemperature(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	noons := nextDaysNoons(time.Date(2024, 1, 15, 13, 0, 0, 0, cst), cst)
	tests := []struct {
		name string
		el   models.CWAWeatherElement
		abbr string
	}{
		{"max temperature", models.CWAWeatherElement{ElementName: "最高溫度", Time: []models.CWATime{
			{StartTime: "2024-01-16T06:00:00+08:00", EndTime: "2024-01-16T18:00:00+08:00", ElementValue: []models.CWAElementValue{{MaxTemperature: "24"}}},
		}}, "MaxT"},
		{"min temperature", models.CWAWeatherElement{ElementName: "最低溫度", Time: []models.CWATime{
			{StartTime: "2024-01-16T06:00:00+08:00", EndTime: "2024-01-16T18:00:00+08:00", ElementValue: []models.CWAElementValue{{MinTemperature: "15"}}},
		}}, "MinT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, el := range extractNextDays([]models.CWAWeatherElement{tt.el}, noons) {
				if el.ElementName == tt.abbr {
					t.Errorf("NextDays contains %s: %+v", tt.abbr, el)
				}
			}
		})
	}
}
