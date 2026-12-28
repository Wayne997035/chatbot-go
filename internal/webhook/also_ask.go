package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/line"
	"chatbot-go/internal/models"
	"context"
	"sync"
	"time"
)

// 記錄又問 [F1204-21]：先記再答，記錄回覆與問答回答合成同一次 Reply（同一個 reply token 只能呼叫一次 Reply API）.
// composeAlsoAsk 是唯一的合併點：T3a / T3b 只把「呼叫既有記錄函式」包成 record 傳進來，不各寫一份；
// line.Client.Reply 是唯一的擷取點；replyRecorded 是唯一的寫入成功訊號；assistant.Hints 是問答備註的唯一來源.

const (
	// alsoAskMinAnswer 記完後剩餘時間排完問答階段（ai.StageTimeout）不到這個值，就只回記錄 + 固定句（決策 bff7edca-2「記完剩餘 <20 秒」）.
	alsoAskMinAnswer = 20 * time.Second
	// alsoAskLaterText 時間不夠接問答時的固定句（第二則；決策 bff7edca-2 原文）.
	alsoAskLaterText = "想問的可以再問我一次"
	// alsoAskMaxMessages 一次 Reply 最多幾則訊息（internal/line/client.go Reply 註解「回覆一到五則訊息」）.
	alsoAskMaxMessages = 5
)

// recordSkip 記錄步驟「這次不接問答」的原因（固定常數）.
type recordSkip int

const (
	skipNone           recordSkip = iota
	skipEstimateFailed            // 估算失敗：只回「目前無法估算」
	skipNotFood                   // 判非食物：只回該步驟的既有回覆
	skipFollowUp                  // 記錄步驟本身要追問（問份量、問時間、問組數）：使用者要先回答追問
)

// recordResultKey ctx 裡「記錄步驟結果」紀錄的 key.
type recordResultKey struct{}

// recordResult 記錄步驟的結果（ctx 內的可變紀錄；只有 composeAlsoAsk 會放進 ctx，其餘路徑沒有它，標記一律不做事）.
type recordResult struct {
	mu      sync.Mutex
	written bool
	kind    assistant.RecordedKind
	skip    recordSkip
}

func recordResultFrom(ctx context.Context) *recordResult {
	r, _ := ctx.Value(recordResultKey{}).(*recordResult)
	return r
}

// markRecordWritten 寫入成功訊號（只由 replyRecorded 呼叫）；ctx 沒有紀錄時不做事.
func markRecordWritten(ctx context.Context, kind assistant.RecordedKind) {
	if r := recordResultFrom(ctx); r != nil {
		r.mu.Lock()
		r.written, r.kind = true, kind
		r.mu.Unlock()
	}
}

// markRecordSkipAnswer 這次不接問答的訊號；ctx 沒有紀錄時不做事.
func markRecordSkipAnswer(ctx context.Context, reason recordSkip) {
	if r := recordResultFrom(ctx); r != nil {
		r.mu.Lock()
		r.skip = reason
		r.mu.Unlock()
	}
}

// replyRecorded 寫入成功的回覆：標記寫入成功（讓問答帶「剛剛已記錄」備註）+ 原本的 ReplyText（文字與按鈕不變）.
func (h *WebhookHandler) replyRecorded(
	ctx context.Context, kind assistant.RecordedKind, replyToken, text string, items ...models.QuickReplyItem,
) {
	markRecordWritten(ctx, kind)
	_ = h.line.ReplyText(ctx, replyToken, text, items...)
}

// withQuickReply 回傳掛上 qr 的訊息複本（qr 為 nil = 拿掉）；只處理 TextMessage 與 FlexMessage，其他型別原樣.
func withQuickReply(msg any, qr *models.QuickReply) any {
	switch v := msg.(type) {
	case models.TextMessage:
		v.QuickReply = qr
		return v
	case models.FlexMessage:
		v.QuickReply = qr
		return v
	default:
		return msg
	}
}

// quickReplyOf 訊息上的快速回覆；沒有或型別不認得回 nil.
func quickReplyOf(msg any) *models.QuickReply {
	switch v := msg.(type) {
	case models.TextMessage:
		return v.QuickReply
	case models.FlexMessage:
		return v.QuickReply
	default:
		return nil
	}
}

// mergeAlsoAskReplies 合併記錄訊息與回答訊息：每則的快速回覆先拿掉；最後一則掛上「記錄訊息最後一則原本的快速回覆」
// （記錄沒有時最後一則也沒有）；總則數超過 alsoAskMaxMessages 只留前面的（記錄優先）.
func mergeAlsoAskReplies(record, answer []any) []any {
	var qr *models.QuickReply
	if n := len(record); n > 0 {
		qr = quickReplyOf(record[n-1])
	}
	out := make([]any, 0, len(record)+len(answer))
	for _, m := range record {
		out = append(out, withQuickReply(m, nil))
	}
	for _, m := range answer {
		out = append(out, withQuickReply(m, nil))
	}
	if len(out) > alsoAskMaxMessages {
		out = out[:alsoAskMaxMessages]
	}
	if len(out) == 0 {
		return out
	}
	out[len(out)-1] = withQuickReply(out[len(out)-1], qr)
	return out
}

// composeAlsoAsk 記錄又問：依序 ①以擷取 + 結果紀錄的 ctx 執行 record ②record 回 false 且沒回覆 → routeDeclined（交給問答）；
// 回 false 但已有回覆 → 原樣送出（不吞已產生的回覆）③標了不接問答 → 原樣送出記錄訊息 ④記完剩餘時間不夠問答 → 記錄訊息 + 固定句
// ⑤否則在剩餘時間內問答，兩段合併成同一次 Reply. 送出一律對原 ctx 恰一次 h.line.Reply（回覆不吃問答的時限）.
// record 由 T3a / T3b 提供，例：func(c context.Context) bool { return h.handleTextMeal(c, m.userID, m.text, m.replyToken, true) }.
func (h *WebhookHandler) composeAlsoAsk(ctx context.Context, m *textMessage, record func(context.Context) bool) routeOutcome {
	res := &recordResult{}
	rctx, rc := line.WithReplyCapture(context.WithValue(ctx, recordResultKey{}, res))
	handled := record(rctx)
	recorded := rc.Messages()
	if !handled && len(recorded) == 0 {
		return routeDeclined
	}
	res.mu.Lock()
	skip, kind := res.skip, assistant.RecordedNone
	if res.written {
		kind = res.kind
	}
	res.mu.Unlock()
	if !handled || skip != skipNone {
		h.sendAlsoAsk(ctx, m, recorded)
		return routeHandled
	}
	t, ok := ai.StageTimeout(ctx, assistantWorstCase, 0)
	if !ok || t < alsoAskMinAnswer {
		h.sendAlsoAsk(ctx, m, mergeAlsoAskReplies(recorded, []any{models.NewText(alsoAskLaterText)}))
		return routeHandled
	}
	actx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	actx, ac := line.WithReplyCapture(withoutSearchOffer(actx)) // [F1227-33] 合併回覆會拿掉回答的按鈕.
	h.answerWith(actx, m.userID, m.text, m.replyToken, assistant.Hints{EditTried: m.editTried, Recorded: kind})
	h.sendAlsoAsk(ctx, m, mergeAlsoAskReplies(recorded, ac.Messages()))
	return routeHandled
}

// sendAlsoAsk 把訊息以一次 Reply 送出；沒有訊息不呼叫.
func (h *WebhookHandler) sendAlsoAsk(ctx context.Context, m *textMessage, msgs []any) {
	if len(msgs) == 0 {
		return
	}
	_ = h.line.Reply(ctx, m.replyToken, msgs...)
}
