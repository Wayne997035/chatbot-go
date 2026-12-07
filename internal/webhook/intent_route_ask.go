package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 問答、閒聊、修改紀錄類意圖的 route（T3e 擁有）[F1204-18]：ask_question / chitchat / none 在這一步內問答（不寫入、不回教學句）；
// edit_record 沿用 runRecordEdit（規劃器只出確認卡）. 四條都只回 routeHandled / routeDeclined，絕不回 legacy.
// 任何路由收到非 high 信心（含空字串）時先回 routeDeclined，且回之前不碰 handler 欄位（裁決 X1）.

func (h *WebhookHandler) routeAskQuestion(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	return h.answerRoute(ctx, m, d.Confidence)
}

func (h *WebhookHandler) routeChitchat(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	return h.answerRoute(ctx, m, d.Confidence)
}

func (h *WebhookHandler) routeNone(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	return h.answerRoute(ctx, m, d.Confidence)
}

// answerRoute [F1204-18] 讀類意圖共用：以原文問答（帶 m.editTried，與一般問答同語意）；不寫入、不呼叫 strengthStep、不讀決策的 Alt 或 Args.
func (h *WebhookHandler) answerRoute(ctx context.Context, m *textMessage, confidence string) routeOutcome {
	if confidence != intent.ConfidenceHigh {
		return routeDeclined
	}
	h.answer(ctx, m.userID, m.text, m.replyToken, m.editTried)
	return routeHandled
}

// routeEditRecord [F1204-18] 分類器沒有寫入權限，只決定要不要叫修改規劃器：規劃器出了確認卡（或回了額度提示）→ routeHandled；
// 規劃器回 None、沒有可改紀錄、額度或時間不足 → routeDeclined，由 aiIntent 的 Declined 路徑問答.
func (h *WebhookHandler) routeEditRecord(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if d.Confidence != intent.ConfidenceHigh {
		return routeDeclined
	}
	if h.runRecordEdit(ctx, m) {
		return routeHandled
	}
	return routeDeclined
}
