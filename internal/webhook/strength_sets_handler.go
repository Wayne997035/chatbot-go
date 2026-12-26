package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"context"
	"log/slog"
	"regexp"
	"strings"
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
	// [F1225-72] 問句帶原句.
	_ = h.line.ReplyText(ctx, m.replyToken, askAbout(ctx, m.text, strengthSetsAskMessage), strengthSetsQuickReplies()...)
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
	if p == nil || looksLikeNewTopic(m.text, strengthSetsAnswerMaxRunes) || hasOtherRecord(m.text, p.Text) {
		return false
	}
	// 合併句不超過 router 的輸入上限（只回次數又被再問時，合併句會存回狀態、逐輪變長）；
	// 截的是原句的尾巴，答案留著（沿用 truncateRunes，不另寫截斷）.
	suffix := "（補充：" + answerDonePart(m.text, h.dailyNow()) + "）" // [F1215-46] 回答裡「明天…」之後不算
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

// setsAnswerTokenRe [F1208-01] 答案裡的組數字（「3組」「10下」「五組」「10次」「30秒」）；整段刪掉後才看有沒有別筆紀錄.
// [F1208-76] ０-９ 那段同理：入口 router.go 的 handleTextMessage 已摺疊，production 永遠吃半形，全形部分只剩單元測試可達.
var setsAnswerTokenRe = regexp.MustCompile(`[0-9０-９一二三四五六七八九十兩]+\s*[組下次秒]`) //nolint:gocritic // fullwidth digit range, not a typo

// hasOtherRecord [F1208-01] 回問組數的答案扣掉組數字後，是否還帶別筆紀錄（數字單位紀錄、不在待記原句裡的運動名或重訓動作詞、記餐訊號）.
// 是 → 呼叫端當成換話題（狀態清、整句交 AI）；重述待記原句同一個動作不算別筆（[F1208-02]）.
// 只做字串判斷，答案已被 strengthSetsAnswerMaxRunes 限在 20 字內，不進 log.
func hasOtherRecord(answer, pending string) bool {
	rest := setsAnswerTokenRe.ReplaceAllString(answer, "")
	if fitness.HasRecordSignal(rest) {
		return true
	}
	if hasNewWord(fitness.HasSportName, rest, pending) || hasNewWord(fitness.HasStrengthActionWord, rest, pending) {
		return true
	}
	// LooksLikeMealLog 只認句首餐別詞：對每個字起點的後綴各試一次，才認得出「順便記早餐吃蛋餅」.
	for i := range rest {
		if nutrition.LooksLikeMealLog(rest[i:]) {
			return true
		}
	}
	return false
}

// hasNewWord [F1208-01] text 裡有 has 認得的詞、且該詞不在待記原句 pending 裡 → true.
// 詞表在 fitness 套件且不對外：對每個起點取「最短、且去掉首字後不再命中 has」的子字串當作那個詞.
func hasNewWord(has func(string) bool, text, pending string) bool {
	rs := []rune(strings.ToLower(text))
	low := strings.ToLower(pending)
	for i := range rs {
		for j := i + 1; j <= len(rs); j++ {
			if !has(string(rs[i:j])) || has(string(rs[i+1:j])) {
				continue
			}
			if !strings.Contains(low, string(rs[i:j])) {
				return true
			}
			break
		}
	}
	return false
}
