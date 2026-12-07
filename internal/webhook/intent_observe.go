package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/reqid"
	"context"
	"log/slog"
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
