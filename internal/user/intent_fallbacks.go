package user

import (
	"sort"
	"time"
)

// IntentFallbackReader [F1204-28] 聊天意圖「AI 先判斷」退路原因的累計讀取器（由 webhook.WebhookHandler 實作）：
// 只有一個唯讀方法，用內建型別回傳，user 與 webhook 互不 import. since = 計數起算時間（重啟歸零）.
type IntentFallbackReader interface {
	IntentFallbackCounts() (since time.Time, counts map[string]int64)
}

// WithIntentFallbacks [F1204-28] 接上退路計數讀取器；不接（或傳 nil）時統計回應省略 intentFallbacks 區塊.
func (h *UserHandler) WithIntentFallbacks(r IntentFallbackReader) *UserHandler {
	h.fallbacks = r
	return h
}

// intentFallbackStats [F1204-28] 回應專用型別：只有起算時間與每種原因的累計，不含 userID、原文、args.
type intentFallbackStats struct {
	Since    time.Time     `json:"since"`
	ByReason []reasonCount `json:"byReason"`
}

type reasonCount struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

// intentFallbackBlock [F1204-28] 退路原因區塊；沒接讀取器時回 nil（省略整個 intentFallbacks 鍵）.
// since 轉 UTC；byReason 依 reason 字串升冪（不信任 map 順序）.
func (h *UserHandler) intentFallbackBlock() *intentFallbackStats {
	if h.fallbacks == nil {
		return nil
	}
	since, counts := h.fallbacks.IntentFallbackCounts()
	block := &intentFallbackStats{Since: since.UTC(), ByReason: make([]reasonCount, 0, len(counts))}
	for reason, n := range counts {
		block.ByReason = append(block.ByReason, reasonCount{Reason: reason, Count: n})
	}
	sort.Slice(block.ByReason, func(i, j int) bool { return block.ByReason[i].Reason < block.ByReason[j].Reason })
	return block
}
