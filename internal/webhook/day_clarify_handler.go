package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/redact"
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// [F1214-19] 「是哪一天？」反問卡：句子沒說清楚是哪一天（fitness.DayVague）時出日期按鈕，按了才記；做法照 clarify_handler.go 的反問卡.
const (
	// dayTooOldMessage 太舊（或沒有可選的日期）的固定句；固定句不含使用者輸入.
	dayTooOldMessage = "只能補記今天起往前 14 天內的紀錄"
	dayClarifyPrompt = "是哪一天？"
	// dayClarifyBadFormatPrompt [F1214-42] 亂打日期寫法（12-10、12.10…）時的問句，附正確寫法；固定句不含使用者輸入.
	dayClarifyBadFormatPrompt = "是哪一天？日期請寫成 12/10 這樣"
	// dayClarifyNoStateMessage 狀態後端不可用、存不了反問卡時，請使用者把日期寫進句子.
	dayClarifyNoStateMessage = "是哪一天？請把日期寫進句子，例如「12/10 跑步 30 分鐘」"
	// dayClarifyReplyMaxRunes 接得回原句的回覆最長字數（「12月10日」「上週三」這類）.
	dayClarifyReplyMaxRunes = 12
	// dayClarifyMaxDates LINE 快速回覆上限 13 顆：日期最多 12 顆 + 「取消」.
	dayClarifyMaxDates = 12
)

var dayClarifyWeekdays = [...]string{"日", "一", "二", "三", "四", "五", "六"}

// dayClarifyButtons 候選日期按鈕：label「12/10(三)」，送出「12/10」，最後一顆「取消」.
func dayClarifyButtons(offsets []int, now time.Time) []models.QuickReplyItem {
	today, _ := nutrition.DayRange(now)
	if len(offsets) > dayClarifyMaxDates {
		offsets = offsets[:dayClarifyMaxDates]
	}
	items := make([]models.QuickReplyItem, 0, len(offsets)+1)
	for _, off := range offsets {
		d := today.AddDate(0, 0, off)
		md := fmt.Sprintf("%d/%d", int(d.Month()), d.Day())
		items = append(items, models.MessageItem(fmt.Sprintf("%s(%s)", md, dayClarifyWeekdays[d.Weekday()]), md))
	}
	return append(items, models.MessageItem(keywordCancel, keywordCancel))
}

// askDayClarify [F1214-19] 出「是哪一天？」卡（仿 askIntentClarify）：沒有候選日 → 太舊固定句（不存狀態）→ 刪除資料守門
// → 狀態後端不可用 → 存狀態 → 寫入後複查 → 回卡片. 原句只存在狀態後端，NEVER 進 log. 回傳值永遠是 true.
func (h *WebhookHandler) askDayClarify(ctx context.Context, m *textMessage, intentName string) bool {
	now := h.dailyNow()
	offsets := fitness.DayCandidatesAt(m.text, now)
	if len(offsets) == 0 {
		_ = h.line.ReplyText(ctx, m.replyToken, dayTooOldMessage)
		return true
	}
	if h.blockedByErasure(ctx, m.userID, m.replyToken) {
		return true
	}
	if !h.convManager.Available() {
		_ = h.line.ReplyText(ctx, m.replyToken, dayClarifyNoStateMessage)
		return true
	}
	prompt := dayClarifyPrompt
	if fitness.BadDateFormat(m.text, now) { // [F1214-42] 只有亂打日期寫法才加提示
		prompt = dayClarifyBadFormatPrompt
	}
	buttons := dayClarifyButtons(offsets, now)
	pending := &conversation.PendingDayClarify{Text: m.text, Intent: intentName, Question: prompt}
	for _, b := range buttons[:len(buttons)-1] { // [F1225-83] 最後一顆是「取消」.
		pending.Options = append(pending.Options, b.Action.Label)
		pending.Days = append(pending.Days, b.Action.Text)
	}
	err := h.convManager.Set(ctx, m.userID, &conversation.State{Type: conversation.TypeDayClarify, DayClarify: pending})
	// 寫入之後才發現使用者已刪除資料：整份對話狀態清掉（寫入回錯也複查，可能已落地）.
	if h.guardAfterWrite(ctx, m.userID, m.replyToken, h.undoState(m.userID)) {
		return true
	}
	if err != nil {
		slog.Error("set day clarify state", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, m.replyToken, dayClarifyNoStateMessage)
		return true
	}
	slog.Info("day clarify card", "candidates", len(offsets))
	// [F1225-90] 退路進來的 ctx 沒有 AI 標記，問句不加引號.
	_ = h.line.ReplyText(ctx, m.replyToken, askAbout(ctx, m.text, prompt), buttons...)
	return true
}

// answerDayClarify [F1214-19] 對話狀態為 TypeDayClarify 時的回覆；回 false = 這則訊息當新訊息往下處理（狀態已清）.
// 順序：清狀態 → 取消 → 整句只是一個兩週內的日期 → 把日期接回原句重派（不叫分類 AI、不經閘門）；
// [F1225-83] 其他打字交給分類器判斷是不是在回答.
func (h *WebhookHandler) answerDayClarify(ctx context.Context, m *textMessage) bool {
	h.clearState(ctx, m.userID)
	if m.state == nil || m.state.DayClarify == nil {
		return false
	}
	p := m.state.DayClarify
	if cancelWords[m.text] {
		_ = h.line.ReplyText(ctx, m.replyToken, clarifyCancelled)
		return true
	}
	reply := strings.TrimFunc(m.text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("，。！", r) })
	off, ok := fitness.DateOnlyAt(reply, h.dailyNow())
	if utf8.RuneCountInString(reply) > dayClarifyReplyMaxRunes || !ok || off > 0 {
		h.expectAnswer(m, &pendingAsk{text: p.Text, question: p.Question, options: p.Options, day: p})
		return false
	}
	if off < -fitness.DayWindow { // [F1215-39] 卡片最舊那顆跨過午夜才按（-14 變 -15）：回太舊固定句，不把日期字當新訊息送問答
		_ = h.line.ReplyText(ctx, m.replyToken, dayTooOldMessage)
		return true
	}
	return h.dispatchDayClarified(ctx, m, p, reply)
}

// dispatchDayClarified [F1214-19] 把使用者回的日期接回原句，以狀態裡的意圖重派.
// route 拒絕 → 回該意圖的固定句；NEVER 回 false，否則日期字會被當新訊息送去分類.
// [F1215-10] 接回句由 fitness.ReplaceDateWords 產生：原句第一個日期片段換成按下的日期、其餘日期片段（含線索）刪掉，
// 所以重派時只剩一個標準日期、沒有線索，不會再被判成反問（SE1214-R3-01：原句連同線索字原樣接上日期會又出同一張卡）；
// 修在這一層，NEVER 在 ParseDayAt 或三個呼叫端加旁路旗標.
func (h *WebhookHandler) dispatchDayClarified(ctx context.Context, m *textMessage, p *conversation.PendingDayClarify, reply string) bool {
	if !h.routeDayClarified(ctx, m, p, reply) {
		_ = h.line.ReplyText(ctx, m.replyToken, declinedReply(p.Intent))
	}
	return true
}

// routeDayClarified 重派本身（重用 routeIntent）；回 false = route 拒絕、沒有回覆.
func (h *WebhookHandler) routeDayClarified(ctx context.Context, m *textMessage, p *conversation.PendingDayClarify, reply string) bool {
	clarified := *m
	text, ok := joinClarifiedDate(p.Intent, p.Text, reply, h.dailyNow())
	if !ok {
		msg := dayConflictMessage
		if p.Intent == intent.LogMeal {
			msg = mealDayConflictMessage
		}
		_ = h.line.ReplyText(ctx, m.replyToken, msg)
		return true
	}
	clarified.text = text
	clarified.state = nil
	clarified.clarified = true
	d := intent.Decision{Intent: p.Intent, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}
	return h.routeIntent(ctx, &clarified, &d)
}

// joinClarifiedDate 把選到的日期接回原句；回 false = 做過的事和之後的計畫混在一起、分不出哪些該記，要請使用者分開傳.
// 句中「明天…」那一段（到下一個空白或標點）是還沒做的事：
//   - 前面沒東西可記、「明天」那段也不是運動或餐點，後面才是做過的事 → 整句接（「前幾天 明天要比賽 跑步30分鐘」）.
//   - 後面還有別的話，或那段自己就混著做過的事 → 不猜（「…雞腿飯 明天要量體重 還有一杯珍奶」）.
//   - 其餘從「明天」切掉（「上週跑步30分鐘 明天跑步1小時」只記 30 分鐘）.
//
// 打字回答帶的「（補充：…）」留著.
func joinClarifiedDate(name, text, reply string, now time.Time) (string, bool) {
	body, extra, hasExtra := strings.Cut(text, "（補充：")
	before, found, _ := fitness.SplitAtFuture(body, now)
	if !found {
		return fitness.ReplaceDateWords(text, now, reply), true
	}
	later := strings.TrimPrefix(body, before)
	plan, rest := cutPlanClause(later)
	joined := fitness.ReplaceDateWords(before, now, reply)
	c := workoutClauses
	if name == intent.LogMeal {
		c = mealClauses
	}
	glued := strings.HasPrefix(later, plan)
	switch {
	case c.record(rest) && !c.done(before, joined, reply) && !c.plans(plan):
		return fitness.ReplaceDateWords(text, now, reply), true
	case c.leftover(rest), mixesDone(plan), glued && c.plans(plan):
		return "", false
	}
	if hasExtra {
		joined += "（補充：" + extra
	}
	return joined, true
}

// clauseRules 接回日期時怎麼看一段話，運動與餐點各一份.
type clauseRules struct {
	record   func(part string) bool                  // 自己就是一筆紀錄
	plans    func(plan string) bool                  // 「明天」那段講的是運動／餐點
	leftover func(rest string) bool                  // 「明天」那段後面還有不能丟的話
	done     func(before, joined, reply string) bool // 「明天」前面有東西可記
}

var workoutClauses = clauseRules{
	record: func(part string) bool {
		return fitness.HasRecordSignal(part) && fitness.Parse(part).Activity != nil
	},
	plans: func(plan string) bool {
		return fitness.HasRecordSignal(plan) || fitness.Parse(plan).Activity != nil
	},
	leftover: func(rest string) bool { // 只剩量（明天跑步 1小時）是計畫的一部分
		return hasWords(rest) && !onlyAmount.MatchString(rest)
	},
	done: func(before, _, _ string) bool { return fitness.HasRecordSignal(before) },
}

var mealClauses = clauseRules{
	record:   nutrition.MentionsMeal,
	plans:    nutrition.MentionsMeal,
	leftover: hasWords,
	done: func(before, joined, reply string) bool {
		return nutrition.MentionsMeal(before) || nutrition.HasMealContent(strings.Replace(joined, reply, "", 1))
	},
}

// onlyAmount 整段只有數字與單位，沒有別的事（「還打太極1小時」不算）.
var onlyAmount = regexp.MustCompile(
	`(?i)^(?:[\s\p{P}\d零一二兩两三四五六七八九十百半幾几]|小時|小时|分鐘|分钟|分|[個个]|公里|公尺|km|公斤|kg|[組组下次圈]|大?卡)+$`)

func hasWords(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// cutPlanClause 從「明天…」開頭的後段取出計畫那一段（到下一個空白或標點）與其餘.
func cutPlanClause(later string) (plan, rest string) {
	notWord := func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) }
	later = strings.TrimLeftFunc(later, notWord)
	if i := strings.IndexFunc(later, notWord); i >= 0 {
		return later[:i], later[i:]
	}
	return later, ""
}

// mixesDone 「明天」那段自己又接了別的事（明天要比賽所以晚上先游泳、明天要量體重還有一杯珍奶、明天要減肥了晚上只有一顆蘋果）：
// 可能也講了做過的事. 句尾的「了」不算.
func mixesDone(plan string) bool {
	return joinsAnother.MatchString(strings.TrimSuffix(plan, "了"))
}

var joinsAnother = regexp.MustCompile(`所以|因此|了|[還还只又]`)
