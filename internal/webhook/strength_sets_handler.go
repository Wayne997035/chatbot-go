package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/models"
	"context"
	"log/slog"
)

// [F1203-53] 回問組數的固定字串（不含使用者輸入）.
const (
	strengthSetsAskMessage     = "做了幾組、每組幾下呢？例如「3組10下」「5組」；不記請回「不用了」"
	strengthSetsNoStateMessage = "請一次輸入動作與組數，例如「深蹲 60公斤 3組10下」"
	strengthSetsCancelMessage  = "好，這次先不記錄"
)

// strengthSetsQuickReplies [F1203-53] 回問組數的快速回覆：兩個範例答案與取消（label 與送出文字相同，固定文字不含使用者輸入）.
func strengthSetsQuickReplies() []models.QuickReplyItem {
	return []models.QuickReplyItem{
		models.MessageItem("3組10下", "3組10下"),
		models.MessageItem("5組5下", "5組5下"),
		models.MessageItem("不用了", "不用了"),
	}
}

// askStrengthSets [F1203-53] 動作與重量都寫了卻沒有可數的東西：回問組數，不寫入.
// 仿 askDuration：沒有狀態後端或寫入失敗時回「請一次輸入」固定句；待記的原句只存在狀態裡，NEVER 進 log.
func (h *WebhookHandler) askStrengthSets(ctx context.Context, m *textMessage) {
	if !h.convManager.Available() {
		_ = h.line.ReplyText(ctx, m.replyToken, strengthSetsNoStateMessage)
		return
	}
	state := &conversation.State{Type: conversation.TypeStrengthSets, Strength: &conversation.PendingStrength{Text: m.text}}
	err := h.convManager.Set(ctx, m.userID, state)
	// 寫入之後才發現使用者已刪除資料：整份對話狀態清掉（寫入回錯也複查，可能已落地）.
	if h.guardAfterWrite(ctx, m.userID, m.replyToken, h.undoState(m.userID)) {
		return
	}
	if err != nil {
		slog.Error("set strength sets state", "error", err)
		_ = h.line.ReplyText(ctx, m.replyToken, strengthSetsNoStateMessage)
		return
	}
	logWorkoutNotRecorded(exitAskSets, aiSkipped, m.text)
	_ = h.line.ReplyText(ctx, m.replyToken, strengthSetsAskMessage, strengthSetsQuickReplies()...)
}
