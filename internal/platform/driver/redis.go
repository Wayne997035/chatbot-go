package driver

import (
	"chatbot-go/internal/platform/config"
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisOptions 回傳 Redis client 的連線選項,正式碼與測試共用這一份.
// [F1203-27].
func RedisOptions(cfg *config.RedisConfig) *redis.Options {
	return &redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
		// [F1203-26] 預設 false 時指令 I/O 用 context.Background(),呼叫端 ctx 期限無效;
		// 打開後 Redis 卡住時帶期限的呼叫會在期限到時回錯,讓上層走既有降級.
		ContextTimeoutEnabled: true,
		// [F1203-27] 預設 5 次重撥(<=0 也會被正規化成 5),拒連時在連線池內多耗約 1 秒;
		// 設 1 讓撥號失敗直接回錯,短暫斷線由指令層 MaxRetries 重試承擔.
		DialerRetries: 1,
	}
}

// ConnectRedis 連線並確認 Redis 可用.
func ConnectRedis(ctx context.Context, cfg *config.RedisConfig) (*redis.Client, error) {
	client := redis.NewClient(RedisOptions(cfg))

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}

	slog.Info("Redis connected", "addr", cfg.Addr)
	return client, nil
}

// CloseRedis 關閉 Redis 連線.
func CloseRedis(client *redis.Client) {
	if client == nil {
		return
	}
	if err := client.Close(); err != nil {
		slog.Error("redis close", "error", err)
	}
}
