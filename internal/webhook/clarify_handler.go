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
	// clarifyBoth [F1225-86] 只出現在「記餐 / 身體資料」這張卡.
	clarifyBoth = "兩個都記"
	// clarifyMaxCandidates 寫入候選最多 2 個（加「取消」；記餐 / 身體資料卡再多一顆「兩個都記」）.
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
	cands := clarifyCandidates(d)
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

// clarifyCandidates 決策意圖與 alt 中上得了卡的寫入類，最多 2 個.
func clarifyCandidates(d *intent.Decision) []string {
	var cands []string
	for _, name := range []string{d.Intent, d.Alt} {
		if isWriteIntent(name) && cardCandidate(d, name) && !slices.Contains(cands, name) && len(cands) < clarifyMaxCandidates {
			cands = append(cands, name)
		}
	}
	return cands
}

// cardCandidate [F1225-87] 這個寫入意圖按下去做不做得到：改份量要有份量、加進上一餐要有食物，而 args 只屬於意圖本身（alt 一律不上卡）.
func cardCandidate(d *intent.Decision, name string) bool {
	switch name {
	case intent.AdjustPortion:
		_, ok := aiPortionScale(d.Args["portion"])
		return ok && d.Intent == name
	case intent.AddToMeal:
		return d.Intent == name && d.Args["food"] != ""
	}
	return true
}

// clarifyPromptFor 反問卡的問句：候選剛好是記餐和身體資料時講明兩種內容，其餘用通用句.
func clarifyPromptFor(cands []string) string {
	if mealAndProfile(cands) {
		return mealOrProfileAskMessage
	}
	return intentClarifyPrompt
}

// mealAndProfile 候選剛好是記餐和身體資料.
func mealAndProfile(cands []string) bool {
	return len(cands) == 2 && slices.Contains(cands, intent.LogMeal) && slices.Contains(cands, intent.UpdateProfile)
}

// clarifyOptions [F1225-80] 打字回答可以選的項目，順序與卡上按鈕相同.
func clarifyOptions(cands []string) []string {
	options := make([]string, 0, clarifyMaxCandidates)
	for _, c := range cands {
		options = append(options, intentClarifyLabels[c])
	}
	if len(cands) == 1 {
		options = append(options, clarifyJustAsking)
	}
	return options
}

// clarifyQuickReplies 候選按鈕 + 「只是問問」（只有一個候選時）或「兩個都記」（記餐 / 身體資料）+ 「取消」；label 與送出文字相同.
func clarifyQuickReplies(cands []string) []models.QuickReplyItem {
	items := make([]models.QuickReplyItem, 0, clarifyMaxCandidates+1)
	for _, c := range cands {
		label := intentClarifyLabels[c]
		items = append(items, models.MessageItem(label, label))
	}
	if len(cands) == 1 {
		items = append(items, models.MessageItem(clarifyJustAsking, clarifyJustAsking))
	}
	if mealAndProfile(cands) {
		items = append(items, models.MessageItem(clarifyBoth, clarifyBoth))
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
	question := clarifyPromptFor(cands)
	pending := &conversation.PendingIntentClarify{Text: m.text, Candidates: cands, Question: question, Options: clarifyOptions(cands)}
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
	// [F1225-90] 這張卡只從 AI 路徑出；標記只用在算問句.
	_ = h.line.ReplyText(ctx, m.replyToken, askAbout(withAIStage(ctx), m.text, question), clarifyQuickReplies(cands)...)
	return true
}

// answerIntentClarify [F1204-19] 對話狀態為 TypeIntentClarify 時的回覆；回 false = 這則訊息當新訊息往下處理（狀態已清）.
// 順序：清狀態 → 取消 → 只是問問（以原句問答）→ 兩個都記 → 候選標籤全等 → 直接分派；不叫 AI、不經閘門（同一則訊息最多反問 1 次）.
// [F1225-80] 都不是的打字交給分類器判斷是不是在回答.
func (h *WebhookHandler) answerIntentClarify(ctx context.Context, m *textMessage) bool {
	h.clearState(ctx, m.userID)
	if m.state == nil || m.state.IntentClarify == nil {
		return false
	}
	p := m.state.IntentClarify
	// [F1225-85] 候選卡的「取消」「確認」交給既有的打字確認步驟.
	if p.Kind == conversation.IntentClarifyPick && (m.text == typedCancel || m.text == typedConfirm) {
		return false
	}
	if cancelWords[m.text] {
		if p.Kind == conversation.IntentClarifyPick {
			h.dropCandidates(ctx, m.userID, p.Nonce)
		}
		_ = h.line.ReplyText(ctx, m.replyToken, clarifyCancelled)
		return true
	}
	if p.Kind == "" && h.tapGenericExtra(ctx, m, p) {
		return true
	}
	// [F1225-84] 混合卡按鈕送出的字照舊當新訊息.
	if slices.Contains(p.ButtonTexts, m.text) {
		return false
	}
	cand := clarifyCandidateFor(p, m.text)
	if cand == "" {
		h.expectAnswer(m, &pendingAsk{text: p.Text, question: p.Question, options: p.Options, intent: p})
		return false
	}
	if p.Kind == conversation.IntentClarifyMixed { // [F1225-84] 打出按鈕上的標籤字：同樣用那顆按鈕的字.
		if i := slices.Index(p.Candidates, cand); i < len(p.ButtonTexts) {
			return h.dispatchClarified(ctx, m, &conversation.PendingIntentClarify{Text: p.ButtonTexts[i]}, cand)
		}
	}
	return h.dispatchClarified(ctx, m, p, cand)
}

// tapGenericExtra 通用卡上不屬於任何候選的兩顆按鈕：只是問問、兩個都記.
func (h *WebhookHandler) tapGenericExtra(ctx context.Context, m *textMessage, p *conversation.PendingIntentClarify) bool {
	switch {
	case m.text == clarifyJustAsking:
		h.answer(ctx, m.userID, p.Text, m.replyToken, false)
	case m.text == clarifyBoth && mealAndProfile(p.Candidates):
		h.recordBoth(ctx, m, p, p.Candidates)
	default:
		return false
	}
	return true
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

// dispatchClarified [F1204-19] 按鈕確認後分派到候選 route；route 拒絕回該意圖的固定句.
// NEVER 回 false，否則按鈕字會被當新訊息送去分類.
func (h *WebhookHandler) dispatchClarified(ctx context.Context, m *textMessage, p *conversation.PendingIntentClarify, cand string) bool {
	if !h.routeClarified(ctx, m, p, cand) {
		_ = h.line.ReplyText(ctx, m.replyToken, declinedReply(cand))
	}
	return true
}

// routeClarified [F1204-19] 以狀態裡的原句分派到候選 route（重用 routeIntent，不經閘門、不叫 AI）.
// 決策 = 該候選、high、AlsoAsk false；Args 只在點到第一個候選時帶. 回 false = route 拒絕、沒有回覆.
func (h *WebhookHandler) routeClarified(ctx context.Context, m *textMessage, p *conversation.PendingIntentClarify, cand string) bool {
	clarified := *m
	clarified.text = p.Text
	clarified.state = nil
	clarified.clarified = true // [F1209-10] 已經反問過一次：記運動 / 更新身體資料路由不得再出混合句反問卡
	args := map[string]string{}
	if len(p.Candidates) > 0 && cand == p.Candidates[0] {
		maps.Copy(args, p.Args)
	}
	d := intent.Decision{Intent: cand, Confidence: intent.ConfidenceHigh, Args: args}
	return h.routeIntent(ctx, &clarified, &d)
}

// declinedReply [F1225-88] 按鈕或打字選了寫入項目、route 卻做不到時的固定句：不改成聊天.
func declinedReply(name string) string {
	switch name {
	case intent.LogMeal:
		return "這句我記不成一餐，請直接傳吃了什麼，例如「午餐吃了牛肉麵」"
	case intent.LogWorkout:
		return "這句我記不成運動，請直接打例如「跑步 30分鐘」"
	case intent.EditRecord:
		return editInvalidMessage
	default:
		return editUnavailableMessage
	}
}
