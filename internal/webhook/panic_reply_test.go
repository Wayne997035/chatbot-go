package webhook

import (
	"bytes"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/line"
	"chatbot-go/internal/weather"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newPanicHandler(t *testing.T) (*WebhookHandler, *lineAPI) {
	t.Helper()
	api := newLineAPI(t, nil)
	h := NewWebhookHandler(api.client, newFakeUserRepo(), weather.NewLookup(&emptyWeatherRepo{}, nil, 60), nil,
		conversation.NewMemoryManager()).WithIntent(panicClassifier{})
	return h, api
}

// [F1203-22] 處理中 panic：使用者收到恰 1 則固定句，不含使用者輸入、不宣稱已記錄或失敗.
func TestPanicRepliesWithFixedSentence(t *testing.T) {
	h, api := newPanicHandler(t)

	h.processEvents(context.Background(), webhookBody(t, textEvent(fromUser, "某個小地方天氣")))

	if len(api.replies) != 1 {
		t.Fatalf("want exactly 1 reply, got %d", len(api.replies))
	}
	reply := api.lastReply(t)
	if !strings.Contains(reply, panicReplyMessage) {
		t.Errorf("reply must be panicReplyMessage: %s", reply)
	}
	for _, banned := range []string{"已記錄", "記錄失敗", "某個小地方", "nil redis client"} {
		if strings.Contains(reply, banned) {
			t.Errorf("reply must not contain %q: %s", banned, reply)
		}
	}
}

// [F1203-22] 沒有 ReplyToken 的事件（unfollow 等）panic 時不回覆，也不 panic.
func TestPanicWithoutReplyTokenDoesNotReply(t *testing.T) {
	h, api := newPanicHandler(t)

	h.replyAfterPanic(context.Background(), "")
	ev := textEvent(fromUser, "某個小地方天氣")
	ev.ReplyToken = ""
	h.processEvents(context.Background(), webhookBody(t, ev))

	if len(api.replies) != 0 {
		t.Errorf("no ReplyToken must mean no reply, got %d", len(api.replies))
	}
}

// [F1203-22] 回覆本身 panic（這裡以 nil line client 模擬）不得外洩，後續照常執行.
func TestPanicInsideReplyDoesNotEscape(t *testing.T) {
	h := &WebhookHandler{}
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("panic escaped replyAfterPanic: %v", r)
		}
	}()

	h.replyAfterPanic(context.Background(), "tok")
}

// captureLogs [F1203-22] 把預設 logger 換成寫進 buffer 的 JSON handler（測試結束還原）.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// logLinesWith 含指定訊息的 log 行數.
func logLinesWith(buf *bytes.Buffer, msg string) int {
	n := 0
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, `"msg":"`+msg+`"`) {
			n++
		}
	}
	return n
}

// [F1203-22] R1-01 回覆本身 panic：log 恰一行 "panic while replying after event panic"，不含使用者文字.
func TestPanicInsideReplyIsLogged(t *testing.T) {
	buf := captureLogs(t)
	h := &WebhookHandler{}

	h.replyAfterPanic(context.Background(), "tok")

	if n := logLinesWith(buf, "panic while replying after event panic"); n != 1 {
		t.Errorf("log lines = %d, want exactly 1; log: %s", n, buf.String())
	}
	if n := logLinesWith(buf, "reply after event panic failed"); n != 0 {
		t.Errorf("the panic path must not also log the error line, got %d", n)
	}
	if strings.Contains(buf.String(), "某個小地方") {
		t.Errorf("log must not contain user text: %s", buf.String())
	}
}

// [F1203-22] R1-01 ReplyText 回錯：log 恰一行 "reply after event panic failed"，不含使用者文字.
func TestPanicReplyErrorIsLogged(t *testing.T) {
	buf := captureLogs(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	h := &WebhookHandler{line: line.NewClient(&line.Config{
		Token: "t", ReplyURL: srv.URL + "/reply", LoadingURL: srv.URL + "/loading", ContentURL: srv.URL + "/content",
	}, nil)}

	h.replyAfterPanic(context.Background(), "tok")

	if n := logLinesWith(buf, "reply after event panic failed"); n != 1 {
		t.Errorf("log lines = %d, want exactly 1; log: %s", n, buf.String())
	}
	if n := logLinesWith(buf, "panic while replying after event panic"); n != 0 {
		t.Errorf("the error path must not log the panic line, got %d", n)
	}
	if strings.Contains(buf.String(), "某個小地方") {
		t.Errorf("log must not contain user text: %s", buf.String())
	}
}
