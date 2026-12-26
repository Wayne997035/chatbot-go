package app

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/platform/config"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

// [F1227-41] 開關為 true 且有金鑰才有供應商與按鈕；其他組合一律關閉.
func TestSearchWiring(t *testing.T) {
	const owners = "SENTINEL-owner-a,SENTINEL-owner-b,SENTINEL-owner-c"
	tests := []struct {
		name         string
		ai           config.AIConfig
		wantProvider bool
		wantOffer    bool
		wantUses     int
		wantOwners   int
	}{
		{
			"on",
			config.AIConfig{AnthropicAPIKey: "SENTINEL-key", SearchEnabled: "true", SearchOwnerUserIDs: owners},
			true, true, 2, 3,
		},
		{"key only", config.AIConfig{AnthropicAPIKey: "SENTINEL-key", SearchOwnerUserIDs: owners}, false, false, 0, 0},
		{
			"switch is 1",
			config.AIConfig{AnthropicAPIKey: "SENTINEL-key", SearchEnabled: "1", SearchOwnerUserIDs: owners},
			false, false, 0, 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			router := newAIRouter(&tc.ai)
			if router == nil {
				t.Fatal("router is nil although a key is set")
			}
			if got := slices.Contains(router.Configured(), ai.ProviderClaudeSearch); got != tc.wantProvider {
				t.Errorf("claude-search configured = %v, want %v", got, tc.wantProvider)
			}
			a, err := build(&config.Config{AI: tc.ai}, unreachableDB(t), redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}))
			if err != nil {
				t.Fatal(err)
			}
			offer, uses, n, shared := a.webhook.SearchWiring()
			if shared != tc.wantOffer {
				t.Errorf("pending questions in Redis = %v, want %v", shared, tc.wantOffer)
			}
			if offer != tc.wantOffer || uses != tc.wantUses || n != tc.wantOwners {
				t.Errorf("SearchWiring = (%v, %d, %d), want (%v, %d, %d)", offer, uses, n, tc.wantOffer, tc.wantUses, tc.wantOwners)
			}
		})
	}
}

// 有設定 Redis 而啟動時沒連上：不出按鈕、按了也不查；沒有設定 Redis 照常開.
func TestSearchNeedsConfiguredRedis(t *testing.T) {
	on := config.AIConfig{AnthropicAPIKey: "SENTINEL-key", SearchEnabled: "true"}
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	for _, tc := range []struct {
		name       string
		addr       string
		client     *redis.Client
		wantOffer  bool
		wantShared bool
	}{
		{"configured but not connected", "127.0.0.1:1", nil, false, false},
		{"configured and connected", "127.0.0.1:1", client, true, true},
		{"not configured", "", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{AI: on}
			cfg.Database.Redis.Addr = tc.addr
			a, err := build(cfg, unreachableDB(t), tc.client)
			if err != nil {
				t.Fatal(err)
			}
			offer, uses, _, shared := a.webhook.SearchWiring()
			if offer != tc.wantOffer || (uses > 0) != tc.wantOffer || shared != tc.wantShared {
				t.Errorf("SearchWiring = (offer %v, uses %d, shared %v), want offer and open = %v, shared = %v",
					offer, uses, shared, tc.wantOffer, tc.wantShared)
			}
		})
	}
}

// 告知頁寫的次數要等於設定實際生效的每人上限.
func TestConsentLimitWiring(t *testing.T) {
	a, err := build(&config.Config{
		LIFF:   config.LIFFConfig{ID: "1234567890-AbCdEfGh", ChannelID: "1234567890"},
		Limits: config.LimitsConfig{SearchDaily: "7"},
	}, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	a.echo.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/liff", http.NoBody))
	if want := "每人每天最多 7 次。"; rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("/liff = %d, the notice must say %q", rec.Code, want)
	}
}
