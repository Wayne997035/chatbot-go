package alert

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// 天氣特報持續期間每人只推一次；解除超過 2 小時再發布（例如一週內第二波同等級寒流）要再推；
// 解除不到 2 小時又發布算同一則，不重推.
func TestWarningReissuedAfterLiftIsPushedAgain(t *testing.T) {
	const user = "U1"
	fog := warningsWith(t, "臺北市", "濃霧")
	setup := func(t *testing.T) (*capFeed, *fakeNotifier, *fakeClock, func(d time.Duration)) {
		t.Helper()
		clk := newFakeClock()
		feed := newCapFeed()
		feed.bodies["W-C0033-001"] = fog
		feed.status["W-C0033-006"] = http.StatusInternalServerError // 強風明細抓不到 → 退回縣市
		n := newNotifier()
		c := newCapChecker(t, feed, weatherSubs(map[string]string{user: "台北市"}), n)
		useClock(c, clk)
		check := func(d time.Duration) {
			t.Helper()
			clk.advance(d)
			if err := c.CheckAndNotify(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		return feed, n, clk, check
	}

	t.Run("ongoing for hours, lifted, issued again", func(t *testing.T) {
		feed, n, _, check := setup(t)
		check(0)
		for range 3 { // 持續 3 小時（超過標記的 2 小時，靠每次看到續期）
			check(time.Hour)
		}
		if got := n.count(user, "濃霧"); got != 1 {
			t.Fatalf("ongoing warning pushed %d times, want 1: %v", got, n.pushes)
		}
		feed.set("W-C0033-001", noWarnings, 0) // 解除
		check(time.Hour)
		check(2 * time.Hour)
		feed.set("W-C0033-001", fog, 0) // 再發布
		check(5 * time.Minute)
		if got := n.count(user, "濃霧"); got != 2 {
			t.Errorf("warning issued again after the lift pushed %d times in total, want 2: %v", got, n.pushes)
		}
	})

	t.Run("township detail unavailable, notified by county", func(t *testing.T) {
		wind := warningsWith(t, "臺北市", "陸上強風")
		feed, n, _, check := setup(t)
		feed.set("W-C0033-001", wind, 0)
		check(time.Minute)
		check(time.Hour)
		feed.set("W-C0033-001", noWarnings, 0)
		check(time.Hour)
		check(2 * time.Hour)
		feed.set("W-C0033-001", wind, 0)
		check(5 * time.Minute)
		if got := n.count(user, "陸上強風"); got != 2 {
			t.Errorf("pushed %d times in total, want 2: %v", got, n.pushes)
		}
	})

	t.Run("lifted under 2 hours counts as the same warning", func(t *testing.T) {
		feed, n, _, check := setup(t)
		check(0)
		feed.set("W-C0033-001", noWarnings, 0)
		check(time.Hour)
		feed.set("W-C0033-001", fog, 0)
		check(5 * time.Minute)
		if got := n.count(user, "濃霧"); got != 1 {
			t.Errorf("pushed %d times, want 1", got)
		}
	})
}

// 鄉鎮明細的特報（這裡用低溫）同樣：解除超過 2 小時再發布要再推.
func TestTownshipNoticeReissuedAfterLiftIsPushedAgain(t *testing.T) {
	const user = "U1"
	clk := newFakeClock()
	live := coldBody(t, "2026-11-04T08:00:00+08:00", "低溫黃色燈號")
	feed := newCapFeed()
	feed.bodies["W-C0033-001"] = noWarnings
	feed.bodies["W-C0033-004"] = live
	n := newNotifier()
	c := newCapChecker(t, feed, weatherSubs(map[string]string{user: "新竹縣關西鎮"}), n)
	useClock(c, clk)
	check := func(d time.Duration) {
		t.Helper()
		clk.advance(d)
		if err := c.CheckAndNotify(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	check(0)
	feed.set("W-C0033-004", coldBody(t, "2026-11-03T05:10:00+08:00", "低溫黃色燈號"), 0) // 到期 = 解除
	for range 5 {
		check(30 * time.Minute)
	}
	feed.set("W-C0033-004", live, 0)
	check(30 * time.Minute)
	if got := n.count(user, "低溫黃色燈號"); got != 2 {
		t.Errorf("pushed %d times in total, want 2: %v", got, n.pushes)
	}
}

// 進行中標記：同一 key 持續續期就維持同一個開始時間；過期後換新.
func TestEpisodeStartIsKeptWhileRefreshed(t *testing.T) {
	clk := newFakeClock()
	e := newEpisodesWithClock(nil, clk.now)
	ctx := context.Background()
	first := e.start(ctx, "k", clk.now())
	for range 4 {
		clk.advance(time.Hour)
		if got := e.start(ctx, "k", clk.now()); got != first {
			t.Fatalf("refreshed episode changed start: %q -> %q", first, got)
		}
	}
	if other := e.start(ctx, "other", clk.now()); other == first {
		t.Errorf("a different key must start its own episode")
	}
	clk.advance(episodeTTL + time.Minute)
	if got := e.start(ctx, "k", clk.now()); got == first {
		t.Errorf("expired episode must start again, still %q", got)
	}
}

// [F1208-63] 進行中標記的鍵由氣象署字串組成：超長時存進 Redis / 記憶體的鍵要有上界、
// 同一波仍只算一波、前綴相同的兩把長鍵不能撞成同一波，正常鍵一字不變.
func TestEpisodeKeyIsBounded(t *testing.T) {
	ctx := context.Background()
	longKey := "臺北市:" + strings.Repeat("報", 40000)
	newRedis := func(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
		t.Helper()
		mr := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return mr, client
	}
	// [F1208-66] 只收集記憶體裡存的鍵（回 false 不刪、不呼叫 cache 方法、不印鍵）.
	memKeys := func(ep *episodes) []string {
		var keys []string
		ep.local.DeleteMatching(func(k string) bool { keys = append(keys, k); return false })
		return keys
	}
	// assertMemKeyBounded [F1208-66] 記憶體恰一把鍵、長度不超過收斂後的上界；訊息只印把數與長度.
	assertMemKeyBounded := func(t *testing.T, ep *episodes) {
		t.Helper()
		keys := memKeys(ep)
		if len(keys) != 1 {
			t.Fatalf("memory holds %d keys, want 1", len(keys))
		}
		if maxLen := len(episodeKeyPrefix) + alertIDPrefix + 1 + 16; len(keys[0]) > maxLen {
			t.Errorf("memory key is %d bytes, want <= %d", len(keys[0]), maxLen)
		}
	}

	t.Run("long_key_bounded_in_redis", func(t *testing.T) {
		mr, client := newRedis(t)
		clk := newFakeClock()
		ep := newEpisodesWithClock(client, clk.now)
		ep.start(ctx, longKey, clk.now())
		keys := mr.Keys()
		if len(keys) != 1 {
			t.Fatalf("redis holds %d keys, want 1", len(keys))
		}
		if maxLen := len(episodeKeyPrefix) + alertIDPrefix + 1 + 16; len(keys[0]) > maxLen {
			t.Errorf("redis key is %d bytes, want <= %d", len(keys[0]), maxLen)
		}
		if strings.Contains(keys[0], strings.Repeat("報", 100)) {
			t.Errorf("redis key still carries the long raw string")
		}
	})

	t.Run("long_key_episode_kept", func(t *testing.T) {
		mr, client := newRedis(t)
		clk := newFakeClock()
		ep := newEpisodesWithClock(client, clk.now)
		first := ep.start(ctx, longKey, clk.now())
		for range 4 {
			clk.advance(time.Hour)
			if got := ep.start(ctx, longKey, clk.now()); got != first {
				t.Fatalf("same wave returned %q, want %q", got, first)
			}
		}
		clk.advance(episodeTTL + time.Minute)
		mr.FastForward(episodeTTL + time.Minute) // Redis 的 TTL 由 miniredis 自己計時，只推假時鐘不會到期
		if got := ep.start(ctx, longKey, clk.now()); got == first {
			t.Errorf("a new wave after the lift returned the old start %q", got)
		}
	})

	t.Run("long_keys_distinct", func(t *testing.T) {
		mr, client := newRedis(t)
		clk := newFakeClock()
		ep := newEpisodesWithClock(client, clk.now)
		a := ep.start(ctx, longKey+"A", clk.now())
		clk.advance(time.Second)
		b := ep.start(ctx, longKey+"B", clk.now())
		if a == b {
			t.Errorf("two long keys with the same prefix share one episode %q", a)
		}
		if n := len(mr.Keys()); n != 2 {
			t.Errorf("redis holds %d keys, want 2", n)
		}
	})

	t.Run("normal_key_unchanged", func(t *testing.T) {
		mr, client := newRedis(t)
		clk := newFakeClock()
		ep := newEpisodesWithClock(client, clk.now)
		ep.start(ctx, "台北市:濃霧特報", clk.now())
		if !mr.Exists("alert:episode:台北市:濃霧特報") {
			t.Errorf("normal key was renamed: %v", mr.Keys())
		}
	})

	t.Run("long_key_bounded_in_memory", func(t *testing.T) {
		clk := newFakeClock()
		ep := newEpisodesWithClock(nil, clk.now)
		first := ep.start(ctx, longKey, clk.now())
		assertMemKeyBounded(t, ep) // [F1208-66]
		clk.advance(time.Hour)
		if got := ep.start(ctx, longKey, clk.now()); got != first {
			t.Errorf("memory path returned %q, want the same wave %q", got, first)
		}
	})

	// [F1208-66] Redis 出錯退回記憶體是第三條進記憶體的路：鍵一樣要有上界.
	t.Run("long_key_bounded_on_redis_error", func(t *testing.T) {
		mr, client := newRedis(t)
		mr.Close()
		clk := newFakeClock()
		ep := newEpisodesWithClock(client, clk.now)
		first := ep.start(ctx, longKey, clk.now())
		assertMemKeyBounded(t, ep)
		clk.advance(time.Hour)
		if got := ep.start(ctx, longKey, clk.now()); got != first {
			t.Errorf("redis-error fallback returned %q, want the same wave %q", got, first)
		}
	})
}
