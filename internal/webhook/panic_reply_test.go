package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/weather"
	"context"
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
