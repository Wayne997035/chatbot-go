package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/models"
	"context"
	"log/slog"
	"unicode/utf8"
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
	markRecordSkipAnswer(ctx, skipFollowUp) // [F1204-21] 使用者要先回答組數：記錄又問不接問答
	// [F1203-53] 對話狀態含重訓原句：刪除之後才處理到的回問不寫（與記餐追問同一個前置檢查）；寫入後仍有 guardAfterWrite.
	if h.blockedByErasure(ctx, m.userID, m.replyToken) {
		return
	}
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

// strengthSetsAnswerMaxRunes [F1203-58] 回問的答案（「3組10下」「5組」）的字數上限，超過視為換話題.
const strengthSetsAnswerMaxRunes = 20

// answerStrengthSets [F1203-58] 接回問組數的答案；回傳 false 表示這則訊息要當新訊息往下處理（狀態已清）.
// 順序：清狀態 → 取消字 → 換話題（選單、問句、太長）→ 原句加答案整段沒有紀錄訊號 → 用「原句（補充：答案）」重跑 strengthStep.
// 紀錄訊號看合併後的整句而不是只看答案：單看「1下」HasRecordSignal 是 false，但接在「深蹲60公斤」之後是一組一下.
func (h *WebhookHandler) answerStrengthSets(ctx context.Context, m *textMessage) bool {
	h.clearState(ctx, m.userID)
	if cancelWords[m.text] {
		_ = h.line.ReplyText(ctx, m.replyToken, strengthSetsCancelMessage)
		return true
	}
	p := m.state.Strength
	if p == nil || looksLikeNewTopic(m.text, strengthSetsAnswerMaxRunes) {
		return false
	}
	// 合併句不超過 router 的輸入上限（只回次數又被再問時，合併句會存回狀態、逐輪變長）；
	// 截的是原句的尾巴，答案留著（沿用 truncateRunes，不另寫截斷）.
	suffix := "（補充：" + m.text + "）"
	// 答案已被 looksLikeNewTopic 限在 strengthSetsAnswerMaxRunes 以內，suffix 不會吃光預算.
	combined := truncateRunes(p.Text, maxInputRunes-utf8.RuneCountInString(suffix)) + suffix
	if !fitness.HasRecordSignal(combined) {
		// [F1203-58] 答案只是「60公斤」這種單位型身體資料：不放行成新訊息（會把體重改成 60、待記的重訓也丟了），
		// 原句重新回問；答案帶 體重/身高/年齡/性別 關鍵字（「體重 70」）才是明確在設定身體資料，照舊當新訊息.
		if _, bodyUnit := fitness.ParseProfile(m.text); bodyUnit && !fitness.HasProfileKeyword(m.text) {
			again := *m
			again.text = p.Text
			h.askStrengthSets(ctx, &again)
			return true
		}
		return false
	}
	merged := *m
	merged.text = combined
	return h.strengthStep(ctx, &merged)
}
