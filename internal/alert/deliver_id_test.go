package alert

import (
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/storage/database/alertsub"
	"context"
	"errors"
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

	// [F1208-57] log 斷言先證明抓得到 "alert delivered" 那一行，抓不到不得靜默通過.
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
		found := false
		for _, line := range strings.Split(buf.String(), "\n") {
			if !strings.Contains(line, "alert delivered") {
				continue
			}
			found = true
			if len(line) >= 1024 {
				t.Errorf("log line length %d, want < 1024", len(line))
			}
			if strings.Contains(line, strings.Repeat("報", 100)) {
				t.Errorf("log line carries the raw id")
			}
		}
		if !found {
			t.Fatal("no 'alert delivered' log line captured")
		}
	})

	// [F1208-58] 超長 id 被雜湊過的寄送紀錄鍵（含 :tries）仍以 userID 結尾，刪除個人資料時刪得掉.
	t.Run("long_id_erased_by_forget_recipient", func(t *testing.T) {
		c, n, f, subs := idTestEnv(t)
		long := "1_" + strings.Repeat("報", 40000)
		n.failures["U1"] = 1
		c.deliver(ctx, "tsunami", long, "msg", subs) // 留下雜湊鍵的 :tries
		c.deliver(ctx, "tsunami", long, "msg", subs) // 重試成功，留下雜湊鍵的佔位
		if err := c.sent.forgetRecipient(ctx, "U1"); err != nil {
			t.Fatal(err)
		}
		if keys := f.keys(); len(keys) != 0 {
			t.Errorf("hashed keys survived erasure: %v", keys)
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

// TestTooOldBoundsUnparsableValue [F1208-59] 解析不了的 OriginTime 寫進 log 前有長度上界；一般壞值原樣.
func TestTooOldBoundsUnparsableValue(t *testing.T) {
	buf := redactLogCapture(t)
	c, _, _, _ := idTestEnv(t)
	if c.tooOld("earthquake", strings.Repeat("報", 40000)) {
		t.Fatal("unparsable time must not be treated as too old")
	}
	found := false
	for _, line := range strings.Split(buf.String(), "\n") {
		if !strings.Contains(line, "unparsable alert time") {
			continue
		}
		found = true
		if len(line) >= 1024 {
			t.Errorf("log line length %d, want < 1024", len(line))
		}
		if strings.Contains(line, strings.Repeat("報", 100)) {
			t.Errorf("log line carries the raw value")
		}
	}
	if !found {
		t.Fatal("no 'unparsable alert time' log line captured")
	}
	if c.tooOld("earthquake", "bad-time") {
		t.Fatal("bad-time must not be treated as too old")
	}
	if !strings.Contains(buf.String(), "bad-time") {
		t.Errorf("ordinary bad value must stay verbatim in log: %s", buf.String())
	}
}

// TestCountySubsBoundsCountyLog [F1208-60] 訂閱查詢失敗時縣市名稱寫進 log 前有長度上界；一般縣市名原樣.
func TestCountySubsBoundsCountyLog(t *testing.T) {
	buf := redactLogCapture(t)
	c := NewChecker(&fakeSubs{err: errors.New("db down")}, &fakeNotifier{}, nil, &config.Config{})
	if got := c.countySubs(context.Background(), strings.Repeat("報", 40000)); got != nil {
		t.Fatalf("countySubs = %v, want nil", got)
	}
	found := false
	for _, line := range strings.Split(buf.String(), "\n") {
		if !strings.Contains(line, "find weather warning subs") {
			continue
		}
		found = true
		if len(line) >= 1024 {
			t.Errorf("log line length %d, want < 1024", len(line))
		}
		if strings.Contains(line, strings.Repeat("報", 100)) {
			t.Errorf("log line carries the raw county")
		}
	}
	if !found {
		t.Fatal("no 'find weather warning subs' log line captured")
	}
	if got := c.countySubs(context.Background(), "台北市"); got != nil {
		t.Fatalf("countySubs = %v, want nil", got)
	}
	if !strings.Contains(buf.String(), "台北市") {
		t.Errorf("ordinary county must stay verbatim in log: %s", buf.String())
	}
}
