package weather

import (
	"chatbot-go/internal/platform/localcache"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// 記住使用者最近查詢的地點，讓自由問答可以參考當地天氣.
const (
	// [F27-01] 新前綴刻意不以舊前綴 loc: 開頭：若新前綴是 loc:v2: 這種形狀，部署期間仍在跑的舊版
	// 收到字面為 v2:<id> 的 userID 就會寫進新版讀得到的 key；loc2: 與 loc: 互不為前綴，不會發生。
	locationKeyPrefix = "loc2:"
	// legacyLocationKeyPrefix 舊前綴。bug 期間舊前綴下寫入了錯誤地點（例：「安安」被比對成三峽區），
	// 不再讀取；只在 Forget 時一併刪除，其餘留到 TTL 自然消失.
	legacyLocationKeyPrefix = "loc:"
	locationTTL             = 30 * 24 * time.Hour

	// [F24-43] 本地快取容量；TTL 長，是 7 處中最易滿的一處.
	locationLocalMaxSize = 5000
)

// UserLocations 使用者最近查詢的地點.
type UserLocations struct {
	redis  *redis.Client
	lookup *Lookup
	local  *localcache.Cache[string]
}

// NewUserLocations 建立；lookup 為 nil 時回傳 nil（不記地點）.
// [F24-43] redis 為 nil 不再回 nil，改用本地快取.
func NewUserLocations(redisClient *redis.Client, lookup *Lookup) *UserLocations {
	if lookup == nil {
		return nil
	}
	return &UserLocations{
		redis:  redisClient,
		lookup: lookup,
		local:  localcache.New[string]("weather.userloc", locationLocalMaxSize, locationTTL),
	}
}

// Remember 記住地點.
func (u *UserLocations) Remember(ctx context.Context, userID, city, district string) {
	if u == nil || userID == "" {
		return
	}
	val := city + "|" + district
	if u.redis != nil {
		if err := u.redis.Set(ctx, locationKeyPrefix+userID, val, locationTTL).Err(); err == nil {
			// [F24-71] Redis 已寫入最新值，清掉故障期間留在本地的舊地點，避免 Redis 再故障時讀回過期值.
			u.local.Delete(userID)
			return
		}
	}
	u.local.Set(userID, val)
}

// Forget 刪除記住的地點（新舊前綴都刪）[F27-02].
func (u *UserLocations) Forget(ctx context.Context, userID string) error {
	if u == nil {
		return nil
	}
	u.local.Delete(userID) // 一律先清本地，Redis 失敗時刪除資料流程才不殘留
	if u.redis == nil {
		return nil
	}
	return u.redis.Del(ctx, locationKeyPrefix+userID, legacyLocationKeyPrefix+userID).Err()
}

// ForUser 回傳最近查詢地點的天氣摘要；沒有時回傳空字串.
func (u *UserLocations) ForUser(ctx context.Context, userID string) string {
	if u == nil {
		return ""
	}
	val, ok := u.recall(ctx, userID)
	if !ok {
		return ""
	}
	city, district, ok := strings.Cut(val, "|")
	if !ok {
		return ""
	}
	f, err := u.lookup.ByCityAndDistrict(ctx, city, district)
	if err != nil || f == nil {
		return ""
	}
	// [F1215-62] 標明是「上次查的」、不是這次問的：問答以前把它當成「手上唯一的天氣」，問士林也回「我只有中正區」.
	return fmt.Sprintf("使用者上次查詢的地點（%s%s，不一定是這次問的地點）天氣：%s", city, district, forecastSummary(f))
}

// maxQuestionPlaces [F1215-62] 問答背景最多帶幾個「這次問的地點」天氣.
const maxQuestionPlaces = 5

// ForQuestion [F1215-62] 問題裡提到的官方鄉鎮（士林、內湖、台北市大安區…）各自的天氣摘要，最多 maxQuestionPlaces 個；
// 沒提到任何官方地名、或讀不到時回空字串（呼叫端改帶上次查詢的地點）. 地名只比對本地官方清單，不送地名服務.
// [F1215-63] 句中沒有天氣字眼就不算「問到地點的天氣」：「我要怎麼成功減重」「永和豆漿熱量」的成功、永和是同形字，不帶那裡的天氣.
func (u *UserLocations) ForQuestion(ctx context.Context, question string) string {
	if u == nil || u.lookup == nil || u.lookup.weatherRepo == nil || !MentionsWeather(question) {
		return ""
	}
	candidates, err := u.lookup.weatherRepo.FindAllDistricts(ctx)
	if err != nil {
		return ""
	}
	matches, _ := FindPlaces(question, candidates)
	var parts []string
	seen := make(map[string]bool)
	for _, m := range NarrowToCommonCity(matches) {
		for _, e := range m.Entries {
			key := e.City + "\x00" + e.District
			if seen[key] || len(parts) == maxQuestionPlaces {
				continue
			}
			seen[key] = true
			if f, err := u.lookup.ByCityAndDistrict(ctx, e.City, e.District); err == nil && f != nil {
				parts = append(parts, fmt.Sprintf("%s%s：%s", f.City, f.District, forecastSummary(f)))
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "使用者這次問到的地點天氣（最新預報）：" + strings.Join(parts, "；")
}

// forecastSummary 一筆預報的元素摘要（不含長篇綜合描述）.
func forecastSummary(f *weatherstore.WeatherForecast) string {
	var parts []string
	for _, el := range f.Elements {
		if el.Value != "" && el.ElementName != "WeatherDescription" {
			parts = append(parts, fmt.Sprintf("%s %s%s", el.Description, el.Value, unitSuffix(el.ElementName)))
		}
	}
	return strings.Join(parts, "、")
}

// recall [F24-43] redis.Nil 是權威 miss（不查本地）；Redis 為 nil 或其他錯誤才讀本地.
func (u *UserLocations) recall(ctx context.Context, userID string) (string, bool) {
	if u.redis != nil {
		val, err := u.redis.Get(ctx, locationKeyPrefix+userID).Result()
		if err == nil {
			return val, true
		}
		if errors.Is(err, redis.Nil) {
			return "", false
		}
	}
	return u.local.Get(userID)
}
