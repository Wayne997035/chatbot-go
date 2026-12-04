package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// [F1204-20] 反問卡的兩個接點：本檔目前只有 stub（一律回「未處理」），閘門與按鈕回覆的本體歸 T3e.
// router.go 經下面兩個方法值變數呼叫（與 textSteps、intentRoutes 同形），測試可換成 spy 證明接點有接上.
var (
	clarifyGate   = (*WebhookHandler).intentClarifyGate
	clarifyAnswer = (*WebhookHandler).answerIntentClarify
)

// intentClarifyGate [F1204-20] AI 分類成功（含快取命中）後、查分派表前的閘門；回 true = 已回覆，呼叫端不得再分派.
// stub：永遠回 false（未處理）.
func (*WebhookHandler) intentClarifyGate(_ context.Context, _ *textMessage, _ *intent.Decision) bool {
	return false
}

// answerIntentClarify [F1204-20] 對話狀態為 TypeIntentClarify 時的按鈕回覆；回 false = 照一般流程處理這則訊息.
// stub：永遠回 false（未處理）.
func (*WebhookHandler) answerIntentClarify(_ context.Context, _ *textMessage) bool {
	return false
}
