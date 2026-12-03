package webhook

import (
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"log/slog"
)

// writeWorkoutRecord [F1203-16] 所有運動寫入路徑（規則、截圖、確認句、重訓 AI、重訓組數退路）共用的寫入段，順序固定：
// blockedByErasure → Insert → guardAfterWrite（只補刪這次寫的 w.ID）→ 失敗回覆 → 今日合計 → 快速回覆.
// compose 吃今日合計大卡（讀不到時為負值，見 [F1203-21]）並回覆文；呼叫端只保留各自的數值檢查與 Workout 組裝.
func (h *WebhookHandler) writeWorkoutRecord(
	ctx context.Context, userID, replyToken string, w *workout.Workout, compose func(todayBurned float64) string,
) {
	if h.blockedByErasure(ctx, userID, replyToken) {
		return
	}
	err := h.workoutRepo.Insert(ctx, w)
	// [F291-04] 寫後再查（回錯也查）：只補刪這次寫的那筆（Insert 在寫入前就設好 ID），刪除後新送的運動不受影響.
	if h.guardAfterWrite(ctx, userID, replyToken, func(cctx context.Context) error {
		_, delErr := h.workoutRepo.DeleteByID(cctx, userID, w.ID)
		return delErr
	}) {
		return
	}
	if err != nil {
		slog.Error("save workout", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, replyToken, "記錄失敗，請稍後再試")
		return
	}
	todayBurned, known := h.todayBurnedTotal(ctx, userID)
	if !known {
		todayBurned = -1 // [F1203-21] 約定：負值 = 今日合計讀不到，回覆整行不印
	}
	// [F34-62] 聊天改紀錄啟用時多一顆「修正這筆」.
	items := append([]models.QuickReplyItem{}, statsQuickReplies()[:2]...)
	items = append(items, models.MessageItem("刪除這筆", keywordDeleteWorkout))
	items = append(items, h.fixThisButtons()...)
	_ = h.line.ReplyText(ctx, replyToken, compose(todayBurned), items...)
}

// todayBurnedTotal [F1203-21] 今天所有運動的熱量合計；讀取失敗回 known=false（呼叫端不得拿單筆熱量當合計）.
func (h *WebhookHandler) todayBurnedTotal(ctx context.Context, userID string) (total float64, known bool) {
	workouts, err := h.todayWorkouts(ctx, userID)
	if err != nil {
		slog.Warn("today workout total unavailable", "error", redact.Error(err))
		return 0, false
	}
	for i := range workouts {
		total += workouts[i].Calories
	}
	return total, true
}
