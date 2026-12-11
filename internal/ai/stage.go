package ai

import (
	"context"
	"time"
)

// [F1204-06] AI 階段的逾時規劃：全專案唯一一份公式.
// 一則訊息的 ctx 期限約 55 秒（LINE reply token 約 1 分鐘內要用），每個 AI 階段要保證：
// 該階段用到上限後，後面的階段（reserveAfter）加上送出回覆的餘裕（replyMargin）仍然夠用.

const (
	// replyMargin 回覆前一定留的時間（送出 Reply API）.
	replyMargin = 4 * time.Second
	// minStageBudget 排完後少於這個時間就不叫該階段.
	minStageBudget = 2 * time.Second
)

// StageBudget 純函式：該階段可用的逾時 = min(stageMax, remaining − reserveAfter − replyMargin)；少於 minStageBudget 回 false.
func StageBudget(remaining, stageMax, reserveAfter time.Duration) (time.Duration, bool) {
	t := min(stageMax, remaining-reserveAfter-replyMargin)
	return t, t >= minStageBudget
}

// StageTimeout 依 ctx 的期限算 StageBudget；ctx 沒有期限時視為剩餘時間無限大，回 stageMax, true.
func StageTimeout(ctx context.Context, stageMax, reserveAfter time.Duration) (time.Duration, bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return stageMax, true
	}
	return StageBudget(time.Until(deadline), stageMax, reserveAfter)
}
