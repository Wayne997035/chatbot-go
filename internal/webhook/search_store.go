package webhook

import (
	"chatbot-go/internal/assistant/recordedit"
	"chatbot-go/internal/platform/localcache"
	"chatbot-go/internal/redact"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// searchPendingTTL [F1227-34] 待查問題的存活時間.
	searchPendingTTL = 5 * time.Minute
	// searchToldTTL [F1227-38] 首次說明旗標的存活時間.
	searchToldTTL = 30 * 24 * time.Hour
	// searchLocalMax 本機快取筆數上限.
	searchLocalMax = 5000

	searchPendingPrefix = "ws:pending:"
	searchToldPrefix    = "ws:told:"
)

// searchTakeScript [F1227-34] 在 Redis 伺服器端原子執行：nonce 相等才讀出資料並刪除 key；不相等什麼都不動.
// 回 false（nil reply）= 沒有這個 key 或 nonce 不符.
var searchTakeScript = redis.NewScript(`
local n = redis.call('HGET', KEYS[1], 'nonce')
if (not n) or n ~= ARGV[1] then
  return false
end
local d = redis.call('HGET', KEYS[1], 'data')
redis.call('DEL', KEYS[1])
return d
`)

// searchData [F1227-34] Redis hash 的 data 欄位.
type searchData struct {
	Question  string    `json:"q"`
	ExpiresAt time.Time `json:"exp"`
}

// pendingSearch [F1227-34] 本機的一筆待查問題.
type pendingSearch struct {
	nonce string
	data  searchData
}

// searchStore [F1227-34] 待查問題（每人一份）與首次說明旗標；Redis 不可用時退到本機.
type searchStore struct {
	rdb *redis.Client
	// mu 讓本機的「讀到再刪除」成為一步.
	mu      sync.Mutex
	pending *localcache.Cache[pendingSearch]
	told    *localcache.Cache[bool]
}

// newSearchStore [F1227-34] rdb 可為 nil（只用本機）.
func newSearchStore(rdb *redis.Client) *searchStore {
	return &searchStore{
		rdb:     rdb,
		pending: localcache.New[pendingSearch]("search-pending", searchLocalMax, searchPendingTTL),
		told:    localcache.New[bool]("search-told", searchLocalMax, searchToldTTL),
	}
}

// put [F1227-34] 存下待查問題，蓋掉該使用者的舊項；Redis 寫失敗改存本機.
// question 由呼叫端先清洗.
func (s *searchStore) put(ctx context.Context, userID, nonce, question string, now time.Time) {
	item := pendingSearch{nonce: nonce, data: searchData{Question: question, ExpiresAt: now.Add(searchPendingTTL)}}
	if s.rdb != nil {
		err := s.putRedis(ctx, userID, item)
		if err == nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.pending.Delete(userID)
			return
		}
		slog.Warn("pending search write failed", "error", redact.Error(err))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending.Set(userID, item)
}

// putRedis [F1227-34] DEL + HSET + EXPIRE 在同一個 MULTI/EXEC 內.
func (s *searchStore) putRedis(ctx context.Context, userID string, item pendingSearch) error {
	data, err := json.Marshal(item.data)
	if err != nil {
		return fmt.Errorf("encode pending search: %w", err)
	}
	rctx, cancel := context.WithTimeout(ctx, dailyLimiterTimeout)
	defer cancel()
	key := searchPendingPrefix + userID
	if _, err := s.rdb.TxPipelined(rctx, func(pipe redis.Pipeliner) error {
		pipe.Del(rctx, key)
		pipe.HSet(rctx, key, "nonce", item.nonce, "data", data)
		pipe.Expire(rctx, key, searchPendingTTL)
		return nil
	}); err != nil {
		return fmt.Errorf("put pending search: %w", err)
	}
	return nil
}

// take [F1227-34] 原子取出並刪除；找不到、過期、nonce 不符回 found=false；Redis 出錯且本機沒有才回 err.
// 本機有項代表上次 Redis 寫失敗，它比 Redis 的新，所以先看本機.
func (s *searchStore) take(ctx context.Context, userID, nonce string, now time.Time) (question string, found bool, err error) {
	if userID == "" || !recordedit.ValidNonce(nonce) {
		return "", false, nil
	}
	data, ok := s.takeLocal(userID, nonce)
	if ok {
		s.dropRedis(ctx, userID)
	} else {
		data, ok, err = s.takeRedis(ctx, userID, nonce)
	}
	if err != nil || !ok || !now.Before(data.ExpiresAt) {
		return "", false, err
	}
	return data.Question, true, nil
}

// takeLocal [F1227-34] nonce 相符才取出並刪除.
func (s *searchStore) takeLocal(userID, nonce string) (searchData, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.pending.Get(userID)
	if !ok || item.nonce != nonce {
		return searchData{}, false
	}
	s.pending.Delete(userID)
	return item.data, true
}

// takeRedis [F1227-34] 以 searchTakeScript 取出；rdb 為 nil 視為找不到.
func (s *searchStore) takeRedis(ctx context.Context, userID, nonce string) (searchData, bool, error) {
	if s.rdb == nil {
		return searchData{}, false, nil
	}
	rctx, cancel := context.WithTimeout(ctx, dailyLimiterTimeout)
	defer cancel()
	res, err := searchTakeScript.Run(rctx, s.rdb, []string{searchPendingPrefix + userID}, nonce).Text()
	if errors.Is(err, redis.Nil) {
		return searchData{}, false, nil
	}
	if err != nil {
		return searchData{}, false, fmt.Errorf("take pending search: %w", err)
	}
	var data searchData
	if err := json.Unmarshal([]byte(res), &data); err != nil {
		return searchData{}, false, fmt.Errorf("decode pending search: %w", err)
	}
	return data, true, nil
}

// dropRedis [F1227-34] 本機項消耗後，盡力刪掉 Redis 上殘留的舊項.
func (s *searchStore) dropRedis(ctx context.Context, userID string) {
	if s.rdb == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, dailyLimiterTimeout)
	defer cancel()
	if err := s.rdb.Del(rctx, searchPendingPrefix+userID).Err(); err != nil {
		slog.Warn("pending search delete failed", "error", redact.Error(err))
	}
}

// firstTime [F1227-38] 該使用者 30 天內第一次回 true；Redis 出錯回 true.
func (s *searchStore) firstTime(ctx context.Context, userID string) bool {
	if s.rdb == nil {
		return s.told.SetIfAbsent(userID, true, searchToldTTL)
	}
	rctx, cancel := context.WithTimeout(ctx, dailyLimiterTimeout)
	defer cancel()
	set, err := s.rdb.SetNX(rctx, searchToldPrefix+userID, "1", searchToldTTL).Result()
	if err != nil {
		slog.Warn("search notice flag unavailable", "error", redact.Error(err))
		return true
	}
	return set
}

// forget [F1227-39] 清掉該使用者的暫存與旗標，本機先刪；s 為 nil 回 nil.
func (s *searchStore) forget(ctx context.Context, userID string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.pending.Delete(userID)
	s.told.Delete(userID)
	s.mu.Unlock()
	if s.rdb == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, dailyLimiterTimeout)
	defer cancel()
	if err := s.rdb.Del(rctx, searchPendingPrefix+userID, searchToldPrefix+userID).Err(); err != nil {
		return fmt.Errorf("forget pending search: %w", err)
	}
	return nil
}
