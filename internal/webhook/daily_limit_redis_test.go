package webhook

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/platform/driver"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// newRedisDailyHandler [F1203-19] 接 miniredis 的 handler（假時鐘、真 go-redis 客戶端，預設選項）.
func newRedisDailyHandler(t *testing.T) (*WebhookHandler, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	h := newDailyHandler(newTestClock(time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)))
	h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = h.limiter.Close() })
	return h, mr
}

// dailyKeyFor [F1203-19] withinDailyLimit 的 Redis key（kind:userID:台北日期）.
func dailyKeyFor(h *WebhookHandler, kind, userID string) string {
	return kind + ":" + userID + ":" + h.dailyNow().In(nutrition.Taipei).Format("20060102")
}

// cmdNameHook [F1203-19] 記下每次 pipeline 實際送出的指令名序列（TxPipeline 會含 multi/exec）.
type cmdNameHook struct {
	mu   sync.Mutex
	seqs [][]string
}

func (c *cmdNameHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (c *cmdNameHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }

func (c *cmdNameHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		names := make([]string, len(cmds))
		for i, cmd := range cmds {
			names[i] = cmd.Name()
		}
		// 連線初始化（CLIENT SETINFO / HELLO）也走 pipeline hook，不是被測指令.
		if len(names) > 0 && (names[0] == "client" || names[0] == "hello") {
			return next(ctx, cmds)
		}
		c.mu.Lock()
		c.seqs = append(c.seqs, names)
		c.mu.Unlock()
		return next(ctx, cmds)
	}
}

// [F1203-19] 19a 第一次呼叫後 key 存在且 TTL ∈ (0, 26h].
func TestWithinDailyLimitSetsTTLOnFirstCall(t *testing.T) {
	h, mr := newRedisDailyHandler(t)
	if !h.withinDailyLimit(context.Background(), "photo", "U1", 20) {
		t.Fatal("first call rejected, want allowed")
	}
	key := dailyKeyFor(h, "photo", "U1")
	if !mr.Exists(key) {
		t.Fatalf("key %q not found in redis", key)
	}
	if ttl := mr.TTL(key); ttl <= 0 || ttl > 26*time.Hour {
		t.Errorf("TTL = %v, want in (0, 26h]", ttl)
	}
}

// [F1203-19] 19b 預先種一把沒有 TTL 的 key（舊版漏出的）：呼叫後補上 TTL，回傳以 6 計.
func TestWithinDailyLimitRepairsKeyWithoutTTL(t *testing.T) {
	h, mr := newRedisDailyHandler(t)
	key := dailyKeyFor(h, "photo", "U1")
	if err := mr.Set(key, "5"); err != nil {
		t.Fatal(err)
	}
	if ttl := mr.TTL(key); ttl != 0 {
		t.Fatalf("precondition: seeded key TTL = %v, want 0 (none)", ttl)
	}
	if !h.withinDailyLimit(context.Background(), "photo", "U1", 6) {
		t.Fatal("call 6 of limit 6 rejected, want allowed (count should be 6)")
	}
	if got, _ := mr.Get(key); got != "6" {
		t.Errorf("count = %q, want 6", got)
	}
	if ttl := mr.TTL(key); ttl <= 0 || ttl > 26*time.Hour {
		t.Errorf("TTL after repair = %v, want in (0, 26h]", ttl)
	}
	if h.withinDailyLimit(context.Background(), "photo", "U1", 6) {
		t.Error("call 7 of limit 6 allowed, want rejected")
	}
}

// [F1203-19] 19c limit=20：第 1..20 次 true、第 21 次 false.
func TestWithinDailyLimitBoundary20(t *testing.T) {
	h, mr := newRedisDailyHandler(t)
	ctx := context.Background()
	for i := 1; i <= 20; i++ {
		if !h.withinDailyLimit(ctx, "strength", "U1", 20) {
			t.Fatalf("call %d rejected, want allowed", i)
		}
	}
	if h.withinDailyLimit(ctx, "strength", "U1", 20) {
		t.Error("call 21 allowed, want rejected")
	}
	if got, _ := mr.Get(dailyKeyFor(h, "strength", "U1")); got != "21" {
		t.Errorf("redis count = %q, want 21", got)
	}
}

// [F1203-19] INCR 與 EXPIRE 在同一個 MULTI/EXEC：hook 看到的序列恰為 multi, incr, expire, exec.
func TestWithinDailyLimitUsesMultiExec(t *testing.T) {
	h, _ := newRedisDailyHandler(t)
	hook := &cmdNameHook{}
	h.limiter.AddHook(hook)
	if !h.withinDailyLimit(context.Background(), "photo", "U1", 20) {
		t.Fatal("first call rejected, want allowed")
	}
	hook.mu.Lock()
	defer hook.mu.Unlock()
	if len(hook.seqs) != 1 {
		t.Fatalf("pipelines sent = %d (%v), want exactly 1", len(hook.seqs), hook.seqs)
	}
	if got := strings.Join(hook.seqs[0], ","); got != "multi,incr,expire,exec" {
		t.Errorf("command sequence = %q, want multi,incr,expire,exec", got)
	}
}

// blackholeListener [F1203-20] 接受連線但永遠不回應的本地 listener（連得上、不回話的 Redis）.
func blackholeListener(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}

// [F1203-20] 20a Redis 黑洞：預設選項的客戶端（不設 ReadTimeout/MaxRetries）也要在 1.5 秒內返回，改走本地計數.
func TestWithinDailyLimitBlackholeRedisIsBounded(t *testing.T) {
	h := newDailyHandler(newTestClock(time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)))
	// 用正式的 driver.RedisOptions（不另設 ReadTimeout/MaxRetries，量正式預設）；不呼叫 ConnectRedis：它開機時會 Ping，黑洞連不過.
	h.limiter = redis.NewClient(driver.RedisOptions(&config.RedisConfig{Addr: blackholeListener(t)}))
	t.Cleanup(func() { _ = h.limiter.Close() })

	start := time.Now()
	ok := h.withinDailyLimit(context.Background(), "strength", "U1", 1)
	elapsed := time.Since(start)
	if elapsed > 1500*time.Millisecond {
		t.Errorf("withinDailyLimit took %v against a blackhole redis, want <= 1.5s", elapsed)
	}
	if !ok {
		t.Error("first call rejected, want allowed by local count")
	}
	if h.withinDailyLimit(context.Background(), "strength", "U1", 1) {
		t.Error("second call allowed, want rejected by local count (limit 1)")
	}
}

// [F1203-20] 20b 拒連（127.0.0.1:1）：立即走本地計數、不 panic、不等滿逾時.
func TestWithinDailyLimitRefusedRedisFallsBackLocal(t *testing.T) {
	h := newDailyHandler(newTestClock(time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)))
	h.limiter = redis.NewClient(driver.RedisOptions(&config.RedisConfig{Addr: "127.0.0.1:1"}))
	t.Cleanup(func() { _ = h.limiter.Close() })

	start := time.Now()
	ok := h.withinDailyLimit(context.Background(), "strength", "U1", 1)
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Errorf("withinDailyLimit took %v against a refused redis, want <= 500ms", elapsed)
	}
	if !ok {
		t.Error("first call rejected, want allowed by local count")
	}
	if h.withinDailyLimit(context.Background(), "strength", "U1", 1) {
		t.Error("second call allowed, want rejected by local count (limit 1)")
	}
}
