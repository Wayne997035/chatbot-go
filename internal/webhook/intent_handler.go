package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/reqid"
	"context"
	"errors"
	"log/slog"
	"time"
)

// [F30-61] 意圖步驟的上限與時間預算.
const (
	// intentDailyLimit 每人每天可以問意圖 AI 的次數（每則非固定指令的打字訊息；快取命中不計）；預設 300（決策 2c44f4c4）.
	intentDailyLimit = 300
	// intentTimeoutDefault [F1204-08] 分類階段逾時上限的預設（limits.intent_timeout_seconds 未設時）.
	intentTimeoutDefault = 5 * time.Second
	// assistantWorstCase 之後的問答最久要多久（對照 assistant.answerTimeout = 40 秒）；分類與修改規劃器階段都把它當 reserveAfter.
	assistantWorstCase = 40 * time.Second
)

// 分類走不下去、改走退路的原因（log 的 fallback 欄位）；固定常數，不含使用者文字.
const (
	fallbackDisabled      = "disabled"       // 分類器 nil（AI 未設定）
	fallbackFixedCommand  = "fixed_command"  // 程式產生的固定指令沒被處理：不送 AI，走退路
	fallbackBudget        = "budget"         // 剩餘時間不足（ai.StageTimeout）
	fallbackAIQuota       = "ai_quota"       // 這則訊息的 AI 額度用完
	fallbackDailyLimit    = "daily_limit"    // 每人每日額度用完
	fallbackTimeout       = "timeout"        // 分類階段逾時
	fallbackUnavailable   = "unavailable"    // 全部供應商失敗或冷卻
	fallbackInvalidOutput = "invalid_output" // 輸出不合格式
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
			// [F1204-27] 補 req：同一則訊息的 AI 路徑 log 與 text message handled 串得起來.
			slog.InfoContext(ctx, "intent classified", "intent", res.Intent, "confidence", res.Confidence, "cache", true, reqid.Attr(ctx))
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
		reason := fallbackInvalidOutput
		switch {
		case cctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
			reason = fallbackTimeout
		case errors.Is(err, intent.ErrUnavailable):
			reason = fallbackUnavailable
		}
		// [F1204-27] 補 req（用外層 ctx，cctx 只管分類逾時）.
		slog.WarnContext(ctx, "intent classify failed", "reason", reason, "latency_ms", time.Since(start).Milliseconds(), reqid.Attr(ctx))
		return out, reason
	}
	// [F1204-27] 補 req.
	slog.InfoContext(ctx, "intent classified", "intent", res.Intent, "confidence", res.Confidence,
		"provider", res.Provider, "model", res.Model, "latency_ms", time.Since(start).Milliseconds(), reqid.Attr(ctx))
	if cacheable {
		h.storeIntentCache(ctx, m.text, &res)
	}
	return res, ""
}

// intentHints [F1204-04] 送進分類器的封閉旗標：「上一輪助理剛提議改紀錄、這一句是肯定短句」與 [F1215-67]「上一輪剛回天氣」；
// 不送 userID、紀錄、對話歷史.
func (h *WebhookHandler) intentHints(ctx context.Context, m *textMessage) intent.Hints {
	hints := intent.Hints{
		LastTurnOfferedEdit: isAffirmative(m.text) && h.assistant != nil && h.assistant.LastTurnOfferedEdit(ctx, m.userID),
		AfterWeather:        m.afterWeather,
	}
	if p := m.pending; p != nil { // [F1225-80] 指標欄位讓這則不讀也不寫分類快取.
		hints.Pending = &intent.PendingHint{Text: p.text, Question: p.question, Options: p.options}
	}
	return hints
}

// routeIntent [F1204-04] 分類成功後的唯一分派：查分派表；handler 回 Declined（前置條件不成立）→ false 交給問答，絕不回 legacy.
func (h *WebhookHandler) routeIntent(ctx context.Context, m *textMessage, res *intent.Decision) bool {
	route, ok := intentRoutes[res.Intent]
	if !ok || route.Handle == nil {
		logIntentRouted(ctx, res, routeLogUnrouted) // [F1204-27]
		return false
	}
	m.fromRoute = true
	outcome := route.Handle(h, ctx, m, res)
	logIntentRouted(ctx, res, routeLogName(outcome)) // [F1204-27]
	switch outcome {
	case routeHandled:
		return true
	default: // routeDeclined
		return false
	}
}
