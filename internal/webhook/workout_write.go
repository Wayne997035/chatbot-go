package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// restNotRecordedNote [F1225-63] 「明天」之後又寫了今天做完的事時，附在運動回覆尾端的固定提醒（不含使用者輸入）.
const restNotRecordedNote = "\n後面今天做的那段沒有記，請另外傳"

// restNoteKey [F1225-63] ctx 裡「這句有今天做的內容沒記」旗標的 key.
type restNoteKey struct{}

// todayWordInRest [F1225-63] 被切掉的後段裡指今天的日詞.
var todayWordInRest = regexp.MustCompile(`今[天日早晨]`)

// withRestNote [F1225-63] 入口設一次（寫法同 withSexHint）：句子切掉的後段從今天的日詞起有紀錄訊號時，在 ctx 記旗標.
func withRestNote(ctx context.Context, text string, now time.Time) context.Context {
	done, cut := fitness.DonePart(text, now)
	if !cut {
		return ctx
	}
	rest := strings.TrimPrefix(text, done)
	loc := todayWordInRest.FindStringIndex(rest)
	if len(loc) == 0 || !fitness.HasRecordSignal(rest[loc[0]:]) {
		return ctx
	}
	return context.WithValue(ctx, restNoteKey{}, true)
}

// restNote [F1225-63] 回覆尾端要附的提醒；沒有旗標回空字串.
func restNote(ctx context.Context) string {
	if on, _ := ctx.Value(restNoteKey{}).(bool); on {
		return restNotRecordedNote
	}
	return ""
}

// writeWorkoutRecord [F1203-16] 所有運動寫入路徑（規則、截圖、確認句、重訓 AI、重訓組數退路）共用的寫入段，順序固定：
// blockedByErasure → Insert → guardAfterWrite（只補刪這次寫的 w.ID）→ 失敗回覆 → 今日合計 → 快速回覆.
// compose 吃今日合計大卡（讀不到時為負值，見 [F1203-21]）並回覆文；呼叫端只保留各自的數值檢查與 Workout 組裝.
// now 是呼叫端取一次的現在時間（DoneAt、CreateTime、今日合計共用）；回傳 false = 沒有寫入成功（被刪除守門或 Insert 失敗）.
func (h *WebhookHandler) writeWorkoutRecord(
	ctx context.Context, userID, replyToken string, w *workout.Workout, now time.Time, compose func(todayBurned float64) string,
) bool {
	if h.blockedByErasure(ctx, userID, replyToken) {
		return false
	}
	err := h.workoutRepo.Insert(ctx, w)
	// [F291-04] 寫後再查（回錯也查）：只補刪這次寫的那筆（Insert 在寫入前就設好 ID），刪除後新送的運動不受影響.
	if h.guardAfterWrite(ctx, userID, replyToken, func(cctx context.Context) error {
		_, delErr := h.workoutRepo.DeleteByID(cctx, userID, w.ID)
		return delErr
	}) {
		return false
	}
	if err != nil {
		slog.Error("save workout", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, replyToken, "記錄失敗，請稍後再試")
		return false
	}
	todayBurned, known := h.todayBurnedTotal(ctx, userID, now)
	if !known {
		todayBurned = -1 // [F1203-21] 約定：負值 = 今日合計讀不到，回覆整行不印
	}
	// [F34-62] 聊天改紀錄啟用時多一顆「修正這筆」.
	items := append([]models.QuickReplyItem{}, statsQuickReplies()[:2]...)
	// [F1203-36] 補記（DoneAt 早於今天 00:00）不放「刪除這筆」：它刪的是依 doneAt 最新的一筆，會誤刪今天另一筆.
	if todayStart, _ := nutrition.DayRange(now); !w.DoneAt.Before(todayStart) {
		items = append(items, models.MessageItem("刪除這筆", keywordDeleteWorkout))
	}
	items = append(items, h.fixThisButtons()...)
	// [F1204-21] 寫入成功訊號.
	h.replyRecorded(ctx, assistant.RecordedWorkout, replyToken, compose(todayBurned)+profileNote(ctx)+restNote(ctx), items...)
	return true
}

// todayBurnedTotal [F1203-21] now 所在那一天（台灣日）所有運動的熱量合計；讀取失敗回 known=false（呼叫端不得拿單筆熱量當合計）.
// [F1203-35] now 由寫入端取一次傳進來：DoneAt 與合計同一個時刻，跨午夜也不漏算剛寫的那筆；補記的紀錄在別天，不進合計.
func (h *WebhookHandler) todayBurnedTotal(ctx context.Context, userID string, now time.Time) (total float64, known bool) {
	workouts, err := h.workoutsOn(ctx, userID, now)
	if err != nil {
		slog.Warn("today workout total unavailable", "error", redact.Error(err))
		return 0, false
	}
	for i := range workouts {
		total += workouts[i].Calories
	}
	return total, true
}

// workoutsOn [F1203-35] at 所在那一天（台灣日）的運動；與 todayWorkouts 不同，時間由呼叫端給（測試可釘時鐘）.
func (h *WebhookHandler) workoutsOn(ctx context.Context, userID string, at time.Time) ([]workout.Workout, error) {
	from, to := nutrition.DayRange(at)
	return h.workoutRepo.FindByUserBetween(ctx, userID, from, to)
}
