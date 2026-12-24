package webhook

import (
	"bytes"
	"chatbot-go/internal/reqid"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// captureDailyLog 把預設 logger 換成寫進 buffer 的 JSON handler.
func captureDailyLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// logLines 取出訊息等於 msg 的 log 行.
func logLines(t *testing.T, buf *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}
		if line["msg"] == msg {
			out = append(out, line)
		}
	}
	return out
}

// [F1225-40] 每人每日第一次超過上限記一行，之後不再記；記憶體與 Redis 兩條路徑相同.
func TestDailyLimitReachedLoggedOnce(t *testing.T) {
	const userID = "Uf0e1d2c3b4a5968778695a4b3c2d1e0f"
	sum := sha256.Sum256([]byte(userID))
	wantHash := hex.EncodeToString(sum[:])[:12]

	paths := []struct {
		name string
		new  func(t *testing.T) *WebhookHandler
	}{
		{"memory", func(*testing.T) *WebhookHandler {
			return newDailyHandler(newTestClock(time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)))
		}},
		{"redis", func(t *testing.T) *WebhookHandler {
			h, _ := newRedisDailyHandler(t)
			return h
		}},
	}
	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			h := p.new(t)
			buf := captureDailyLog(t)
			ctx := reqid.With(context.Background())
			wantReq, ok := reqid.From(ctx)
			if !ok {
				t.Fatal("precondition: ctx has no request id")
			}

			for i, want := range []bool{true, false, false} {
				if got := h.withinDailyLimit(ctx, "strength", userID, 1); got != want {
					t.Errorf("call %d = %v, want %v", i+1, got, want)
				}
				wantLines := min(i, 1)
				if n := len(logLines(t, buf, "daily limit reached")); n != wantLines {
					t.Fatalf("after call %d: %d 'daily limit reached' lines, want %d", i+1, n, wantLines)
				}
			}

			line := logLines(t, buf, "daily limit reached")[0]
			if line["kind"] != "strength" || line["limit"] != float64(1) {
				t.Errorf("kind/limit = %v/%v, want strength/1", line["kind"], line["limit"])
			}
			if line["user_hash"] != wantHash {
				t.Errorf("user_hash = %v, want %s", line["user_hash"], wantHash)
			}
			if line["req"] != wantReq {
				t.Errorf("req = %v, want %s", line["req"], wantReq)
			}
			if strings.Contains(buf.String(), userID) {
				t.Errorf("log contains the raw user id:\n%s", buf.String())
			}
		})
	}
}

// [F1225-41] 計數器壞掉的警告不印位址.
func TestDailyLimiterWarnRedacted(t *testing.T) {
	h := newDailyHandler(newTestClock(time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)))
	h.limiter = redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialerRetries: 1})
	t.Cleanup(func() { _ = h.limiter.Close() })
	buf := captureDailyLog(t)

	h.withinDailyLimit(context.Background(), "photo", "U1", 1)

	lines := logLines(t, buf, "daily limiter unavailable")
	if len(lines) != 1 {
		t.Fatalf("%d 'daily limiter unavailable' lines, want 1:\n%s", len(lines), buf.String())
	}
	msg, _ := lines[0]["error"].(string)
	if !strings.Contains(msg, "[addr]") || strings.Contains(msg, "127.0.0.1") {
		t.Errorf("error = %q, want the address replaced by [addr]", msg)
	}
}

// [F1225-42] 「是不是重訓活動」先正規化再比對.
func TestActivityIsStrengthNormalizes(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"ｒｏｗｉｎｇ 3組", true},
		{"重訓 3組", true},
		{"跑步 3組", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := activityIsStrength(tt.text); got != tt.want {
			t.Errorf("activityIsStrength(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}
