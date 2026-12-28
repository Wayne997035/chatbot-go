package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/weather"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"
)

// 自由問答設定.
const (
	keywordAsk = "問 AI"
	// questionDailyLimit 每人每天的問答次數上限，保護付費額度.
	questionDailyLimit = 50
	// maxMealLogButtonRunes 超過這個長度不是單一食物名稱，不提供「記成一餐」.
	maxMealLogButtonRunes = 30
	// qaFailedMessage [F36-01] 問答失敗的固定句（決策 5a5e4826）.
	qaFailedMessage = "這則我沒看懂，可以換個說法嗎？"
)

var askAliases = map[string]bool{keywordAsk: true, "問AI": true, "問ai": true, "問 ai": true}

// askPrefixes 以這些開頭的訊息直接當成問題.
var askPrefixes = []string{"問 ", "問：", "問:"}

// WithAssistant 啟用自由問答與地點記憶；兩者都可為 nil.
func (h *WebhookHandler) WithAssistant(a *assistant.Assistant, locations *weather.UserLocations) *WebhookHandler {
	h.assistant = a
	h.locations = locations
	// [F33-26] *assistant.Assistant 同時是修改規劃器；a 為 nil 時不能設（nil 指標放進介面不等於 nil 介面，功能會誤判為啟用而 panic）.
	if a != nil {
		h.editPlanner = a
	}
	return h
}

func askQuickReplies() []models.QuickReplyItem {
	return []models.QuickReplyItem{
		models.MessageItem("今天還能吃多少？", "今天還能吃多少？"),
		models.MessageItem("晚餐吃什麼好？", "晚餐吃什麼比較好？"),
		models.MessageItem("今天適合跑步嗎？", "今天適合跑步嗎？"),
	}
}

// handleAskKeyword 處理「問 AI」按鈕與「問 xxx」；回傳 true 表示已處理.
func (h *WebhookHandler) handleAskKeyword(ctx context.Context, userID, text, replyToken string) bool {
	if askAliases[text] {
		if h.assistant == nil {
			_ = h.line.ReplyText(ctx, replyToken, "AI 問答目前未啟用", weatherQuickReplies()...)
			return true
		}
		_ = h.line.ReplyText(ctx, replyToken, "想問什麼都可以直接打字問我，例如飲食、運動或天氣 😊", askQuickReplies()...)
		return true
	}
	for _, p := range askPrefixes {
		if q, ok := strings.CutPrefix(text, p); ok && strings.TrimSpace(q) != "" {
			h.answer(ctx, userID, q, replyToken, false) // [F34-04] 「問 …」是客人明說要問，沒有叫過修改規劃器
			return true
		}
	}
	return false
}

// answer 交給 AI 回答；沒有啟用時回覆查無地點（原本的行為）.
// [F34-04] editTried = 這則訊息已叫過修改規劃器、沒有出確認卡；轉成問答的結構訊號，讓模型知道「沒有改到任何紀錄」.
func (h *WebhookHandler) answer(ctx context.Context, userID, question, replyToken string, editTried bool) {
	h.answerWith(ctx, userID, question, replyToken, assistant.Hints{EditTried: editTried})
}

// answerWith [F1204-21] answer 的本體，結構訊號整包由呼叫端帶入（記錄又問帶 Recorded）；回覆走 h.line.Reply*，
// 合併回覆時由 composeAlsoAsk 用回覆擷取 ctx 呼叫它，不另寫第二份問答流程.
func (h *WebhookHandler) answerWith(ctx context.Context, userID, question, replyToken string, hints assistant.Hints) {
	if h.assistant == nil {
		// [F38-04] AI 關閉的固定句：查不到請改打所在鄉鎮區或傳送位置（F38-10）；整句由 TestNoAssistantFallbackNamesDirectPlacesAndWeatherWord 釘住.
		_ = h.line.ReplyText(ctx, replyToken, "找不到「"+question+"」的天氣資料，請改打所在鄉鎮區（如：大安區）或直接傳送位置"+sexHint(ctx),
			append(h.placeWeatherButtons(ctx, question), weatherQuickReplies()...)...) // [F1215-68]
		return
	}
	limit := h.limits.question() // [F1203-24]
	if !h.withinDailyLimit(ctx, "qa:count", userID, limit) {
		_ = h.line.ReplyText(ctx, replyToken, fmt.Sprintf("今天的 AI 問答已達 %d 次上限，明天再來喔！", limit))
		return
	}
	if err := h.line.StartLoading(ctx, userID, loadingSeconds); err != nil {
		slog.Debug("start loading animation", "error", err)
	}
	reply, err := h.assistant.AnswerWith(ctx, userID, question, hints)
	if err != nil {
		// [F36-01] 問答失敗（含額度用完沒重試）一律這句固定句，不外洩錯誤.
		_ = h.line.ReplyText(ctx, replyToken, qaFailedMessage, weatherQuickReplies()...)
		return
	}
	// [F1227-33] 先決定要不要出上網查按鈕；沒出按鈕就不動首次說明旗標.
	nonce, note := h.stashSearch(ctx, userID, question, reply), ""
	if nonce != "" {
		note = h.searchNotice(ctx, userID)
	}
	// [F24-64] 問答是在刪除資料之前送出、刪除後才完成：Answer 已寫入的問答紀錄要清掉，也不回答案
	// [F291-07] 先補刪、再依結果回覆（補刪失敗回 eraseFailedMessage，不能先回「已刪除」再去刪）.
	if erased, undoErr := h.recheckAfterWrite(ctx, userID, func(cctx context.Context) error {
		return joinUndo(cctx,
			func(c context.Context) error { return h.assistant.Forget(c, userID) },
			func(c context.Context) error { return h.search.forget(c, userID) })
	}); erased {
		h.replyErasedAfterWrite(ctx, replyToken, undoErr)
		return
	}
	text := reply.Text + sexHint(ctx) // [F1208-95] 性別被拒寫時附設定提示
	if note != "" {
		text += "\n\n" + note
	}
	h.sendAnswer(ctx, userID, replyToken, text, nonce, h.answerQuickReplies(ctx, question, reply))
}

// answerQuickReplies 只說了一樣食物（「牛肉麵」）時多一個「記成一餐」，點了就直接記錄；
// [F1215-68] 句中提到地點且看得出跟天氣有關（「我在內湖 體溫幾度」「那士林呢」）時，最前面加「查○○天氣」按鈕.
func (h *WebhookHandler) answerQuickReplies(ctx context.Context, question string, reply *assistant.Reply) []models.QuickReplyItem {
	// [F1203-44] 反問（想分析哪一部分？）只回程式組好的選項，不附「今日統計」與「記成一餐」.
	if len(reply.Options) > 0 {
		items := make([]models.QuickReplyItem, 0, len(reply.Options))
		for _, o := range reply.Options {
			items = append(items, models.MessageItem(truncateLabel(o.Label, maxQuickReplyLabelLen), o.Text))
		}
		return items
	}
	places := h.placeWeatherButtons(ctx, question)
	items := statsQuickReplies()[:3]
	question = assistant.CleanQuestion(question)
	if reply.MentionsFood && h.nutrition != nil && h.mealRepo != nil && question != "" &&
		utf8.RuneCountInString(question) <= maxMealLogButtonRunes && !nutrition.LooksLikeQuestion(question) {
		return append(append(places, models.MessageItem("🍽 記成一餐", mealLogText(question))), items[:2]...)
	}
	return append(places, items...)
}

// placeWeatherButtons [F1215-68] 句中提到、但這次沒回天氣的地點：每個一個「查○○天氣」按鈕，按下去送出 縣市 + 鄉鎮全名
// （只有地名的訊息不經 AI 直接回天氣，F1215-60）. 讀不到官方清單時不附.
func (h *WebhookHandler) placeWeatherButtons(ctx context.Context, question string) []models.QuickReplyItem {
	if h.weatherRepo == nil {
		return nil
	}
	candidates, err := h.weatherRepo.FindAllDistricts(ctx)
	if err != nil {
		return nil
	}
	var items []models.QuickReplyItem
	for _, e := range weather.ButtonPlaces(assistant.CleanQuestion(question), candidates) { // 與問答背景行同一支、同一份輸入
		items = append(items, models.MessageItem(truncateLabel("查"+weather.PlaceLabel(e)+"天氣", maxQuickReplyLabelLen), weather.PlaceQueryText(e)))
	}
	return items
}
