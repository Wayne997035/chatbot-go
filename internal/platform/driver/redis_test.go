package driver

import (
	"chatbot-go/internal/platform/config"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
)

// redisCtxBudget 是黑洞/卡住案允許的最長返回時間.
// 依據:測試用 1 秒期限 ctx,舊碼約 5 秒才回(讀逾時 5 秒),3 秒對兩側各留 >=1 秒.
const redisCtxBudget = 3 * time.Second

// blackholeListener 建一個 accept 後不讀不回的 TCP listener,回傳其位址.
func blackholeListener(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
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
		if err := ln.Close(); err != nil {
			t.Logf("close listener: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			if err := c.Close(); err != nil {
				t.Logf("close conn: %v", err)
			}
		}
	})
	return ln.Addr().String()
}

// [F1203-26] 握手階段遇到黑洞,帶 1 秒期限的 ctx 要在期限內結束,不是等 5 秒讀逾時.
func TestConnectRedisHonorsContextDeadline(t *testing.T) {
	addr := blackholeListener(t)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	client, err := ConnectRedis(ctx, &config.RedisConfig{Addr: addr})
	elapsed := time.Since(start)

	if err == nil {
		CloseRedis(client)
		t.Fatal("expected error against blackhole listener, got nil")
	}
	if client != nil {
		t.Errorf("expected nil client on failure, got %v", client)
	}
	if elapsed > redisCtxBudget {
		t.Errorf("ConnectRedis took %v, want <= %v (ctx deadline not honored)", elapsed, redisCtxBudget)
	}
}

// [F1203-26] 欄位值釘住:client 必須打開 ContextTimeoutEnabled.
func TestConnectRedisEnablesContextTimeout(t *testing.T) {
	m := miniredis.RunT(t)

	client, err := ConnectRedis(context.Background(), &config.RedisConfig{Addr: m.Addr()})
	if err != nil {
		t.Fatalf("ConnectRedis: %v", err)
	}
	t.Cleanup(func() { CloseRedis(client) })

	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if !client.Options().ContextTimeoutEnabled {
		t.Error("ContextTimeoutEnabled = false, want true")
	}
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Errorf("Ping: %v", err)
	}
}

// [F1203-26] 已連上後某個指令卡住,帶 1 秒期限的 ctx 要在期限內回錯.
func TestRedisCommandHonorsContextDeadline(t *testing.T) {
	m := miniredis.RunT(t)

	release := make(chan struct{})
	m.Server().SetPreHook(func(_ *server.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "GET") {
			<-release
		}
		return false
	})
	// Cleanup 後進先出:先關 channel 放行被擋的連線,再由 RunT 的 cleanup 關 miniredis.
	t.Cleanup(func() { close(release) })

	client, err := ConnectRedis(context.Background(), &config.RedisConfig{Addr: m.Addr()})
	if err != nil {
		t.Fatalf("ConnectRedis: %v", err)
	}
	t.Cleanup(func() { CloseRedis(client) })

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	err = client.Get(ctx, "k").Err()
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error from blocked GET, got nil")
	}
	if elapsed > redisCtxBudget {
		t.Errorf("GET took %v, want <= %v (ctx deadline not honored)", elapsed, redisCtxBudget)
	}
}

// redisRefusedBudget 是拒連案允許的最長返回時間.
// 依據:規格 AC 20b <=500 毫秒;DialerRetries 為 1 時實測 50-145 毫秒,預設 5 次重撥約 1 秒.
const redisRefusedBudget = 500 * time.Millisecond

// [F1203-27] 拒絕連線時不在連線池內重撥,要在 500 毫秒內回錯.
func TestConnectRedisFailsFastWhenRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	client, err := ConnectRedis(ctx, &config.RedisConfig{Addr: "127.0.0.1:1"})
	elapsed := time.Since(start)

	if err == nil {
		CloseRedis(client)
		t.Fatal("expected error against refused address, got nil")
	}
	if client != nil {
		t.Errorf("expected nil client on failure, got %v", client)
	}
	if elapsed > redisRefusedBudget {
		t.Errorf("ConnectRedis took %v, want <= %v (dial retried in pool)", elapsed, redisRefusedBudget)
	}
}

// [F1203-27] 欄位值釘住:RedisOptions 與 ConnectRedis 實際用的選項都要撥號失敗不重撥.
func TestRedisOptionsDialOnce(t *testing.T) {
	opts := RedisOptions(&config.RedisConfig{Addr: "a:1", Password: "p", DB: 2})
	if opts.DialerRetries != 1 {
		t.Errorf("RedisOptions DialerRetries = %d, want 1", opts.DialerRetries)
	}
	if !opts.ContextTimeoutEnabled {
		t.Error("RedisOptions ContextTimeoutEnabled = false, want true")
	}
	if opts.Addr != "a:1" || opts.Password != "p" || opts.DB != 2 {
		t.Errorf("RedisOptions Addr/Password/DB = %q/%q/%d, want a:1/p/2", opts.Addr, opts.Password, opts.DB)
	}

	m := miniredis.RunT(t)
	client, err := ConnectRedis(context.Background(), &config.RedisConfig{Addr: m.Addr()})
	if err != nil {
		t.Fatalf("ConnectRedis: %v", err)
	}
	t.Cleanup(func() { CloseRedis(client) })
	if got := client.Options().DialerRetries; got != 1 {
		t.Errorf("ConnectRedis client DialerRetries = %d, want 1", got)
	}
}
