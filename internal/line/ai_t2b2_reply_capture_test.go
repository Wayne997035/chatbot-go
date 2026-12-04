package line

import (
	"chatbot-go/internal/models"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// aiT2b2Counts 分路徑計數的假 LINE 伺服器（fakeLINE 只記最後一次 payload，不計次）.
type aiT2b2Counts struct{ reply, loading, push atomic.Int32 }

func aiT2b2Client(t *testing.T) (*Client, *aiT2b2Counts) {
	t.Helper()
	counts := &aiT2b2Counts{}
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reply":
			counts.reply.Add(1)
		case "/loading":
			counts.loading.Add(1)
		case "/push":
			counts.push.Add(1)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(&Config{Token: "t", ReplyURL: srv.URL + "/reply", PushURL: srv.URL + "/push", LoadingURL: srv.URL + "/loading"}, nil)
	return c, counts
}

// [F1204-21] TestReplyCapture 回覆擷取只攔 Reply（ReplyText / ReplyFlex 都經它）；Push 與 StartLoading 照常送出.
func TestReplyCapture(t *testing.T) {
	t.Run("captured_not_sent", func(t *testing.T) {
		c, counts := aiT2b2Client(t)
		ctx, rc := WithReplyCapture(context.Background())
		item := models.MessageItem("今日統計", "今日統計")
		if err := c.ReplyText(ctx, "tok", "hello", item); err != nil {
			t.Fatalf("ReplyText on capture ctx = %v, want nil", err)
		}
		if err := c.ReplyFlex(ctx, "tok", "alt", map[string]any{"type": "bubble"}); err != nil {
			t.Fatalf("ReplyFlex on capture ctx = %v, want nil", err)
		}
		if got := counts.reply.Load(); got != 0 {
			t.Fatalf("reply requests = %d, want 0 (captured, not sent)", got)
		}
		msgs := rc.Messages()
		if len(msgs) != 2 {
			t.Fatalf("Messages() = %d, want 2", len(msgs))
		}
		text, ok := msgs[0].(models.TextMessage)
		if !ok || text.Text != "hello" || text.QuickReply == nil {
			t.Errorf("first message = %#v, want TextMessage hello with QuickReply", msgs[0])
		}
		if _, ok := msgs[1].(models.FlexMessage); !ok {
			t.Errorf("second message = %#v, want FlexMessage", msgs[1])
		}
	})

	t.Run("loading_and_push_not_captured", func(t *testing.T) {
		c, counts := aiT2b2Client(t)
		ctx, rc := WithReplyCapture(context.Background())
		if err := c.StartLoading(ctx, "U1", 5); err != nil {
			t.Fatalf("StartLoading: %v", err)
		}
		if err := c.Push(ctx, "U1", "x"); err != nil {
			t.Fatalf("Push: %v", err)
		}
		if counts.loading.Load() != 1 || counts.push.Load() != 1 {
			t.Errorf("loading=%d push=%d, want 1/1", counts.loading.Load(), counts.push.Load())
		}
		if got := len(rc.Messages()); got != 0 {
			t.Errorf("Messages() = %d, want 0 (only Reply is captured)", got)
		}
	})

	t.Run("without_capture_sends", func(t *testing.T) {
		c, counts := aiT2b2Client(t) // 正對照：同一個計數在一般 ctx 是 1
		if err := c.ReplyText(context.Background(), "tok", "hello"); err != nil {
			t.Fatalf("ReplyText: %v", err)
		}
		if got := counts.reply.Load(); got != 1 {
			t.Errorf("reply requests = %d, want 1", got)
		}
	})

	t.Run("inner_capture_wins", func(t *testing.T) {
		c, counts := aiT2b2Client(t)
		outer, outerRC := WithReplyCapture(context.Background())
		inner, innerRC := WithReplyCapture(outer)
		if err := c.ReplyText(inner, "tok", "hello"); err != nil {
			t.Fatalf("ReplyText: %v", err)
		}
		if len(innerRC.Messages()) != 1 || len(outerRC.Messages()) != 0 || counts.reply.Load() != 0 {
			t.Errorf("inner=%d outer=%d sent=%d, want 1/0/0", len(innerRC.Messages()), len(outerRC.Messages()), counts.reply.Load())
		}
	})
}
