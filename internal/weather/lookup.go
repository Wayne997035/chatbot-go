package weather

import (
	"chatbot-go/internal/platform/localcache"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

const (
	// [F24-41] 本地快取容量：全台約 370 區，1024 正常使用不會滿.
	lookupLocalMaxSize = 1024
	// [F24-41] cacheTTLSeconds <= 0 時的預設 TTL（0 會被 localcache 當成非法值）.
	defaultLookupTTL = 10 * time.Minute

	// [F30-55] Redis 鍵前綴：單一地名與「縣市_鄉鎮」分開，避免兩者與其他功能的鍵撞在一起.
	districtKeyPrefix     = "weather:d:"
	cityDistrictKeyPrefix = "weather:cd:"
)

// Lookup 天氣預報查詢（Redis cache-aside + MongoDB；Redis 沒設定或出錯時改用本地快取）.
type Lookup struct {
	weatherRepo weatherstore.WeatherRepository
	redisClient *redis.Client
	cacheTTL    time.Duration

	// [F24-41] 存 JSON bytes，避免呼叫端共用同一份 slice / pointer.
	localDistrict     *localcache.Cache[[]byte]
	localCityDistrict *localcache.Cache[[]byte]
}

// NewLookup 建立天氣查詢器.
func NewLookup(weatherRepo weatherstore.WeatherRepository, redisClient *redis.Client, cacheTTLSeconds int) *Lookup {
	ttl := time.Duration(cacheTTLSeconds) * time.Second
	localTTL := ttl
	if localTTL <= 0 {
		localTTL = defaultLookupTTL
	}
	return &Lookup{
		weatherRepo:       weatherRepo,
		redisClient:       redisClient,
		cacheTTL:          ttl,
		localDistrict:     localcache.New[[]byte]("weather.district", lookupLocalMaxSize, localTTL),
		localCityDistrict: localcache.New[[]byte]("weather.citydistrict", lookupLocalMaxSize, localTTL),
	}
}

// cacheGet 先讀 Redis；redis.Nil 是權威 miss（不查本地），Redis 為 nil 或其他錯誤才讀本地.
// [F24-41].
func (l *Lookup) cacheGet(ctx context.Context, local *localcache.Cache[[]byte], key string) ([]byte, bool) {
	if l.redisClient != nil {
		cached, err := l.redisClient.Get(ctx, key).Result()
		if err == nil {
			return []byte(cached), true
		}
		if errors.Is(err, redis.Nil) {
			return nil, false
		}
	}
	return local.Get(key)
}

// cacheSet Redis 成功寫入就不寫本地；Redis 為 nil 或 Set 失敗才寫本地.
// [F24-41].
func (l *Lookup) cacheSet(ctx context.Context, local *localcache.Cache[[]byte], key string, data []byte) {
	if l.redisClient != nil {
		if err := l.redisClient.Set(ctx, key, data, l.cacheTTL).Err(); err == nil {
			return
		}
	}
	local.Set(key, data)
}

// ByDistrict 依區域名稱查詢天氣（支援多筆結果，如同名區域）.
func (l *Lookup) ByDistrict(ctx context.Context, district string) ([]weatherstore.WeatherForecast, error) {
	// [F30-55] 使用者輸入不能直接當 Redis 鍵：加專屬前綴，才讀不到別種快取（例：geocode:）.
	cacheKey := districtKeyPrefix + district

	// Cache check（Redis，或 Redis 不可用時的本地快取）
	if cached, ok := l.cacheGet(ctx, l.localDistrict, cacheKey); ok {
		var forecasts []weatherstore.WeatherForecast
		if json.Unmarshal(cached, &forecasts) == nil {
			// [F24-95] 不記地名，只記字數.
			slog.Debug("weather cache hit", "district_len", utf8.RuneCountInString(district))
			return forecasts, nil
		}
	}

	// MongoDB query
	forecasts, err := l.weatherRepo.FindByDistrict(ctx, district)
	if err != nil {
		return nil, err
	}

	// Cache result
	if len(forecasts) > 0 {
		if data, err := json.Marshal(forecasts); err == nil {
			l.cacheSet(ctx, l.localDistrict, cacheKey, data)
		}
	}

	return forecasts, nil
}

// ByCityAndDistrict 依城市 + 區域精確查詢.
func (l *Lookup) ByCityAndDistrict(ctx context.Context, city, district string) (*weatherstore.WeatherForecast, error) {
	return l.byCityAndDistrict(ctx, city, district, false)
}

// WeekByCityAndDistrict 同 ByCityAndDistrict，但快取裡的預報沒有一週資料時不算命中、改讀資料庫：
// 補抓完成後到快取過期前，快取裡仍是沒有一週資料的舊版.
func (l *Lookup) WeekByCityAndDistrict(ctx context.Context, city, district string) (*weatherstore.WeatherForecast, error) {
	return l.byCityAndDistrict(ctx, city, district, true)
}

func (l *Lookup) byCityAndDistrict(ctx context.Context, city, district string, needWeek bool) (*weatherstore.WeatherForecast, error) {
	city = strings.ReplaceAll(city, "臺", "台")
	cacheKey := cityDistrictKeyPrefix + fmt.Sprintf("%s_%s", city, district)

	// Cache check（Redis，或 Redis 不可用時的本地快取）
	if cached, ok := l.cacheGet(ctx, l.localCityDistrict, cacheKey); ok {
		var forecast weatherstore.WeatherForecast
		if json.Unmarshal(cached, &forecast) == nil && (!needWeek || len(forecast.Week) > 0) {
			slog.Debug("weather cache hit")
			return &forecast, nil
		}
	}

	// MongoDB query
	forecast, err := l.weatherRepo.FindByDistrictAndCity(ctx, district, city)
	if err != nil {
		return nil, err
	}

	// Cache result
	if forecast != nil {
		if data, err := json.Marshal(forecast); err == nil {
			l.cacheSet(ctx, l.localCityDistrict, cacheKey, data)
		}
	}

	return forecast, nil
}
