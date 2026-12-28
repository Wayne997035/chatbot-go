package webhook

import (
	"chatbot-go/internal/assistant/recordedit"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/line"
	"chatbot-go/internal/models"
	"chatbot-go/internal/redact"
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// [F1225-80] 反問之後使用者自己打字：同一次分類判斷「在回答」或「在講別的」，在回答就執行卡上選的項目.

// 打字回答沒有執行任何項目時的固定句，不含使用者輸入.
const (
	pendingNotRecordedMessage = "好，這句先不記錄"
	pendingOneAtATimeMessage  = "一次只能選一個，請把剛剛那句再傳一次"
	expiredCardMessage        = "這張卡片已經用過或過期了；如果剛剛那句沒記到，再傳一次就好"
	supplementClashMessage    = "補充的內容我沒辦法一起算，這句先不記錄；請把要記的整句重新傳一次"
)

// staleCardLabels [F1225-89] 反問卡按鈕送出的字；四個通知指令除外（過期後照樣執行指令）.
var staleCardLabels = buildStaleCardLabels()

func buildStaleCardLabels() map[string]bool {
	labels := map[string]bool{clarifyBoth: true, clarifyJustAsking: true}
	for name, label := range intentClarifyLabels {
		switch name {
		case intent.WeatherWarningOn, intent.WeatherWarningOff, intent.QuakeOn, intent.QuakeOff:
		default:
			labels[label] = true
		}
	}
	return labels
}

// stepStaleClarify [F1225-89] AI 未設定時不攔，行為照舊.
func (h *WebhookHandler) stepStaleClarify(ctx context.Context, m *textMessage) bool {
	if m.state != nil || h.intent == nil || !staleCardLabels[m.text] {
		return false
	}
	_ = h.line.ReplyText(ctx, m.replyToken, expiredCardMessage)
	return true
}

// pendingAsk [F1225-80] 剛剛那張反問卡：原句、問句、選項，加上卡片自己的狀態（intent 與 day 擇一）.
type pendingAsk struct {
	text, question string
	options        []string
	intent         *conversation.PendingIntentClarify
	day            *conversation.PendingDayClarify
}

// expectAnswer [F1225-80] 讓這則訊息帶著反問內容去分類；舊狀態沒有選項或 AI 未設定時不帶.
func (h *WebhookHandler) expectAnswer(m *textMessage, p *pendingAsk) {
	if len(p.options) > 0 && h.intent != nil {
		m.pending = p
	}
}

// saveAsk [F1225-84] 存反問卡狀態（刪除資料守門、寫後複查）；回 true = 已回覆，呼叫端不得再出卡.
// 存不了就照舊只出卡（按鈕照常，打字接不上）.
func (h *WebhookHandler) saveAsk(ctx context.Context, userID, replyToken string, p *conversation.PendingIntentClarify) bool {
	if h.blockedByErasure(ctx, userID, replyToken) {
		return true
	}
	if !h.convManager.Available() {
		return false
	}
	err := h.convManager.Set(ctx, userID, &conversation.State{Type: conversation.TypeIntentClarify, IntentClarify: p})
	if h.guardAfterWrite(ctx, userID, replyToken, h.undoState(userID)) {
		return true
	}
	if err != nil {
		slog.Error("set clarify card state", "error", redact.Error(err))
	}
	return false
}

// runPendingAnswer [F1225-80] 分類器判定這句在回答反問：依選到的項目數執行；一定會回覆.
// [F1226-40] 說那是別人吃的、別人做的，分類器選了也當作都不要，不看它判的意圖：一律明講沒有記錄.
func (h *WebhookHandler) runPendingAnswer(ctx context.Context, m *textMessage, d *intent.Decision) {
	if slices.ContainsFunc(d.Pick, func(n int) bool { return n > 0 && othersDidIt(m.text, m.pending.candidate(n-1)) }) {
		_ = h.line.ReplyText(ctx, m.replyToken, pendingNotRecordedMessage)
		return
	}
	switch len(d.Pick) {
	case 0:
		h.answerWithoutPick(ctx, m, d)
	case 1:
		h.runPicked(ctx, m, d.Pick[0]-1, d.Add)
	case 2:
		h.runBothPicked(ctx, m, d.Pick, d.Add)
	default:
		h.replyOneAtATime(ctx, m)
	}
}

func (h *WebhookHandler) replyOneAtATime(ctx context.Context, m *textMessage) {
	_ = h.line.ReplyText(ctx, m.replyToken, pendingOneAtATimeMessage)
}

// answerWithoutPick [F1225-82] 在回答但沒選任何一項：讀類以併過的句子問答，其他回固定句、什麼都不寫.
func (h *WebhookHandler) answerWithoutPick(ctx context.Context, m *textMessage, d *intent.Decision) {
	if !isWriteIntent(d.Intent) && d.Intent != intent.None && d.Intent != intent.Chitchat {
		h.answer(ctx, m.userID, mergedSentence(m.pending.text, m.text), m.replyToken, m.editTried)
		return
	}
	msg := pendingNotRecordedMessage
	if p := m.pending.intent; p != nil && p.Kind == conversation.IntentClarifyPick {
		msg = editCancelledMessage
		h.dropCandidates(ctx, m.userID, p.Nonce)
	}
	_ = h.line.ReplyText(ctx, m.replyToken, msg)
}

// dropCandidates [F1225-85] 使用者說了不要：候選卡的暫存一併取走，舊按鈕再按只會回「已過期」.
func (h *WebhookHandler) dropCandidates(ctx context.Context, userID, nonce string) {
	if h.editStore == nil {
		return
	}
	if _, err := h.editStore.Take(ctx, userID, nonce, h.dailyNow()); err != nil && !errors.Is(err, recordedit.ErrNotFound) {
		slog.Error("drop declined candidates", "store", h.storeKind(), "error", redact.Error(err))
	}
}

// candidate 第 i 個選項對應的意圖；「只是問問」與改紀錄候選卡回空字串.
func (p *pendingAsk) candidate(i int) string {
	switch {
	case p.day != nil:
		return p.day.Intent
	case p.intent != nil && p.intent.Kind != conversation.IntentClarifyPick && i < len(p.intent.Candidates):
		return p.intent.Candidates[i]
	}
	return ""
}

// pickedDay 日期卡上第 i 個日期；不是日期卡回空字串.
func (p *pendingAsk) pickedDay(i int) string {
	if p.day == nil || i >= len(p.day.Days) {
		return ""
	}
	return p.day.Days[i]
}

// addsMore [F1226-40] 回答除了選項還講了別的，要併進原句：分類器說有、講到日子，或有認不出的字（分類器可能漏標）.
func (h *WebhookHandler) addsMore(p *pendingAsk, day, answer string, add bool) bool {
	now := h.dailyNow()
	answer = withoutDateNoun(answer)
	_, status := fitness.ParseDayAt(answer, now)
	return add || status != fitness.DayNone ||
		!fitness.OnlyPicks(p.text, answer, p.options, now, p.answerDay(day, now))
}

// supplementClashes [F1226-40] 回答講的別的內容和原句併起來會記錯：不寫入，請使用者整句重傳. 不看分類器的旗標，它可能漏標.
// day 是選到的日期，沒有日期卡時是空字串.
//   - 併不進去的（身體資料、加進上一餐、調整份量、日期卡、混合卡、原句已有數值或補充帶否定的運動）：只有確定沒講別的內容才寫.
//   - 照併的（通用卡的餐點、沒有數值的運動）：提到日子時，只准是在改這一筆的日子；說不要記或在反問的不寫.
func (h *WebhookHandler) supplementClashes(p *pendingAsk, name, day, answer string) bool {
	now := h.dailyNow()
	answer = withoutDateNoun(answer)
	picked := p.answerDay(day, now)
	more := !fitness.OnlyPicks(p.text, answer, p.options, now, picked)
	switch name {
	case intent.UpdateProfile:
		return more
	case intent.AddToMeal, intent.AdjustPortion: // 只用卡上存的內容，回答多講的不會有人看.
		return !p.onlyRepeats(name, answer, now)
	case intent.LogWorkout:
		if fitness.ActivityDiffers(p.text, answer) {
			return true
		}
		if fitness.HasValue(p.text) || fitness.Negates(answer) {
			return more
		}
		// 補上的量會直接記下來，後面不一定有別的判斷：還講了認不出的內容（「是我表哥跑的，30分鐘」）就不寫.
		if fitness.HasRecordSignal(answer) && !fitness.OnlyAddsAmount(answer, p.options, now) {
			return true
		}
	case intent.LogMeal:
		if fitness.Refuses(answer) {
			return true
		}
	default:
		return false
	}
	if picked != nil {
		return more
	}
	_, status := fitness.ParseDayAt(answer, now)
	return fitness.MentionsFuture(answer, now) || status != fitness.DayNone && more
}

// pickVerbs 講「選這一項」的動詞；只在這兩項認，不放進共用的字.
var pickVerbs = map[string]*regexp.Regexp{
	intent.AddToMeal:     regexp.MustCompile(`再加|加入|加進去|加進|加上去|加上|加到|加|上[一1]餐|剛剛那餐|[一1]下`),
	intent.AdjustPortion: regexp.MustCompile(`改成|改|調整|份量|[一1]下`),
}

var (
	// foodCountRe 食物的數量（一杯、2顆、半碗）；要有量詞，「三明治」「八寶粥」不是.
	foodCountRe = regexp.MustCompile(`(?:[\d.]+|[零一二兩两三四五六七八九十半]+)\s*[大中小]?[杯碗個个顆颗份片瓶罐盤盘包條条根塊块粒支串盒張张球匙隻只]半?`)
	// ordinalRe 在指哪一項、不是數量的說法（數字已轉成阿拉伯數字）：第一個、這一個、兩個都加.
	ordinalRe = regexp.MustCompile(`第\d+[個项項]?|[前後那這][1一]個|2個(?:都|[1一]起)`)
	// samePortionRe 重講份量的字.
	samePortionRe = regexp.MustCompile(`^[只吃喝了]*(?:[一1]半|半份|[兩两二2]倍|雙份)$`)
)

// repeats part 是不是在重講卡上那件事：改份量要是原句講過的份量；加點要講到卡上全部的食物（只挑其中一樣不算，會連另一樣一起加進去），
// 有講數量時也要和卡上的一樣（卡上一杯、回答「加兩杯」不算）.
func (p *pendingAsk) repeats(name, part string) bool {
	if name == intent.AdjustPortion {
		return samePortionRe.MatchString(part) && strings.Contains(p.text, part)
	}
	if p.intent == nil {
		return false
	}
	food, counts := splitFoodCounts(part)
	want, wantCounts := splitFoodCounts(p.intent.Args["food"])
	if len(counts) == 0 {
		return food != "" && food == want
	}
	return (food == "" || food == want) && slices.Equal(counts, wantCounts)
}

// splitFoodCounts 食物去掉數量與空白後的字，與依序出現的數量（中文數字先轉成阿拉伯數字；「第一個」「兩個都」是在選，不是數量）.
func splitFoodCounts(food string) (bare string, counts []string) {
	s := strings.Join(strings.Fields(fitness.NormalizeNumbers(food)), "")
	s = ordinalRe.ReplaceAllString(s, "")
	return foodCountRe.ReplaceAllString(s, ""), foodCountRe.FindAllString(s, -1)
}

// onlyRepeats 回答除了選 name 的動詞與重講卡上那件事，沒有講別的；講了別的數量（「加兩個」「兩個加進去」「改兩個」）或今天以外的日子也不算.
func (p *pendingAsk) onlyRepeats(name, answer string, now time.Time) bool {
	var rest strings.Builder
	for _, part := range pickVerbs[name].Split(answer, -1) {
		if p.repeats(name, strings.Trim(part, "，,。！!～~ ")) {
			continue
		}
		if _, counts := splitFoodCounts(part); len(counts) > 0 {
			return false
		}
		rest.WriteString(part)
	}
	today := 0
	return fitness.OnlyPicks(p.text, rest.String(), p.options, now, &today)
}

// withoutDateNoun 「第二個日期」的「日期」是在指選項，拿掉才不會被當成日子的線索.
func withoutDateNoun(answer string) string { return strings.ReplaceAll(answer, "日期", "") }

// answerDay 補充講的日子必須等於哪一天：日期卡是選到的那天，混合卡（不看補充）是原句那天；通用卡會把補充併進原句，不限.
func (p *pendingAsk) answerDay(day string, now time.Time) *int {
	if day == "" {
		if p.intent == nil || p.intent.Kind != conversation.IntentClarifyMixed {
			return nil
		}
		day = p.text
	}
	off, _ := fitness.ParseDayAt(day, now)
	return &off
}

// runPicked [F1225-80] 執行選到的一項（i 從 0 起算）；超出選項範圍不執行任何事.
func (h *WebhookHandler) runPicked(ctx context.Context, m *textMessage, i int, add bool) {
	p := m.pending
	if i < 0 || i >= len(p.options) {
		h.replyOneAtATime(ctx, m)
		return
	}
	add = h.addsMore(p, p.pickedDay(i), m.text, add)
	if h.supplementClashes(p, p.candidate(i), p.pickedDay(i), m.text) {
		_ = h.line.ReplyText(ctx, m.replyToken, supplementClashMessage)
		return
	}
	text := p.text
	if add {
		text = mergedSentence(p.text, m.text)
	}
	if p.options[i] == clarifyJustAsking {
		h.answer(ctx, m.userID, text, m.replyToken, m.editTried)
		return
	}
	if m.pending.day != nil {
		h.runPickedDay(ctx, m, i, text)
		return
	}
	if p := m.pending.intent; p != nil && p.Kind == conversation.IntentClarifyMixed {
		h.runPickedMixed(ctx, m, i)
		return
	} else if p != nil && p.Kind == conversation.IntentClarifyPick {
		h.runPickedEdit(ctx, m, i)
		return
	}
	h.runPickedCandidate(ctx, m, i, text)
}

// runPickedEdit [F1225-85] 候選卡：取出暫存後走與按鈕同一條，出確認卡；按確認才寫.
func (h *WebhookHandler) runPickedEdit(ctx context.Context, m *textMessage, i int) {
	if h.editStore == nil {
		_ = h.line.ReplyText(ctx, m.replyToken, editUnavailableMessage)
		return
	}
	p, err := h.editStore.Take(ctx, m.userID, m.pending.intent.Nonce, h.dailyNow())
	if err != nil {
		h.replyStoreErr(ctx, m.replyToken, "take", err, editExpiredMessage)
		return
	}
	h.pickCandidate(ctx, m.userID, m.replyToken, i, p)
}

// runPickedMixed [F1225-84] 混合卡：以該選項按鈕送出的字當原句分派，忽略補充、不叫分類.
func (h *WebhookHandler) runPickedMixed(ctx context.Context, m *textMessage, i int) {
	p := m.pending.intent
	if i >= len(p.Candidates) || i >= len(p.ButtonTexts) {
		h.replyOneAtATime(ctx, m)
		return
	}
	cand := p.Candidates[i]
	picked := &conversation.PendingIntentClarify{Text: p.ButtonTexts[i], Candidates: p.Candidates}
	run := func(c context.Context) bool { return h.routeClarified(c, m, picked, cand) }
	if !h.replyQuoted(ctx, m, p.Text, run) {
		_ = h.line.ReplyText(ctx, m.replyToken, declinedReply(cand))
	}
}

// runPickedDay [F1225-83] 選到第 i 個日期；卡片跨過午夜後最舊那天可能已超出可補記範圍.
func (h *WebhookHandler) runPickedDay(ctx context.Context, m *textMessage, i int, text string) {
	p := m.pending.day
	if i >= len(p.Days) {
		h.replyOneAtATime(ctx, m)
		return
	}
	if off, ok := fitness.DateOnlyAt(p.Days[i], h.dailyNow()); ok && off < -fitness.DayWindow {
		_ = h.line.ReplyText(ctx, m.replyToken, dayTooOldMessage)
		return
	}
	picked := *p
	picked.Text = text
	run := func(c context.Context) bool { return h.routeDayClarified(c, m, &picked, p.Days[i]) }
	if !h.replyQuoted(ctx, m, p.Text, run) {
		_ = h.line.ReplyText(ctx, m.replyToken, declinedReply(p.Intent))
	}
}

// runPickedCandidate 通用反問卡的候選：身體資料一律只用原句解析.
func (h *WebhookHandler) runPickedCandidate(ctx context.Context, m *textMessage, i int, text string) {
	p := m.pending.intent
	if p == nil || i >= len(p.Candidates) {
		h.replyOneAtATime(ctx, m)
		return
	}
	cand := p.Candidates[i]
	picked := *p
	if cand != intent.UpdateProfile {
		picked.Text = text
	}
	run := func(c context.Context) bool { return h.routeClarified(c, m, &picked, cand) }
	var done bool
	if cand == intent.EditRecord { // 改紀錄回的是確認卡，不加引號.
		done = run(ctx)
	} else {
		done = h.replyQuoted(ctx, m, p.Text, run)
	}
	if !done {
		_ = h.line.ReplyText(ctx, m.replyToken, declinedReply(cand))
	}
}

// runBothPicked [F1225-86] 選了兩項：兩項都是純記錄類才一起做（通用卡與混合卡）.
func (h *WebhookHandler) runBothPicked(ctx context.Context, m *textMessage, pick []int, add bool) {
	p := m.pending.intent
	if p == nil || p.Kind == conversation.IntentClarifyPick {
		h.replyOneAtATime(ctx, m)
		return
	}
	names := make([]string, 0, len(pick))
	for _, n := range pick {
		if n < 1 || n > len(p.Candidates) || !writeVetoScope[p.Candidates[n-1]] {
			h.replyOneAtATime(ctx, m)
			return
		}
		names = append(names, p.Candidates[n-1])
	}
	add = h.addsMore(m.pending, "", m.text, add)
	if slices.ContainsFunc(names, func(name string) bool { return h.supplementClashes(m.pending, name, "", m.text) }) {
		_ = h.line.ReplyText(ctx, m.replyToken, supplementClashMessage)
		return
	}
	both := *p
	if add && p.Kind == "" { // 身體資料仍只用原句；混合卡忽略補充.
		merged := mergedSentence(p.Text, m.text)
		both.ButtonTexts = make([]string, len(p.Candidates))
		for i, c := range p.Candidates {
			both.ButtonTexts[i] = merged
			if c == intent.UpdateProfile {
				both.ButtonTexts[i] = p.Text
			}
		}
	}
	h.replyQuoted(ctx, m, p.Text, func(c context.Context) bool {
		h.recordBoth(c, m, &both, names)
		return true
	})
}

// recordBoth [F1225-86] 兩項都做、合成一次回覆：身體資料先，其他依卡上順序；某一項做不到就換成它的固定句.
// 快速回覆掛在最後一則，取記餐那段原本的；沒有記餐段才取最後一段的.
// 每項的原句取 ButtonTexts 的對應位置，沒有就用 p.Text.
func (h *WebhookHandler) recordBoth(ctx context.Context, m *textMessage, p *conversation.PendingIntentClarify, names []string) {
	ordered := slices.Clone(p.Candidates)
	ordered = slices.DeleteFunc(ordered, func(c string) bool { return !slices.Contains(names, c) })
	slices.SortStableFunc(ordered, func(a, b string) int { return profileRank(a) - profileRank(b) })
	var out []any
	var mealQR, lastQR *models.QuickReply
	hasMeal := false
	for _, name := range ordered {
		one := *p
		if i := slices.Index(p.Candidates, name); i < len(p.ButtonTexts) {
			one.Text = p.ButtonTexts[i]
		}
		cctx, rc := line.WithReplyCapture(ctx)
		done := h.routeClarified(cctx, m, &one, name)
		msgs := rc.Messages()
		if !done {
			msgs = []any{models.NewText(declinedReply(name))}
		}
		if done && name == intent.UpdateProfile {
			ctx = withProfileHandled(ctx)
		}
		for _, msg := range msgs {
			lastQR = quickReplyOf(msg)
			out = append(out, withQuickReply(msg, nil))
		}
		if name == intent.LogMeal && len(msgs) > 0 {
			mealQR, hasMeal = quickReplyOf(msgs[len(msgs)-1]), true
		}
	}
	if len(out) == 0 {
		return
	}
	out = out[:min(len(out), alsoAskMaxMessages)]
	if hasMeal {
		lastQR = mealQR
	}
	out[len(out)-1] = withQuickReply(out[len(out)-1], lastQR)
	_ = h.line.Reply(ctx, m.replyToken, out...)
}

// profileRank 身體資料排第一.
func profileRank(name string) int {
	if name == intent.UpdateProfile {
		return 0
	}
	return 1
}

// mergedSentence [F1225-80] 「原句（補充：回答）」；超過輸入上限時截原句的尾巴.
func mergedSentence(original, answer string) string {
	suffix := "（補充：" + answer + "）"
	keep := max(maxInputRunes-utf8.RuneCountInString(suffix), 0)
	return truncateRunes(truncateRunes(original, keep)+suffix, maxInputRunes)
}

// replyQuoted [F1225-80] 收下 run 的回覆，第一則文字前面加上原句引號，再一次回覆；run 回 false 表示沒處理.
func (h *WebhookHandler) replyQuoted(ctx context.Context, m *textMessage, original string, run func(context.Context) bool) bool {
	cctx, rc := line.WithReplyCapture(ctx)
	if !run(cctx) {
		return false
	}
	if msgs := quoteFirst(rc.Messages(), askAbout(withAIStage(ctx), original, "")); len(msgs) > 0 {
		_ = h.line.Reply(ctx, m.replyToken, msgs...)
	}
	return true
}

// quoteFirst 第一則是文字就在前面加一行引號，否則在最前面插一則；總數不超過一次回覆的上限.
func quoteFirst(msgs []any, quote string) []any {
	if len(msgs) == 0 || quote == "" {
		return msgs
	}
	if first, ok := msgs[0].(models.TextMessage); ok {
		if strings.HasPrefix(first.Text, quote) { // 追問句自己已經引用原句.
			return msgs
		}
		first.Text = quote + "\n" + first.Text
		msgs[0] = first
		return msgs
	}
	msgs = append([]any{models.NewText(quote)}, msgs...)
	return msgs[:min(len(msgs), alsoAskMaxMessages)]
}
