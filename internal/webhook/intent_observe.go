package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/reqid"
	"context"
	"log/slog"
	"sync"
	"time"
)

// AI 路徑的觀測 [F1204-27]：route 欄位的封閉值與「intent routed」那一行 INFO.

// route log 的封閉值；固定常數，不含使用者文字.
const (
	routeLogHandled  = "handled"  // 分派表的 handler 處理了
	routeLogDeclined = "declined" // handler 前置條件不成立，交給問答
	routeLogUnrouted = "unrouted" // 分派表查不到這個意圖，交給問答
	routeLogGate     = "gate"     // 反問卡閘門接手（出卡或直接問答）
)

// routeLogName [F1204-27] routeOutcome → route 欄位值；未知值一律當 declined（與 routeIntent 的 default 分支同語意）.
func routeLogName(o routeOutcome) string {
	switch o {
	case routeHandled:
		return routeLogHandled
	default:
		return routeLogDeclined
	}
}

// logIntentRouted [F1204-27] AI 判斷成功後恰一行 INFO：意圖、信心、分派結果、請求代號.
// NEVER 帶原文、userID、Args、Alt、AlsoAsk（規格 §6：log 只留封閉列舉）；req 是隨機請求代號，不從任何輸入推導.
func logIntentRouted(ctx context.Context, d *intent.Decision, route string) {
	slog.InfoContext(ctx, "intent routed", "intent", d.Intent, "confidence", d.Confidence, "route", route, reqid.Attr(ctx))
}

// intentFallbackSince [F1204-28] 計數的起算時間 ≈ 程序啟動（webhook 套件初始化時）；計數只在記憶體，重啟歸零，讀者不得把它當累計總量.
var intentFallbackSince = time.Now()

// intentFallbackReasons [F1204-28] 退路原因的唯一清單，直接引用 intent_handler.go 的常數（不另抄字串）.
var intentFallbackReasons = []string{
	fallbackDisabled, fallbackFixedCommand, fallbackBudget, fallbackAIQuota,
	fallbackDailyLimit, fallbackTimeout, fallbackUnavailable, fallbackInvalidOutput,
}

// intentFallbackCounts [F1204-28] 退路原因 → 次數；每個 WebhookHandler 一份，零值可用；鍵只來自 fallback 常數，不含任何使用者文字.
// 並發：同時處理多批事件，所有存取都持鎖.
type intentFallbackCounts struct {
	mu     sync.Mutex
	counts map[string]int64
}

// add [F1204-28] 這個原因多一次.
func (c *intentFallbackCounts) add(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil {
		c.counts = make(map[string]int64, len(intentFallbackReasons))
	}
	c.counts[reason]++
}

// snapshot [F1204-28] 複製一份：全部已知原因的鍵都在（沒發生 = 0），另外任何已計的其他鍵也帶出（新常數忘了進清單也看得到）.
func (c *intentFallbackCounts) snapshot() map[string]int64 {
	c.mu.Lock()
	out := make(map[string]int64, len(intentFallbackReasons))
	for _, r := range intentFallbackReasons {
		out[r] = 0
	}
	for k, v := range c.counts {
		out[k] = v
	}
	c.mu.Unlock()
	return out
}

// IntentFallbackCounts [F1204-28] 退路原因的累計（管理員統計經 user.IntentFallbackReader 讀它）：起算時間 + 每種原因的次數；重啟歸零.
func (h *WebhookHandler) IntentFallbackCounts() (since time.Time, counts map[string]int64) {
	return intentFallbackSince, h.fallbacks.snapshot()
}
