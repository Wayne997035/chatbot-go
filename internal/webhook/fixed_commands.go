package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/models"
	"chatbot-go/internal/richmenu"
	"context"
	"strings"
)

// 固定指令 [F1204-05]：程式自己產生、放進按鈕或固定句文法的文字，整句全等才不經 AI（決策 251a5bcc）.
// 手打別名（「功能」「選單」「help」「週統計」「我的資料」「只吃一半」…）一律不在表內：它們先經 AI，別名表只留給 AI 不可用時的退路（決策 bff7edca-3）.
// 表內每個字串都必須能在某個按鈕建構函式或固定句的輸出找到（TestFixedCommandsAreProgramGenerated），防止別名偷渡回表.

// fixedCommandWords 全等才算固定指令的字串集合；來源是各按鈕建構函式的輸出與少數內嵌按鈕的常數.
var fixedCommandWords = buildFixedCommandWords()

// fixedCommandPrefixes 程式產生的前綴文法：卡片「不是要查天氣」按鈕送 askPrefixes[0]+原文、AI 問答的「記成一餐」按鈕送 mealLogText(食物).
// 只收這兩個程式實際產生的前綴；手打的「問：」「記錄 」「再加」不在其中.
func fixedCommandPrefixes() []string { return []string{askPrefixes[0], logPrefixes[0]} }

func buildFixedCommandWords() map[string]bool {
	words := map[string]bool{}
	add := func(items ...string) {
		for _, s := range items {
			words[s] = true
		}
	}
	// 圖片選單每一格送出的文字（查天氣、拍食物、記運動、今日統計、問 AI、說明）.
	add(richmenu.Buttons()...)
	// 各按鈕建構函式的輸出：統計、運動、時間長度、食物、說明、天氣、選地區「完成」.
	for _, group := range [][]string{
		messageButtonTexts(statsQuickReplies()),
		messageButtonTexts(activityQuickReplies()),
		messageButtonTexts(durationQuickReplies(fitness.ActivityRunning)),
		messageButtonTexts(durationQuickReplies("")),
		messageButtonTexts(foodQuickReplies()),
		messageButtonTexts(helpQuickReplies()),
		messageButtonTexts(weatherQuickReplies()),
		messageButtonTexts(confirmQuickReplies("", "")[1:]), // 只取「取消」；確認鈕的字由呼叫端決定，下面逐一列出
	} {
		add(group...)
	}
	add(finishQuickReply().Action.Text)
	// 內嵌在各 handler 回覆裡的按鈕（沒有獨立建構函式）：刪除確認、刪最近一筆、份量與店家、修正這筆、通知開關.
	add(keywordConfirm, keywordConfirmDelete, keywordDeleteData, keywordDeleteWorkout, keywordDeleteMeal,
		keywordOriginal, keywordMealPlace, keywordCancelMeal, keywordFixThis,
		keywordWeatherWarningOn, keywordWeatherWarningOff, keywordQuakeOn, keywordQuakeOff)
	return words
}

// isFixedCommand 這則文字是不是程式產生的固定指令（全等或前綴文法或選地區卡片）.
func isFixedCommand(text string) bool {
	return fixedCommandWords[text] || hasFixedPrefix(text) || isPickerTap(text)
}

// stepFixedCommand [F1204-05] 固定指令直接交給既有的處理（打字確認／取消、各種全等指令與前綴文法）.
// 沒處理（回 false，例如功能停用、舊按鈕已過期）時照樣不送 AI 分類（m.fixedCommand）：往下由退路步驟表與問答接手，與 b083edf 相同.
func (h *WebhookHandler) stepFixedCommand(ctx context.Context, m *textMessage) bool {
	if isFixedCommand(m.text) {
		m.fixedCommand = true
		return h.stepRecordEditConfirmText(ctx, m) || h.stepKeyword(ctx, m)
	}
	return false
}

func hasFixedPrefix(text string) bool {
	for _, p := range fixedCommandPrefixes() {
		if rest, ok := strings.CutPrefix(text, p); ok && strings.TrimSpace(rest) != "" {
			return true
		}
	}
	return false
}

// messageButtonTexts 一組按鈕裡「點了會替使用者送出文字」的那些文字（相機、位置、相簿、postback 按鈕不送文字）.
func messageButtonTexts(items []models.QuickReplyItem) []string {
	texts := make([]string, 0, len(items))
	for _, it := range items {
		if it.Action.Type == actionTypeMessage && it.Action.Text != "" {
			texts = append(texts, it.Action.Text)
		}
	}
	return texts
}
