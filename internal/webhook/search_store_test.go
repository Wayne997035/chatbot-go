package webhook

import (
	"chatbot-go/internal/platform/localcache"
	"context"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

const (
	searchUser   = "SENTINEL-user-1"
	searchOther  = "SENTINEL-user-2"
	searchNonceA = "SENTINEL-nonce-aaaaaaa"
	searchNonceB = "SENTINEL-nonce-bbbbbbb"
	searchNonceX = "SENTINEL-nonce-xxxxxxx"
	searchQ      = "今年流感疫苗何時開打"
	searchQ2     = "跨年煙火幾點開始"
)

var searchNow = time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)

// newRedisSearchStore [F1227-34] 接 miniredis 的暫存.
func newRedisSearchStore(t *testing.T) (*searchStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	return newSearchStore(rdb), mr
}

// wantTake [F1227-34] 取一次並比對結果；want 空字串 = 應該找不到.
func wantTake(ctx context.Context, t *testing.T, s *searchStore, userID, nonce string, now time.Time, want, label string) {
	t.Helper()
	q, found, err := s.take(ctx, userID, nonce, now)
	if err != nil || q != want || found != (want != "") {
		t.Errorf("%s: take = %q, %v, %v; want %q, %v, nil", label, q, found, err, want, want != "")
	}
}

// [F1227-34] 只能取一次、5 分鐘到期、錯 nonce 不毀掉有效項、新的蓋舊的；Redis 與本機各一列.
func TestSearchStoreSingleUse(t *testing.T) {
	ctx := context.Background()
	backends := []struct {
		name string
		make func(t *testing.T) *searchStore
	}{
		{"redis", func(t *testing.T) *searchStore { s, _ := newRedisSearchStore(t); return s }},
		{"local", func(*testing.T) *searchStore { return newSearchStore(nil) }},
	}
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			s := b.make(t)
			s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
			wantTake(ctx, t, s, searchOther, searchNonceA, searchNow, "", "other user")
			wantTake(ctx, t, s, searchUser, searchNonceX, searchNow, "", "wrong nonce")
			wantTake(ctx, t, s, searchUser, "short", searchNow, "", "malformed nonce")
			wantTake(ctx, t, s, searchUser, searchNonceA, searchNow.Add(5*time.Minute-time.Second), searchQ, "first take")
			wantTake(ctx, t, s, searchUser, searchNonceA, searchNow, "", "second take")

			s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
			wantTake(ctx, t, s, searchUser, searchNonceA, searchNow.Add(5*time.Minute), "", "expired")

			s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
			s.put(ctx, searchUser, searchNonceB, searchQ2, searchNow)
			wantTake(ctx, t, s, searchUser, searchNonceA, searchNow, "", "replaced item")
			wantTake(ctx, t, s, searchUser, searchNonceB, searchNow, searchQ2, "newest item")
		})
		t.Run(b.name+" concurrent", func(t *testing.T) { testSearchConcurrentTake(t, b.make(t)) })
	}
	t.Run("redis ttl", func(t *testing.T) {
		s, mr := newRedisSearchStore(t)
		s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
		if ttl := mr.TTL("ws:pending:" + searchUser); ttl != 5*time.Minute {
			t.Errorf("redis ttl: TTL = %v, want 5m", ttl)
		}
	})
}

// testSearchConcurrentTake [F1227-34] 同一顆同時取，每一輪都只有一個拿到.
func testSearchConcurrentTake(t *testing.T, s *searchStore) {
	t.Helper()
	// 本機快取每次讀時鐘就讓出排程，放大「讀到」與「刪除」之間的空隙.
	s.pending = localcache.NewWithClock[pendingSearch]("search-pending-test", 16, searchPendingTTL, func() time.Time {
		runtime.Gosched()
		return time.Now()
	})
	const rounds, takers = 200, 8
	ctx := context.Background()
	for round := range rounds {
		s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
		var got atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range takers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, found, err := s.take(ctx, searchUser, searchNonceA, searchNow)
				if err != nil {
					t.Errorf("concurrent take: %v", err)
				}
				if found {
					got.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if n := got.Load(); n != 1 {
			t.Fatalf("round %d: %d takers got the item, want 1", round, n)
		}
	}
}

// [F1227-34] 寫入時 Redis 掛掉走本機，恢復後仍取得到最新那一顆；取出時掛掉回錯誤；log 不帶使用者資料.
func TestSearchStoreRedisDownFallsBack(t *testing.T) {
	ctx := context.Background()
	s, mr := newRedisSearchStore(t)
	logs := captureDailyLog(t)

	s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
	mr.SetError("SENTINEL-down")
	s.put(ctx, searchUser, searchNonceB, searchQ2, searchNow)
	wantTake(ctx, t, s, searchUser, searchNonceB, searchNow, searchQ2, "taken while down")
	if q, found, err := s.take(ctx, searchUser, searchNonceB, searchNow); err == nil || found || q != "" {
		t.Errorf("redis down, no local item: take = %q, %v, %v; want error", q, found, err)
	}

	s.put(ctx, searchUser, searchNonceB, searchQ2, searchNow)
	mr.SetError("")
	wantTake(ctx, t, s, searchUser, searchNonceB, searchNow, searchQ2, "taken after recovery")
	wantTake(ctx, t, s, searchUser, searchNonceB, searchNow, "", "second take after recovery")
	wantTake(ctx, t, s, searchUser, searchNonceA, searchNow, "", "stale redis item after local take")

	mr.SetError("SENTINEL-down")
	s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
	mr.SetError("")
	s.put(ctx, searchUser, searchNonceB, searchQ2, searchNow)
	wantTake(ctx, t, s, searchUser, searchNonceA, searchNow, "", "local item replaced by redis write")
	wantTake(ctx, t, s, searchUser, searchNonceB, searchNow, searchQ2, "redis item after local one")

	out := logs.String()
	if !strings.Contains(out, "WARN") {
		t.Error("redis write failure: no warn log")
	}
	for _, secret := range []string{searchUser, searchNonceA, searchNonceB, searchQ, searchQ2} {
		if strings.Contains(out, secret) {
			t.Errorf("log leaks %q", secret)
		}
	}
}

// [F1227-38] 第一次回 true、30 天內回 false、超過 30 天再回 true；Redis 出錯回 true.
func TestSearchStoreFirstTime(t *testing.T) {
	const month = 30 * 24 * time.Hour
	ctx := context.Background()
	want := func(t *testing.T, s *searchStore, userID string, first bool, label string) {
		t.Helper()
		if got := s.firstTime(ctx, userID); got != first {
			t.Errorf("%s: firstTime = %v, want %v", label, got, first)
		}
	}
	t.Run("redis", func(t *testing.T) {
		s, mr := newRedisSearchStore(t)
		want(t, s, searchUser, true, "first")
		if ttl := mr.TTL("ws:told:" + searchUser); ttl != month {
			t.Errorf("redis ttl: TTL = %v, want %v", ttl, month)
		}
		want(t, s, searchUser, false, "second")
		want(t, s, searchOther, true, "other user")
		mr.FastForward(month - time.Second)
		want(t, s, searchUser, false, "before 30 days")
		mr.FastForward(2 * time.Second)
		want(t, s, searchUser, true, "after 30 days")
	})
	t.Run("local", func(t *testing.T) {
		clock := newTestClock(searchNow)
		s := newSearchStore(nil)
		s.told = localcache.NewWithClock[bool]("search-told-test", 16, searchToldTTL, clock.now)
		want(t, s, searchUser, true, "first")
		want(t, s, searchUser, false, "second")
		want(t, s, searchOther, true, "other user")
		clock.advance(month - time.Second)
		want(t, s, searchUser, false, "before 30 days")
		clock.advance(2 * time.Second)
		want(t, s, searchUser, true, "after 30 days")
	})
	t.Run("redis error", func(t *testing.T) {
		s, mr := newRedisSearchStore(t)
		logs := captureDailyLog(t)
		mr.SetError("SENTINEL-down")
		want(t, s, searchUser, true, "redis error")
		want(t, s, searchUser, true, "redis error again")
		if strings.Contains(logs.String(), searchUser) {
			t.Error("log leaks the user id")
		}
	})
}

// [F1227-39] forget 清掉該使用者的暫存與旗標（Redis 與本機），別人的不動；nil receiver 回 nil.
func TestSearchStoreForget(t *testing.T) {
	ctx := context.Background()
	forget := func(t *testing.T, s *searchStore) {
		t.Helper()
		if err := s.forget(ctx, searchUser); err != nil {
			t.Fatalf("forget: %v", err)
		}
	}
	t.Run("redis", func(t *testing.T) {
		s, mr := newRedisSearchStore(t)
		for _, u := range []string{searchUser, searchOther} {
			s.put(ctx, u, searchNonceA, searchQ, searchNow)
			s.firstTime(ctx, u)
		}
		forget(t, s)
		for _, key := range []string{"ws:pending:" + searchUser, "ws:told:" + searchUser} {
			if mr.Exists(key) {
				t.Errorf("redis: key %q still exists", key)
			}
		}
		for _, key := range []string{"ws:pending:" + searchOther, "ws:told:" + searchOther} {
			if !mr.Exists(key) {
				t.Errorf("redis: other user's key %q is gone", key)
			}
		}
	})
	t.Run("local", func(t *testing.T) {
		s := newSearchStore(nil)
		for _, u := range []string{searchUser, searchOther} {
			s.put(ctx, u, searchNonceA, searchQ, searchNow)
			s.firstTime(ctx, u)
		}
		forget(t, s)
		wantTake(ctx, t, s, searchUser, searchNonceA, searchNow, "", "local pending after forget")
		if !s.firstTime(ctx, searchUser) {
			t.Error("local told after forget: firstTime = false, want true")
		}
		wantTake(ctx, t, s, searchOther, searchNonceA, searchNow, searchQ, "other user's pending")
		if s.firstTime(ctx, searchOther) {
			t.Error("other user's told: firstTime = true, want false")
		}
	})
	t.Run("redis down", func(t *testing.T) {
		s, mr := newRedisSearchStore(t)
		mr.SetError("SENTINEL-down")
		s.put(ctx, searchUser, searchNonceA, searchQ, searchNow)
		if err := s.forget(ctx, searchUser); err == nil {
			t.Error("redis down: forget = nil, want error")
		}
		mr.SetError("")
		wantTake(ctx, t, s, searchUser, searchNonceA, searchNow, "", "local pending after failed forget")
	})
	t.Run("nil store", func(t *testing.T) {
		var s *searchStore
		if err := s.forget(ctx, searchUser); err != nil {
			t.Errorf("nil store: forget = %v, want nil", err)
		}
	})
}
