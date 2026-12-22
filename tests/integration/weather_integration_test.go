package integration

import (
	"chatbot-go/internal/models"
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/platform/cwa"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// getTestDB 透過 testcontainers 自動啟動 MongoDB container，
// 測試結束後自動清除並停止 container.
func getTestDB(t *testing.T) *mongo.Database {
	t.Helper()
	tm := SetupTestMongoDB(t)
	return tm.Database
}

func TestWeatherRepo_UpsertAndFind(t *testing.T) {
	db := getTestDB(t)
	repo := weatherstore.NewWeatherRepository(db)
	ctx := context.Background()

	forecast := &weatherstore.WeatherForecast{
		ID:       "test_台北市_信義區",
		City:     "台北市",
		District: "信義區",
		Elements: []weatherstore.ForecastElement{
			{ElementName: "T", Description: "平均溫度", Value: "28", StartTime: "2024-01-15T12:00:00+08:00"},
			{ElementName: "RH", Description: "平均相對濕度", Value: "65", StartTime: "2024-01-15T12:00:00+08:00"},
		},
		CreateTime: "2024-01-15 12:00:00",
	}

	// Upsert
	if err := repo.Upsert(ctx, forecast); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// FindByDistrict
	results, err := repo.FindByDistrict(ctx, "信義區")
	if err != nil {
		t.Fatalf("find by district: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].City != "台北市" {
		t.Errorf("city = %q, want 台北市", results[0].City)
	}

	// FindByDistrictAndCity
	result, err := repo.FindByDistrictAndCity(ctx, "信義區", "台北市")
	if err != nil {
		t.Fatalf("find by district and city: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if len(result.Elements) != 2 {
		t.Errorf("expected 2 elements, got %d", len(result.Elements))
	}

	// Upsert again (update)
	forecast.Elements = append(forecast.Elements, weatherstore.ForecastElement{
		ElementName: "Wx", Description: "天氣現象", Value: "多雲",
	})
	if err := repo.Upsert(ctx, forecast); err != nil {
		t.Fatalf("upsert update: %v", err)
	}

	result, _ = repo.FindByDistrictAndCity(ctx, "信義區", "台北市")
	if len(result.Elements) != 3 {
		t.Errorf("after update: expected 3 elements, got %d", len(result.Elements))
	}

	// FindByDistrictAndCity - not found
	notFound, err := repo.FindByDistrictAndCity(ctx, "中正區", "台北市")
	if err != nil {
		t.Fatalf("find not found: %v", err)
	}
	if notFound != nil {
		t.Error("expected nil for not found")
	}
}

// [F1215-75] 明天、後天的時段存得進去也讀得回來；下一次同步沒抓到（NextDays 空）要把舊的蓋成空，
// NEVER 留著前一次的時段（$set 整個 struct：欄位加 omitempty 就不會寫，舊值會留下）.
func TestWeatherRepoUpsertReplacesNextDays(t *testing.T) {
	db := getTestDB(t)
	repo := weatherstore.NewWeatherRepository(db)
	ctx := context.Background()
	forecast := &weatherstore.WeatherForecast{
		ID: "台北市_內湖區", City: "台北市", District: "內湖區",
		Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "20"}},
		NextDays: []weatherstore.ForecastElement{
			{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "70", StartTime: "2024-01-16T06:00:00+08:00"},
		},
		CreateTime: "2024-01-15 23:40:00",
	}
	if err := repo.Upsert(ctx, forecast); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := repo.FindByDistrictAndCity(ctx, "內湖區", "台北市")
	if err != nil || got == nil || len(got.NextDays) != 1 || got.NextDays[0].Value != "70" ||
		got.NextDays[0].StartTime != "2024-01-16T06:00:00+08:00" {
		t.Fatalf("next days must round-trip, got %+v err %v", got, err)
	}
	forecast.NextDays = nil
	if err := repo.Upsert(ctx, forecast); err != nil {
		t.Fatalf("upsert without next days: %v", err)
	}
	got, err = repo.FindByDistrictAndCity(ctx, "內湖區", "台北市")
	if err != nil || got == nil || len(got.NextDays) != 0 {
		t.Errorf("a sync without next days must clear the old periods, got %+v err %v", got, err)
	}
}

func TestUserRepo_UpsertAndFind(t *testing.T) {
	db := getTestDB(t)
	ctx := context.Background()

	// 直接用 collection 測試 user upsert 邏輯
	coll := db.Collection("user")

	user := bson.M{
		"_id":        "U1234567890",
		"createTime": time.Now(),
	}

	// Insert
	_, err := coll.InsertOne(ctx, user)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}

	// Find
	var found bson.M
	err = coll.FindOne(ctx, bson.M{"_id": "U1234567890"}).Decode(&found)
	if err != nil {
		t.Fatalf("find: %v", err)
	}

	if found["_id"] != "U1234567890" {
		t.Errorf("id = %v, want U1234567890", found["_id"])
	}

	// Upsert (should not fail on duplicate)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": "U1234567890"}, bson.M{"$setOnInsert": user}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
}

// TestFetchAndStore_Integration 測試完整流程：mock CWA API → FetchAndStore → 驗證 MongoDB 資料.
func TestFetchAndStore_Integration(t *testing.T) {
	db := getTestDB(t)
	repo := weatherstore.NewWeatherRepository(db)
	ctx := context.Background()

	// 建立 mock CWA API server
	now := time.Now().Format(time.RFC3339)
	mockResp := models.CWAResponse{
		Success: "true",
		Records: models.CWARecords{
			Locations: []models.CWALocations{
				{
					LocationsName: "臺北市",
					Location: []models.CWALocation{
						{
							LocationName: "信義區",
							WeatherElement: []models.CWAWeatherElement{
								{
									ElementName: "平均溫度",
									Time: []models.CWATime{
										{
											StartTime:    now,
											ElementValue: []models.CWAElementValue{{Temperature: "28"}},
										},
									},
								},
								{
									ElementName: "平均相對濕度",
									Time: []models.CWATime{
										{
											StartTime:    now,
											ElementValue: []models.CWAElementValue{{RelativeHumidity: "65"}},
										},
									},
								},
								{
									ElementName: "天氣現象",
									Time: []models.CWATime{
										{
											StartTime:    now,
											ElementValue: []models.CWAElementValue{{Weather: "多雲"}},
										},
									},
								},
							},
						},
						{
							LocationName: "中正區",
							WeatherElement: []models.CWAWeatherElement{
								{
									ElementName: "平均溫度",
									Time: []models.CWATime{
										{
											StartTime:    now,
											ElementValue: []models.CWAElementValue{{Temperature: "27"}},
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

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockResp)
	}))
	defer server.Close()

	// FetchAndStore：每份資料集都回同一份 mock（23 份）；用 rateLimitMs=0 加速測試
	settings := (&config.Config{}).CWASettings()
	client := cwa.NewClient(cwa.ClientOptions{BaseURL: server.URL, AuthKey: "test-key"}, cwa.NewLedger(nil, &settings, nil, time.Now), &settings)
	_, err := weather.FetchAndStore(ctx, client, 0, repo)
	if err != nil {
		t.Fatalf("FetchAndStore: %v", err)
	}

	// 驗證信義區資料
	result, err := repo.FindByDistrictAndCity(ctx, "信義區", "台北市")
	if err != nil {
		t.Fatalf("find 信義區: %v", err)
	}
	if result == nil {
		t.Fatal("信義區 should have data, got nil")
	}
	if result.City != "台北市" {
		t.Errorf("city = %q, want 台北市", result.City)
	}
	if len(result.Elements) < 3 {
		t.Errorf("expected at least 3 elements (T, RH, Wx), got %d", len(result.Elements))
	}

	// 驗證中正區資料
	result2, err := repo.FindByDistrictAndCity(ctx, "中正區", "台北市")
	if err != nil {
		t.Fatalf("find 中正區: %v", err)
	}
	if result2 == nil {
		t.Fatal("中正區 should have data, got nil")
	}

	// 驗證用 FindByDistrict 查詢（多筆）
	districts, err := repo.FindByDistrict(ctx, "信義區")
	if err != nil {
		t.Fatalf("FindByDistrict: %v", err)
	}
	if len(districts) == 0 {
		t.Error("FindByDistrict should return at least 1 result")
	}

	// 驗證不存在的區域
	notFound, err := repo.FindByDistrictAndCity(ctx, "松山區", "台北市")
	if err != nil {
		t.Fatalf("find 松山區: %v", err)
	}
	if notFound != nil {
		t.Error("松山區 should not have data")
	}
}

// [F30-52] LatestCreateTimes 依 dataset 分組取 createTime 最大值；沒有 dataset 的舊文件不參與；空集合回空 map 與 nil.
func TestWeatherRepoLatestCreateTimes(t *testing.T) {
	db := getTestDB(t)
	repo := weatherstore.NewWeatherRepository(db)
	ctx := context.Background()

	empty, err := repo.LatestCreateTimes(ctx)
	if err != nil {
		t.Fatalf("empty collection must not error: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty collection = %#v, want empty non-nil map", empty)
	}

	elements := []weatherstore.ForecastElement{{ElementName: "T", Description: "平均溫度", Value: "28"}}
	docs := []weatherstore.WeatherForecast{
		// 順序刻意打亂：每個資料集第一筆不是最大值.
		{ID: "a1", City: "台北市", District: "A1", Elements: elements, CreateTime: "2026-11-10 11:40:05", Dataset: "F-D0047-063"},
		{ID: "a2", City: "台北市", District: "A2", Elements: elements, CreateTime: "2026-11-10 05:40:09", Dataset: "F-D0047-063"},
		{ID: "b1", City: "新北市", District: "B1", Elements: elements, CreateTime: "2026-11-10 05:41:00", Dataset: "F-D0047-071"},
		{ID: "b2", City: "新北市", District: "B2", Elements: elements, CreateTime: "2026-11-10 17:41:00", Dataset: "F-D0047-071"},
		{ID: "c1", City: "台灣", District: "C1", Elements: elements, CreateTime: "2026-11-10 06:00:00", Dataset: "F-D0047-089"},
		{ID: "c2", City: "台灣", District: "C2", Elements: elements, CreateTime: "2026-11-10 23:40:00", Dataset: "F-D0047-089"},
		// 舊文件沒有 dataset 欄位（omitempty）：就算 createTime 最大也不得被算進任何資料集.
		{ID: "old", City: "高雄市", District: "OLD", Elements: elements, CreateTime: "2099-01-01 00:00:00"},
	}
	for i := range docs {
		if err := repo.Upsert(ctx, &docs[i]); err != nil {
			t.Fatalf("upsert %s: %v", docs[i].ID, err)
		}
	}

	got, err := repo.LatestCreateTimes(ctx)
	if err != nil {
		t.Fatalf("LatestCreateTimes: %v", err)
	}
	want := map[string]string{
		"F-D0047-063": "2026-11-10 11:40:05",
		"F-D0047-071": "2026-11-10 17:41:00",
		"F-D0047-089": "2026-11-10 23:40:00",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d datasets %v, want %d %v", len(got), got, len(want), want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("latest[%s] = %q, want %q", k, got[k], v)
		}
	}
}

// [F1221-01][F1221-20] Upsert 用 $set：第二次帶 Week: nil 必須把舊的一週蓋掉（week 的 bson tag 不可 omitempty）.
func TestWeatherRepoUpsertReplacesWeek(t *testing.T) {
	db := getTestDB(t)
	repo := weatherstore.NewWeatherRepository(db)
	ctx := context.Background()
	forecast := &weatherstore.WeatherForecast{
		ID: "台北市_內湖區", City: "台北市", District: "內湖區",
		Elements: []weatherstore.ForecastElement{{ElementName: "PoP12h", Description: "12小時降雨機率", Value: "20"}},
		Week: []weatherstore.ForecastElement{
			{ElementName: "MaxT", Description: "最高溫度", Value: "24", StartTime: "2024-01-16T06:00:00+08:00", EndTime: "2024-01-16T18:00:00+08:00"},
		},
		CreateTime: "2024-01-15 23:40:00",
	}
	if err := repo.Upsert(ctx, forecast); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := repo.FindByDistrictAndCity(ctx, "內湖區", "台北市")
	if err != nil || got == nil || len(got.Week) != 1 || got.Week[0].Value != "24" ||
		got.Week[0].EndTime != "2024-01-16T18:00:00+08:00" {
		t.Fatalf("week must round-trip with EndTime, got %+v err %v", got, err)
	}
	forecast.Week = nil
	if err := repo.Upsert(ctx, forecast); err != nil {
		t.Fatalf("upsert without week: %v", err)
	}
	got, err = repo.FindByDistrictAndCity(ctx, "內湖區", "台北市")
	if err != nil || got == nil || len(got.Week) != 0 {
		t.Errorf("a sync without week must clear the old periods, got %+v err %v", got, err)
	}
}

// [F1221-03] CountMissingWeek：只數 createTime >= since 且沒有 week 欄位的文件（week: null 算存在）.
func TestCountMissingWeek(t *testing.T) {
	db := getTestDB(t)
	repo := weatherstore.NewWeatherRepository(db)
	ctx := context.Background()
	const since = "2026-11-10 05:40:00"
	elements := []weatherstore.ForecastElement{{ElementName: "T", Description: "平均溫度", Value: "28"}}

	coll := db.Collection("weatherForecast")
	raw := []bson.M{
		{"_id": "raw-eq", "city": "台北市", "district": "A", "createTime": since},                    // 恰等於 since：要數
		{"_id": "raw-late1", "city": "台北市", "district": "B", "createTime": "2026-11-10 05:41:00"}, // 晚於 since：要數
		{"_id": "raw-late2", "city": "台北市", "district": "C", "createTime": "2026-11-10 11:40:00"}, // 晚於 since：要數
		{"_id": "orphan", "city": "台北市", "district": "D", "createTime": "2026-11-09 05:40:00"},    // 孤兒、早於 since：不數
	}
	for _, d := range raw {
		if _, err := coll.InsertOne(ctx, d); err != nil {
			t.Fatalf("insert %v: %v", d["_id"], err)
		}
	}
	upserts := []weatherstore.WeatherForecast{
		{ID: "null-week", City: "新北市", District: "E", Elements: elements, Week: nil, CreateTime: "2026-11-10 05:41:00"},
		{ID: "with-week", City: "新北市", District: "F", Elements: elements, Week: []weatherstore.ForecastElement{{ElementName: "MaxT", Value: "24"}}, CreateTime: "2026-11-10 05:41:00"},
	}
	for i := range upserts {
		if err := repo.Upsert(ctx, &upserts[i]); err != nil {
			t.Fatalf("upsert %s: %v", upserts[i].ID, err)
		}
	}

	got, err := repo.CountMissingWeek(ctx, since)
	if err != nil {
		t.Fatalf("CountMissingWeek: %v", err)
	}
	if got != 3 {
		t.Errorf("CountMissingWeek = %d, want 3 (three raw docs at/after since; null/non-empty week and the orphan excluded)", got)
	}
}
