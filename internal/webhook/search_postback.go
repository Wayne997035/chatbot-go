package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/assistant/recordedit"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/reqid"
	"chatbot-go/internal/weather"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	searchPostbackPrefix = "ws1:"
	searchButtonLabel    = "上網查這題"

	// searchCallTimeout [F1227-37] 一次查詢最多用的時間.
	searchCallTimeout = 45 * time.Second
	// searchMinRemaining [F1227-37] 事件剩下的時間排不出這麼多就不查、不計數.
	searchMinRemaining = 15 * time.Second
	// searchLoadingSeconds 「輸入中」動畫秒數（LINE 限 5 的倍數，最多 60）.
	searchLoadingSeconds = 50

	searchDisabledMessage = "上網查目前沒有開放。"
	searchExpiredMessage  = "這個按鈕已經用過或過期了；剛按過的話請等一下結果，否則請再問一次。"
	// searchUnavailableMessage 按鈕按過就會消失，要重來只能把問題再問一次.
	searchUnavailableMessage = "上網查暫時失敗了，請晚一點把問題再問一次。"
	searchUserLimitMessage   = "今天的上網查已達 %d 次上限，明天再來喔！"
	searchTotalLimitMessage  = "今天大家的上網查次數用完了，明天再試。"
	searchNoticeMessage      = "上網查只會把你這一句問題送給 AI 供應商，每天最多 %d 次。"
)

// SearchConfig [F1227-41] 上網查的接線設定.
type SearchConfig struct {
	Enabled      bool
	OwnerUserIDs []string
	MaxUses      int
	Redis        *redis.Client // 可為 nil（暫存放本機）
}

// searchFeature 上網查的設定與暫存；功能關閉時仍建立，刪除資料才清得到先前留下的 key.
type searchFeature struct {
	enabled bool
	owners  map[string]bool
	maxUses int
	store   *searchStore
}

// forget [F1227-39] 清掉該使用者的暫存與首次說明旗標；f 為 nil 回 nil.
func (f *searchFeature) forget(ctx context.Context, userID string) error {
	if f == nil {
		return nil
	}
	return f.store.forget(ctx, userID)
}

// WithSearch [F1227-41] 接上上網查；實際開啟還需要有問答（assistant）.
func (h *WebhookHandler) WithSearch(c SearchConfig) *WebhookHandler {
	owners := make(map[string]bool, len(c.OwnerUserIDs))
	for _, id := range c.OwnerUserIDs {
		owners[id] = true
	}
	h.search = &searchFeature{enabled: c.Enabled, owners: owners, maxUses: c.MaxUses, store: newSearchStore(c.Redis)}
	return h
}

// searchOpen 上網查目前是否開啟.
func (h *WebhookHandler) searchOpen() bool {
	return h.search != nil && h.search.enabled && h.assistant != nil
}

// SearchWiring [F1227-41] 接線測試用：問答是否會出按鈕；開啟時另回一次查詢次數、站主人數與暫存有沒有接上 Redis.
func (h *WebhookHandler) SearchWiring() (offer bool, maxUses, owners int, shared bool) {
	offer = h.assistant.SearchOfferEnabled()
	if !h.searchOpen() {
		return offer, 0, 0, false
	}
	return offer, h.search.maxUses, len(h.search.owners), h.search.store.rdb != nil
}

// searchUserLimit [F1227-36] 這位使用者的每日上限.
func (h *WebhookHandler) searchUserLimit(userID string) int64 {
	if h.search.owners[userID] {
		return h.limits.searchOwner()
	}
	return h.limits.search()
}

type noSearchOfferKey struct{}

// withoutSearchOffer [F1227-33] 回覆的按鈕會被拿掉的路徑：不出上網查按鈕，也不留暫存、不花掉首次說明.
func withoutSearchOffer(ctx context.Context) context.Context {
	return context.WithValue(ctx, noSearchOfferKey{}, true)
}

// stashSearch [F1227-33] 要出按鈕時存下問題並回傳 nonce；不出按鈕回空字串.
func (h *WebhookHandler) stashSearch(ctx context.Context, userID, question string, reply *assistant.Reply) string {
	if !h.searchOpen() || !reply.OfferSearch || weather.MentionsWeather(question) || ctx.Value(noSearchOfferKey{}) != nil {
		return ""
	}
	question = assistant.CleanQuestion(question)
	if question == "" {
		return ""
	}
	nonce, err := recordedit.NewNonce()
	if err != nil {
		slog.Warn("search button nonce", "error", redact.Error(err))
		return ""
	}
	if !h.search.store.put(ctx, userID, nonce, question, h.dailyNow()) {
		return ""
	}
	return nonce
}

// searchNotice [F1227-38] 第一次出按鈕附的說明；之後回空字串.
func (h *WebhookHandler) searchNotice(ctx context.Context, userID string) string {
	if !h.search.store.firstTime(ctx, userID) {
		return ""
	}
	return fmt.Sprintf(searchNoticeMessage, h.searchUserLimit(userID))
}

// sendAnswer [F1227-33] 送出問答回覆；nonce 非空時上網查按鈕放第一顆. 沒送達就當作沒出過按鈕.
func (h *WebhookHandler) sendAnswer(
	ctx context.Context, userID, replyToken, text, nonce string, items []models.QuickReplyItem,
) {
	if nonce != "" {
		button := models.PostbackItem(searchButtonLabel, searchPostbackPrefix+nonce, searchButtonLabel)
		items = append([]models.QuickReplyItem{button}, items...)
	}
	if err := h.line.ReplyText(ctx, replyToken, text, items...); err == nil || nonce == "" {
		return
	}
	// [F1227-38] 事件的 ctx 到期可能正是送不出去的原因，清除不能跟著它取消.
	cctx, cancel := erasureOpCtx(ctx)
	defer cancel()
	if err := h.search.forget(cctx, userID); err != nil {
		slog.Warn("forget undelivered search offer", "error", redact.Error(err))
	}
}

// parseSearchPostback [F1227-35] ws1: 加合法的 nonce 才認.
func parseSearchPostback(data string) (string, bool) {
	nonce, ok := strings.CutPrefix(data, searchPostbackPrefix)
	return nonce, ok && recordedit.ValidNonce(nonce)
}

// handleSearchPostback [F1227-35] 按下上網查按鈕. 步驟順序固定：取出暫存之後才計數，個人上限之後才算全站.
func (h *WebhookHandler) handleSearchPostback(ctx context.Context, event *models.Event, nonce string) {
	userID, replyToken := event.Source.UserID, event.ReplyToken
	h.clearPickState(ctx, userID)
	if !h.searchOpen() {
		_ = h.line.ReplyText(ctx, replyToken, searchDisabledMessage)
		return
	}
	if h.blockedByErasure(ctx, userID, replyToken) {
		return
	}
	question, found, err := h.search.store.take(ctx, userID, nonce, h.dailyNow())
	if err != nil {
		slog.Warn("pending search take failed", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, replyToken, searchUnavailableMessage)
		return
	}
	if !found {
		_ = h.line.ReplyText(ctx, replyToken, searchExpiredMessage)
		return
	}
	if left, ok := ai.StageTimeout(ctx, searchCallTimeout, 0); !ok || left < searchMinRemaining {
		_ = h.line.ReplyText(ctx, replyToken, searchUnavailableMessage)
		return
	}
	if refusal := h.chargeSearch(ctx, userID); refusal != "" {
		_ = h.line.ReplyText(ctx, replyToken, refusal)
		return
	}
	h.runSearch(ctx, userID, replyToken, question)
}

// chargeSearch [F1227-36] 記一次查詢次數；可以查回空字串，否則回要送給使用者的固定句.
func (h *WebhookHandler) chargeSearch(ctx context.Context, userID string) string {
	limit := h.searchUserLimit(userID)
	ok, err := h.underSearchLimit(ctx, "search:count", userID, limit)
	if err == nil && !ok {
		return fmt.Sprintf(searchUserLimitMessage, limit)
	}
	if err == nil {
		ok, err = h.underSearchLimit(ctx, "search:total", "all", h.limits.searchTotal())
	}
	switch {
	case err != nil:
		slog.Warn("search limiter unavailable", "error", redact.Error(err))
		return searchUnavailableMessage
	case !ok:
		return searchTotalLimitMessage
	default:
		return ""
	}
}

// underSearchLimit [F1227-36] 同 withinDailyLimit 的計數，但有設定 Redis 而計不出來時回錯：上網查花錢，不退到行程內計數.
func (h *WebhookHandler) underSearchLimit(ctx context.Context, kind, userID string, limit int64) (bool, error) {
	key := kind + ":" + userID + ":" + h.dailyNow().In(nutrition.Taipei).Format("20060102")
	if h.limiter == nil {
		return underDailyLimit(ctx, kind, userID, h.daily.Incr(key, dailyLimitTTL), limit), nil
	}
	lctx, cancel := context.WithTimeout(ctx, dailyLimiterTimeout)
	defer cancel()
	pipe := h.limiter.TxPipeline()
	incr := pipe.Incr(lctx, key)
	pipe.Expire(lctx, key, dailyLimitTTL)
	if _, err := pipe.Exec(lctx); err != nil {
		return false, fmt.Errorf("count search: %w", err)
	}
	return underDailyLimit(ctx, kind, userID, incr.Val(), limit), nil
}

// runSearch [F1227-40] 查一次，結果只當文字送出：不附按鈕、不寫任何資料.
func (h *WebhookHandler) runSearch(ctx context.Context, userID, replyToken, question string) {
	if err := h.line.StartLoading(ctx, userID, searchLoadingSeconds); err != nil {
		slog.Debug("start loading animation", "error", err)
	}
	// 「輸入中」可能很慢：送出之後才算剩下的時間，查完仍來得及回覆.
	timeout, _ := ai.StageTimeout(ctx, searchCallTimeout, 0)
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply := h.assistant.Search(sctx, userID, question, h.search.maxUses)
	slog.Info("search postback answered", "searched", reply.Searched, "user_hash", userHash(userID), reqid.Attr(ctx))
	// [F1227-39] 查詢中刪除了資料：清掉剛寫入的問答紀錄，不送答案.
	if h.guardAfterWrite(ctx, userID, replyToken, func(cctx context.Context) error {
		return h.assistant.Forget(cctx, userID)
	}) {
		return
	}
	_ = h.line.ReplyText(ctx, replyToken, reply.Text)
}
