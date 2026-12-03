package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"strings"
)

// DescribeForAnalysis [F1203-45] 分析追問用的明細：DescribeWithDetails 的格式再加重量，「名稱 N組×R下 @W 公斤」；
// 沒有重量（0）的動作不印重量；單邊動作維持「左右各N組」；括號內同樣最多 120 字，超過以「…」收尾、不切半個字.
// 另寫一支而不改 DescribeWithDetails：寫入路徑回覆與 F1203-09 的既有測試都不動.
// 動作文字沿用 detailItem，並行改動計時動作字面（「棒式 30秒」）時這裡自動跟上.
func DescribeForAnalysis(w *workout.Workout) string {
	desc := Describe(w)
	if len(w.Details) == 0 {
		return desc
	}
	items := make([]string, len(w.Details))
	for i := range w.Details {
		e := &w.Details[i]
		items[i] = detailItem(e)
		if e.WeightKG > 0 {
			items[i] += " @" + num(e.WeightKG) + " 公斤"
		}
	}
	inner := strings.Join(items, "、")
	if r := []rune(inner); len(r) > maxDetailRunes {
		inner = string(r[:maxDetailRunes-1]) + "…"
	}
	return desc + "（" + inner + "）"
}
