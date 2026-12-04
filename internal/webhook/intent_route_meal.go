package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 餐點類意圖的 route（T3a 擁有）[F1204-03]：目前都是 stub，一律 routeDeclined，不寫入、不回覆.

func (*WebhookHandler) routeLogMeal(context.Context, *textMessage, *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (*WebhookHandler) routeAddToMeal(context.Context, *textMessage, *intent.Decision) routeOutcome {
	return routeNotMigrated
}

func (*WebhookHandler) routeAdjustPortion(context.Context, *textMessage, *intent.Decision) routeOutcome {
	return routeNotMigrated
}
