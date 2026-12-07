package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database/alertsub"
	"chatbot-go/internal/subscription"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"
)

// [F30-61] 意圖步驟的上限與時間預算.
const (
	// intentDailyLimit 每人每天可以問意圖 AI 的次數（每則非固定指令的打字訊息；快取命中不計）；預設 300（決策 2c44f4c4）.
	intentDailyLimit = 300
	// intentTimeoutDefault [F1204-08] 分類階段逾時上限的預設（limits.intent_timeout_seconds 未設時）.
	intentTimeoutDefault = 5 * time.Second
	// assistantWorstCase 之後的問答最久要多久（對照 assistant.answerTimeout = 40 秒）；分類與修改規劃器階段都把它當 reserveAfter.
	assistantWorstCase = 40 * time.Second
	// maxListedRegions 「我開了什麼」最多列出幾個地區，其餘寫「等 N 個地區」.
	maxListedRegions = 10
	// intentCloseLabel 關閉確認卡唯一的按鈕.
	intentCloseLabel = "確認關閉"
)

// 分類走不下去、改走退路的原因（log 的 fallback 欄位）；固定常數，不含使用者文字.
const (
	fallbackDisabled     = "disabled"       // 分類器 nil（AI 未設定）
	fallbackFixedCommand = "fixed_command"  // 程式產生的固定指令沒被處理：不送 AI，走退路
	fallbackBudget       = "budget"         // 剩餘時間不足（ai.StageTimeout）
	fallbackAIQuota      = "ai_quota"       // 這則訊息的 AI 額度用完
	fallbackDailyLimit   = "daily_limit"    // 每人每日額度用完
	fallbackTimeout      = "timeout"        // 分類階段逾時
	fallbackUnavailable  = "unavailable"    // 全部供應商失敗或冷卻
	fallbackInvalidOuput = "invalid_output" // 輸出不合格式
)

// IntentClassifier 判斷訊息意圖（*intent.Classifier 實作）；webhook 只依賴這一個方法，測試用假物件.
type IntentClassifier interface {
	Classify(ctx context.Context, text string, hints intent.Hints) (intent.Decision, error)
}

// WithIntent [F30-61] 啟用聊天意圖判斷；不呼叫（或傳 nil）時 AI 步驟一律走退路，等於 AI 停用.
func (h *WebhookHandler) WithIntent(c IntentClassifier) *WebhookHandler {
	h.intent = c
	return h
}

// classifyIntent [F1204-04] 叫分類器前的守門與分類本身；回傳 fallback 非空 = 這則訊息改走退路（原因寫 log、不回錯誤給使用者）.
// 順序：分類器 nil → 固定指令 → 同句快取（命中直接用，不扣額度）→ 剩餘時間（ai.StageTimeout，不夠就退路）→ 這則訊息的 AI 額度
// → 每日額度（真的要叫 AI 才計次）→ Classify.
func (h *WebhookHandler) classifyIntent(ctx context.Context, m *textMessage) (out intent.Decision, fallback string) {
	if h.intent == nil {
		return out, fallbackDisabled
	}
	if m.fixedCommand {
		return out, fallbackFixedCommand
	}
	hints := h.intentHints(ctx, m)
	// 分類取決於對話（上一輪助理提議改紀錄）的訊息不進快取：同一句「好」在別的情境結果不同.
	cacheable := hints == (intent.Hints{})
	if cacheable {
		if res, hit := h.lookupIntentCache(ctx, m.text); hit {
			slog.Info("intent classified", "intent", res.Intent, "confidence", res.Confidence, "cache", true)
			return res, ""
		}
	}
	// 分類階段上限 = 設定值（預設 5 秒），之後的問答預留 40 秒、回覆再留 4 秒.
	timeout, ok := ai.StageTimeout(ctx, h.limits.intentTimeout(), assistantWorstCase)
	if !ok {
		return out, fallbackBudget
	}
	// [F36-01] 這則訊息的 AI 額度（問答前最多 2 次）用完：靜默走退路，且不先扣每日計數.
	if !ai.CanSpend(ctx, false) {
		return out, fallbackAIQuota
	}
	// 真的要呼叫 AI 之前才計次；額度用完靜默走退路.
	if !h.withinDailyLimit(ctx, "intent:count", m.userID, h.limits.intent()) {
		return out, fallbackDailyLimit
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	res, err := h.intent.Classify(cctx, m.text, hints)
	if err != nil {
		// [F30-63] log 只記失敗類別，不記訊息、地名或 userID.
		reason := fallbackInvalidOuput
		switch {
		case cctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
			reason = fallbackTimeout
		case errors.Is(err, intent.ErrUnavailable):
			reason = fallbackUnavailable
		}
		slog.Warn("intent classify failed", "reason", reason, "latency_ms", time.Since(start).Milliseconds())
		return out, reason
	}
	slog.Info("intent classified", "intent", res.Intent, "confidence", res.Confidence, "provider", res.Provider, "model", res.Model,
		"latency_ms", time.Since(start).Milliseconds())
	if cacheable {
		h.storeIntentCache(ctx, m.text, &res)
	}
	return res, ""
}

// intentHints [F1204-04] 送進分類器的封閉旗標：只有「上一輪助理剛提議改紀錄、這一句是肯定短句」；不送 userID、紀錄、對話歷史.
func (h *WebhookHandler) intentHints(ctx context.Context, m *textMessage) intent.Hints {
	return intent.Hints{
		LastTurnOfferedEdit: isAffirmative(m.text) && h.assistant != nil && h.assistant.LastTurnOfferedEdit(ctx, m.userID),
	}
}

// routeIntent [F1204-04] 分類成功後的唯一分派：查分派表；handler 回 Declined（前置條件不成立）→ false 交給問答，絕不回 legacy.
func (h *WebhookHandler) routeIntent(ctx context.Context, m *textMessage, res *intent.Decision) bool {
	route, ok := intentRoutes[res.Intent]
	if !ok || route.Handle == nil {
		return false
	}
	switch route.Handle(h, ctx, m, res) {
	case routeHandled:
		return true
	default: // routeDeclined
		return false
	}
}

// subscriptionItem 傳訊者的某一種訂閱；沒有這筆或 Enabled=false 都算沒開. 讀取失敗回 err（呼叫端不得當成沒開）.
func (h *WebhookHandler) subscriptionItem(ctx context.Context, userID, alertType string) (item subscription.Item, on bool, err error) {
	items, err := h.subscriptions().List(ctx, userID)
	if err != nil {
		return subscription.Item{}, false, err
	}
	for _, it := range items {
		if it.AlertType == alertType {
			return it, it.Enabled, nil
		}
	}
	return subscription.Item{}, false, nil
}

// intentList [F30-62] 「我現在開了什麼通知」：固定樣板列出傳訊者的訂閱，只讀不寫.
func (h *WebhookHandler) intentList(ctx context.Context, m *textMessage) bool {
	items, err := h.subscriptions().List(ctx, m.userID)
	if err != nil {
		// 讀不到不能回「未開啟」，交給後面的問答.
		slog.Error("intent list subscriptions", "error", redact.Error(err))
		return false
	}
	weatherOn, quakeOn := false, false
	var regions []string
	for _, it := range items {
		switch {
		case it.AlertType == alertsub.TypeWeatherWarning && it.Enabled:
			weatherOn, regions = true, it.Regions
		case it.AlertType == alertsub.TypeEarthquakeTsunami && it.Enabled:
			quakeOn = true
		}
	}
	var b strings.Builder
	b.WriteString("目前的通知設定：\n天氣特報：")
	var buttons []models.QuickReplyItem
	if weatherOn {
		b.WriteString("已開啟（地區：" + listRegions(regions) + "）")
		buttons = append(buttons, models.MessageItem(truncateLabel("關閉天氣特報", maxQuickReplyLabelLen), keywordWeatherWarningOff))
	} else {
		b.WriteString("未開啟")
		buttons = append(buttons, models.MessageItem(truncateLabel("開啟天氣特報", maxQuickReplyLabelLen), keywordWeatherWarningOn))
	}
	b.WriteString("\n地震海嘯警告：")
	if quakeOn {
		b.WriteString("已開啟")
		buttons = append(buttons, models.MessageItem(truncateLabel("關閉地震海嘯警告", maxQuickReplyLabelLen), keywordQuakeOff))
	} else {
		b.WriteString("未開啟")
		buttons = append(buttons, models.MessageItem(truncateLabel("開啟地震海嘯警告", maxQuickReplyLabelLen), keywordQuakeOn))
	}
	_ = h.line.ReplyText(ctx, m.replyToken, b.String(), buttons...)
	return true
}

// listRegions 地區清單；太多時只列前幾個.
func listRegions(regions []string) string {
	if len(regions) <= maxListedRegions {
		return strings.Join(regions, "、")
	}
	return strings.Join(regions[:maxListedRegions], "、") + fmt.Sprintf(" 等 %d 個地區", len(regions))
}

// intentConfirmClose [F30-62] 關閉類：先讀狀態；沒開就說沒開，有開就出確認卡，不寫入.
// 確認卡只有一個快速回覆，文字就是固定的關閉指令，按下去由既有的關閉指令處理（不再叫 AI）.
func (h *WebhookHandler) intentConfirmClose(ctx context.Context, m *textMessage, alertType string) bool {
	item, on, err := h.subscriptionItem(ctx, m.userID, alertType)
	if err != nil {
		slog.Error("intent read subscription", "alertType", alertType, "error", redact.Error(err))
		return false
	}
	name, command, prompt := "地震海嘯警告", keywordQuakeOff, "要關閉地震海嘯警告通知嗎？"
	if alertType == alertsub.TypeWeatherWarning {
		name, command, prompt = "天氣特報", keywordWeatherWarningOff, "要關閉天氣特報通知嗎？"
		if on {
			prompt += "目前訂閱的地區：" + listRegions(item.Regions) + "，關閉後這些地區都會取消。"
		}
	}
	if !on {
		_ = h.line.ReplyText(ctx, m.replyToken, "目前沒有開啟"+name)
		return true
	}
	_ = h.line.ReplyText(ctx, m.replyToken, prompt,
		models.MessageItem(truncateLabel(intentCloseLabel, maxQuickReplyLabelLen), command))
	return true
}

// intentWeatherQuery [F30-62] weather_query：地名必須是傳訊者原文的子字串、2~50 字；走精確 → 模糊 → 地名服務.
// 查不到回 false（交給問答），這一步不回「找不到」.
func (h *WebhookHandler) intentWeatherQuery(ctx context.Context, m *textMessage, place string) bool {
	// [F302-01] 與 router.go 對原文的轉換相同（臺→台），否則 AI 回「臺北」時比不上已轉換的 m.text.
	place = strings.ReplaceAll(strings.TrimSpace(place), "臺", "台")
	n := utf8.RuneCountInString(place)
	if n < minPlaceQueryRunes || n > maxPlaceQueryRunes || !strings.Contains(m.text, place) {
		return false
	}
	// [F30-66][F38-03] 只有 AI 抽出（且是原文子字串）的地名才送地名服務；用 geocodeExtracted（唯一且非公車站直接回天氣）；單打短句原文一律不送地名服務 [F1204-09].
	return h.replyWeatherQuery(ctx, m.userID, place, m.replyToken, geocodeExtracted)
}
