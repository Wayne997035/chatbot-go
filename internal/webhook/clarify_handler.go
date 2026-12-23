package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
)

// [F1204-20] 反問卡的兩個接點：router.go 經下面兩個方法值變數呼叫（與 textSteps、intentRoutes 同形），測試可換成 spy 證明接點有接上.
// [F1204-19] 本體：閘門 intentClarifyGate（規則 2 / 3 / 7）與按鈕回覆 answerIntentClarify（直接分派、不叫 AI、不經閘門）.
var (
	clarifyGate   = (*WebhookHandler).intentClarifyGate
	clarifyAnswer = (*WebhookHandler).answerIntentClarify
)

// 反問卡的固定字串（decision f19129bb 第 1 點）；AI 輸出的任何字串都不進卡片.
const (
	intentClarifyPrompt = "我不太確定你的意思，要我做哪一個？"
	// mealOrProfileAskMessage [F1211-11] 候選是記餐和身體資料時，問句講明這句有哪兩種內容（句型同 workoutOrProfileAskMessage）.
	mealOrProfileAskMessage = "這句同時有吃的和身體資料，要記哪一個？"
	clarifyJustAsking       = "只是問問"
	clarifyCancelled        = "已取消"
	// clarifyMaxCandidates 寫入候選最多 2 個（加「取消」剛好 3 顆按鈕）.
	clarifyMaxCandidates = 2
)

// intentClarifyLabels [F1204-19] 寫入類意圖的按鈕標籤（label = 送出文字）.
// 後四個等於既有通知指令字：狀態過期後點到會直接執行該指令，與點通知選單同效果.
var intentClarifyLabels = map[string]string{
	intent.LogMeal:           "記成一餐",
	intent.LogWorkout:        "記成運動",
	intent.UpdateProfile:     "更新身體資料",
	intent.EditRecord:        "修改紀錄",
	intent.AdjustPortion:     "調整份量",
	intent.AddToMeal:         "加進上一餐",
	intent.WeatherWarningOn:  "開啟天氣特報",
	intent.WeatherWarningOff: "關閉天氣特報",
	intent.QuakeOn:           "開啟地震海嘯警告",
	intent.QuakeOff:          "關閉地震海嘯警告",
}

// writeVetoScope [F1204-19] 規則 7（窄字集否決）的範圍（裁決 e#3）：純記錄類；開關訂閱與修改類本來就出確認卡，不在範圍.
var writeVetoScope = map[string]bool{
	intent.LogMeal:       true,
	intent.LogWorkout:    true,
	intent.UpdateProfile: true,
}

// isWriteIntent 寫入類只讀 registry 的 Class（不在 webhook 另抄一份清單）.
func isWriteIntent(name string) bool {
	for _, s := range intent.Specs() {
		if s.Name == name {
			return s.Class == intent.ClassWrite
		}
	}
	return false
}

// intentClarifyGate [F1204-19] AI 分類成功（含快取命中）後、查分派表前的單一閘門；回 true = 已回覆，呼叫端不得再分派.
// 高信心：寫入範圍內的意圖、原文含窄問句字、AI 沒說 also_ask → 出卡（規則 7）；其餘照常分派.
// 非高信心：候選 = 決策意圖與 alt 中的寫入類（最多 2 個）；沒有寫入候選 → 以原文問答（規則 3）；否則出卡（規則 2）.
// [F1223-21] 非高信心的地震查詢（唯讀）直接回資料：意圖是 quake_query，或沒有寫入候選而 alt 是 quake_query.
func (h *WebhookHandler) intentClarifyGate(ctx context.Context, m *textMessage, d *intent.Decision) bool {
	if d.Confidence == intent.ConfidenceHigh && !d.AlsoAsk && writeVetoScope[d.Intent] && hasWriteVetoWord(m.text) {
		return h.askIntentClarify(ctx, m, d, []string{d.Intent})
	}
	if d.Confidence == intent.ConfidenceHigh {
		return false
	}
	if d.Intent == intent.QuakeQuery && h.replyQuakeIfWired(ctx, m, d.Args) {
		return true
	}
	var cands []string
	for _, name := range []string{d.Intent, d.Alt} {
		if isWriteIntent(name) && !slices.Contains(cands, name) && len(cands) < clarifyMaxCandidates {
			cands = append(cands, name)
		}
	}
	if len(cands) == 0 {
		// d.Args 屬於意圖本身，不是 alt 的時間範圍.
		if d.Alt == intent.QuakeQuery && h.replyQuakeIfWired(ctx, m, nil) {
			return true
		}
		h.answer(ctx, m.userID, m.text, m.replyToken, m.editTried)
		return true
	}
	return h.askIntentClarify(ctx, m, d, cands)
}

// clarifyPromptFor 反問卡的問句：候選剛好是記餐和身體資料時講明兩種內容，其餘用通用句.
func clarifyPromptFor(cands []string) string {
	if slices.Contains(cands, intent.LogMeal) && slices.Contains(cands, intent.UpdateProfile) {
		return mealOrProfileAskMessage
	}
	return intentClarifyPrompt
}

// clarifyQuickReplies 候選按鈕 + 「只是問問」（只有一個候選時）+ 「取消」；最多 3 顆，label 與送出文字相同.
func clarifyQuickReplies(cands []string) []models.QuickReplyItem {
	items := make([]models.QuickReplyItem, 0, clarifyMaxCandidates+1)
	for _, c := range cands {
		label := intentClarifyLabels[c]
		items = append(items, models.MessageItem(label, label))
	}
	if len(cands) == 1 {
		items = append(items, models.MessageItem(clarifyJustAsking, clarifyJustAsking))
	}
	return append(items, models.MessageItem(keywordCancel, keywordCancel))
}

// askIntentClarify [F1204-19] 出反問卡（仿 askStrengthSets）：刪除資料守門 → 狀態後端不可用改問答 → 存狀態 → 寫入後複查 → 回卡片.
// 待回的原句只存在狀態後端，NEVER 進 log；Args 只在原決策的意圖本身是第一個候選時存（裁決 e#8）.
// 回傳值永遠是 true（這則訊息已回覆）.
func (h *WebhookHandler) askIntentClarify(ctx context.Context, m *textMessage, d *intent.Decision, cands []string) bool {
	if h.blockedByErasure(ctx, m.userID, m.replyToken) {
		return true
	}
	if !h.convManager.Available() {
		h.answer(ctx, m.userID, m.text, m.replyToken, m.editTried)
		return true
	}
	pending := &conversation.PendingIntentClarify{Text: m.text, Candidates: cands}
	if cands[0] == d.Intent && len(d.Args) > 0 {
		pending.Args = maps.Clone(d.Args)
	}
	err := h.convManager.Set(ctx, m.userID, &conversation.State{Type: conversation.TypeIntentClarify, IntentClarify: pending})
	// 寫入之後才發現使用者已刪除資料：整份對話狀態清掉（寫入回錯也複查，可能已落地）.
	if h.guardAfterWrite(ctx, m.userID, m.replyToken, h.undoState(m.userID)) {
		return true
	}
	if err != nil {
		slog.Error("set intent clarify state", "error", redact.Error(err))
		h.answer(ctx, m.userID, m.text, m.replyToken, m.editTried)
		return true
	}
	slog.Info("intent clarify card", "candidates", strings.Join(cands, ","), "count", len(cands))
	_ = h.line.ReplyText(ctx, m.replyToken, clarifyPromptFor(cands), clarifyQuickReplies(cands)...)
	return true
}

// answerIntentClarify [F1204-19] 對話狀態為 TypeIntentClarify 時的按鈕回覆；回 false = 這則訊息當新訊息往下處理（狀態已清）.
// 順序：清狀態 → 取消 → 只是問問（以原句問答）→ 候選標籤全等 → 直接分派；不叫 AI、不經閘門（同一則訊息最多反問 1 次）.
func (h *WebhookHandler) answerIntentClarify(ctx context.Context, m *textMessage) bool {
	h.clearState(ctx, m.userID)
	if m.state == nil || m.state.IntentClarify == nil {
		return false
	}
	p := m.state.IntentClarify
	if cancelWords[m.text] {
		_ = h.line.ReplyText(ctx, m.replyToken, clarifyCancelled)
		return true
	}
	if m.text == clarifyJustAsking {
		h.answer(ctx, m.userID, p.Text, m.replyToken, false)
		return true
	}
	cand := clarifyCandidateFor(p, m.text)
	if cand == "" {
		return false
	}
	return h.dispatchClarified(ctx, m, p, cand)
}

// clarifyCandidateFor 只認狀態 Candidates 內、且與該候選標籤全等的字；不是候選回空字串.
func clarifyCandidateFor(p *conversation.PendingIntentClarify, text string) string {
	for _, c := range p.Candidates {
		if label := intentClarifyLabels[c]; label != "" && label == text {
			return c
		}
	}
	return ""
}

// dispatchClarified [F1204-19] 按鈕確認後以狀態裡的原句分派到候選 route（重用 routeIntent，不經閘門、不叫 AI）.
// 決策 = 該候選、high、AlsoAsk false；Args 只在點到第一個候選時帶. route 拒絕（Declined / 查不到）→ 以原句問答，
// editTried 取分派用複本的值（規劃器叫過卻沒出卡時問答才會附系統備註）；NEVER 回 false，否則按鈕字會被當新訊息送去分類.
func (h *WebhookHandler) dispatchClarified(ctx context.Context, m *textMessage, p *conversation.PendingIntentClarify, cand string) bool {
	clarified := *m
	clarified.text = p.Text
	clarified.state = nil
	clarified.clarified = true // [F1209-10] 已經反問過一次：記運動 / 更新身體資料路由不得再出混合句反問卡
	args := map[string]string{}
	if len(p.Candidates) > 0 && cand == p.Candidates[0] {
		maps.Copy(args, p.Args)
	}
	d := intent.Decision{Intent: cand, Confidence: intent.ConfidenceHigh, Args: args}
	if h.routeIntent(ctx, &clarified, &d) {
		return true
	}
	h.answer(ctx, clarified.userID, clarified.text, clarified.replyToken, clarified.editTried)
	return true
}
