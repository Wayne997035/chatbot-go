package weather

import (
	"bytes"
	"chatbot-go/internal/models"
	"chatbot-go/internal/platform/cwa"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// failingUpsertRepo 前 failN 筆 Upsert 回錯，其餘成功；計數 Upsert 次數.
type failingUpsertRepo struct {
	fakeWeatherRepo
	failN int
	calls int
}

func (r *failingUpsertRepo) Upsert(ctx context.Context, f *weatherstore.WeatherForecast) error {
	r.calls++
	if r.calls <= r.failN {
		return errors.New("injected upsert failure")
	}
	return r.fakeWeatherRepo.Upsert(ctx, f)
}

// [F37-08] 一個批次（一次 fetchAndProcess）恰好一行 INFO「forecast batch written」，total/ok/failed 正確，沒有逐筆 INFO.
func TestFetchAndProcessLogsOneBatchLine(t *testing.T) {
	const n = 5
	resp := testCWAResponse()
	base := resp.Records.Locations[0].Location[0]
	resp.Records.Locations[0].Location = nil
	for i := 0; i < n; i++ {
		loc := base
		loc.LocationName = "區" + string(rune('甲'+i))
		resp.Records.Locations[0].Location = append(resp.Records.Locations[0].Location, loc)
	}
	body, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})}
	client := testForecastClient("https://weather.example.test/api", "k", httpClient)

	tests := []struct {
		name     string
		failN    int
		wantOK   float64
		wantFail float64
	}{
		{"all ok", 0, n, 0},
		{"two fail", 2, n - 2, 2},
		{"all fail", n, 0, n},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			repo := &failingUpsertRepo{failN: tc.failN}
			spec := cwa.CallSpec{Stream: cwa.StreamForecast, Dataset: "F-D0047-TEST"}
			if err := fetchAndProcess(context.Background(), client, spec, time.UTC, repo); err != nil {
				t.Fatalf("fetchAndProcess: %v", err)
			}
			if repo.calls != n {
				t.Fatalf("Upsert calls = %d, want %d", repo.calls, n)
			}

			var batch, infos int
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var m map[string]any
				if err := json.Unmarshal([]byte(line), &m); err != nil {
					t.Fatalf("bad log line %q: %v", line, err)
				}
				if m["level"] == "INFO" {
					infos++
				}
				if m["msg"] != "forecast batch written" {
					continue
				}
				batch++
				if m["level"] != "INFO" || m["total"] != float64(n) || m["ok"] != tc.wantOK || m["failed"] != tc.wantFail {
					t.Errorf("batch line = %v, want INFO total=%d ok=%v failed=%v", m, n, tc.wantOK, tc.wantFail)
				}
			}
			if batch != 1 {
				t.Errorf("batch lines = %d, want exactly 1", batch)
			}
			if infos != 1 {
				t.Errorf("INFO lines = %d, want 1 (no per-row INFO)", infos)
			}
		})
	}
}

// [F1221-17] 批次行帶 week_minmax_missing = Week 沒有 MaxT 或沒有 MinT 的地點數.
func TestFetchAndProcessLogsWeekMinMaxMissing(t *testing.T) {
	oldNow := forecastNow
	forecastNow = func() time.Time { return time.Date(2024, 1, 15, 13, 0, 0, 0, time.FixedZone("CST", 8*3600)) }
	t.Cleanup(func() { forecastNow = oldNow })

	pop := models.CWAWeatherElement{ElementName: "12小時降雨機率", Time: []models.CWATime{
		weekPeriod(0, &models.CWAElementValue{ProbabilityOfPrecipitation: "10"}),
	}}
	maxT := models.CWAWeatherElement{ElementName: "最高溫度", Time: []models.CWATime{
		weekPeriod(0, &models.CWAElementValue{MaxTemperature: "24"}),
	}}
	minT := models.CWAWeatherElement{ElementName: "最低溫度", Time: []models.CWATime{
		weekPeriod(0, &models.CWAElementValue{MinTemperature: "15"}),
	}}
	resp := models.CWAResponse{Success: "true", Records: models.CWARecords{Locations: []models.CWALocations{{
		LocationsName: "臺北市",
		Location: []models.CWALocation{
			{LocationName: "甲區", WeatherElement: []models.CWAWeatherElement{pop, maxT, minT}},
			{LocationName: "乙區", WeatherElement: []models.CWAWeatherElement{pop, maxT}},
			{LocationName: "丙區", WeatherElement: []models.CWAWeatherElement{pop, minT}},
			{LocationName: "丁區", WeatherElement: []models.CWAWeatherElement{pop}},
		},
	}}}}
	body, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})}

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	spec := cwa.CallSpec{Stream: cwa.StreamForecast, Dataset: "F-D0047-TEST"}
	client := testForecastClient("https://weather.example.test/api", "k", httpClient)
	if err := fetchAndProcess(context.Background(), client, spec, time.UTC, &fakeWeatherRepo{}); err != nil {
		t.Fatalf("fetchAndProcess: %v", err)
	}

	var found bool
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		if m["msg"] != "forecast batch written" {
			continue
		}
		found = true
		if m["total"] != float64(4) || m["week_minmax_missing"] != float64(3) {
			t.Errorf("batch line = %v, want total=4 week_minmax_missing=3", m)
		}
	}
	if !found {
		t.Fatal("no forecast batch written line")
	}
}
