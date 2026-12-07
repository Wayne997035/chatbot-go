package alert

import (
	"chatbot-go/internal/storage/database/alertsub"
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// idTestEnv 每個子測試各自建 checker 與 fake redis，收件人一位 U1.
func idTestEnv(t *testing.T) (*Checker, *fakeNotifier, *erasureFakeRedis, []alertsub.AlertSubscription) {
	t.Helper()
	n := newNotifier()
	c := newTestChecker(t, &cwaFeed{}, n)
	f := newErasureFakeRedis(t)
	c.sent = newSentLogWithClock(f.client(), c.now)
	return c, n, f, []alertsub.AlertSubscription{{UserID: "U1"}}
}

// TestDeliverBoundsLongAlertID [F1208-53] 推播去重 id 寫進 log 與 Redis 鍵之前有長度上界；一般長度的 id 原樣不變.
func TestDeliverBoundsLongAlertID(t *testing.T) {
	ctx := context.Background()

	t.Run("long_report_no_bounded", func(t *testing.T) {
		buf := redactLogCapture(t)
		c, n, f, subs := idTestEnv(t)
		long := "1_" + strings.Repeat("報", 40000)
		c.deliver(ctx, "tsunami", long, "msg", subs)
		if got := attemptsOf(n, "U1"); got != 1 {
			t.Fatalf("U1 pushes = %d, want 1", got)
		}
		maxKey := len("alert:sent:tsunami:") + alertIDMax + len(":U1:tries")
		for _, k := range f.keys() {
			if len(k) > maxKey {
				t.Errorf("key length %d exceeds %d", len(k), maxKey)
			}
		}
		for _, line := range strings.Split(buf.String(), "\n") {
			if !strings.Contains(line, "alert delivered") {
				continue
			}
			if len(line) >= 1024 {
				t.Errorf("log line length %d, want < 1024", len(line))
			}
			if strings.Contains(line, strings.Repeat("報", 100)) {
				t.Errorf("log line carries the raw id")
			}
		}
	})

	t.Run("long_report_no_dedup", func(t *testing.T) {
		c, n, _, subs := idTestEnv(t)
		long := "1_" + strings.Repeat("報", 40000)
		c.deliver(ctx, "tsunami", long, "msg", subs)
		c.deliver(ctx, "tsunami", long, "msg", subs)
		if got := attemptsOf(n, "U1"); got != 1 {
			t.Errorf("U1 pushes = %d, want 1 (dedup must survive)", got)
		}
	})

	t.Run("normal_id_unchanged", func(t *testing.T) {
		c, _, f, subs := idTestEnv(t)
		c.deliver(ctx, "tsunami", "115001", "msg", subs)
		if !f.has("alert:sent:tsunami:115001:U1") {
			t.Errorf("normal key shape changed, keys: %v", f.keys())
		}
	})

	t.Run("boundary_1024_kept", func(t *testing.T) {
		c, _, f, subs := idTestEnv(t)
		id := strings.Repeat("a", 1024)
		c.deliver(ctx, "tsunami", id, "msg", subs)
		if !f.has("alert:sent:tsunami:" + id + ":U1") {
			t.Errorf("1024-byte id must stay verbatim, keys len: %d", len(f.keys()))
		}
	})

	t.Run("boundary_1025_hashed", func(t *testing.T) {
		c, _, f, subs := idTestEnv(t)
		id := strings.Repeat("a", 1025)
		c.deliver(ctx, "tsunami", id, "msg", subs)
		hashed := false
		for _, k := range f.keys() {
			if strings.Contains(k, id) {
				t.Errorf("key still carries the raw 1025-byte id")
			}
			if strings.Contains(k, "#") {
				hashed = true
			}
		}
		if !hashed {
			t.Errorf("no key carries '#', keys: %v", f.keys())
		}
	})

	t.Run("weather_six_hazards_kept", func(t *testing.T) {
		c, _, f, subs := idTestEnv(t)
		// 照 checker.go notifyCounty 的組法：縣市:現象等級@Unix秒數，逗號串接.
		const county = "台北市"
		levels := make([]string, 0, 6)
		for range 6 {
			levels = append(levels, county+":海上陸上颱風警報警報@1795000000")
		}
		id := county + ":" + strings.Join(levels, ",")
		c.deliver(ctx, "weather", id, "msg", subs)
		if !f.has("alert:sent:weather:" + id + ":U1") {
			t.Errorf("normal weather id (len %d) must stay verbatim, keys: %v", len(id), f.keys())
		}
	})

	t.Run("utf8_prefix_valid", func(t *testing.T) {
		c, _, f, subs := idTestEnv(t)
		id := strings.Repeat("報", 400) // 1200 bytes；64 不是 3 的倍數，切點落在字中間
		c.deliver(ctx, "tsunami", id, "msg", subs)
		hashed := false
		for _, k := range f.keys() {
			if !utf8.ValidString(k) {
				t.Errorf("key is not valid UTF-8: %q", k)
			}
			if strings.Contains(k, "#") {
				hashed = true
			}
		}
		if !hashed {
			t.Errorf("no key carries '#' (hash branch not taken), keys: %v", f.keys())
		}
	})
}

// TestDeliverLongAlertIDsStayDistinct [F1208-54] 前綴相同、尾端不同的超長 id 取全文雜湊，仍是不同的鍵、各推一次.
func TestDeliverLongAlertIDsStayDistinct(t *testing.T) {
	c, n, _, subs := idTestEnv(t)
	ctx := context.Background()
	base := strings.Repeat("a", 2000)
	c.deliver(ctx, "tsunami", base+"-1", "msg", subs)
	c.deliver(ctx, "tsunami", base+"-2", "msg", subs)
	if got := attemptsOf(n, "U1"); got != 2 {
		t.Errorf("U1 pushes = %d, want 2 (distinct long ids must not collide)", got)
	}
}
