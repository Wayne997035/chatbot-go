package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// 重訓 AI 解析的上限與等待時間.
const (
	// strengthDailyLimit [F1203-06] 每人每天（台灣日）最多叫幾次重訓 AI；超過走依組數數的退路（決策 81a5d4b4）.
	strengthDailyLimit = 20
)

// loadingSecondsFor [F1203-23] 輸入中動畫秒數由 AI 逾時推得：向上取 5 的倍數，夾在 LINE 允許的 5–60 秒
// （https://developers.line.biz/en/docs/messaging-api/use-loading-indicator/；5 的倍數見 meal_text_handler.go）.
func loadingSecondsFor(timeout time.Duration) int {
	secs := int((timeout + time.Second - 1) / time.Second)
	secs = (secs + 4) / 5 * 5
	return min(max(secs, 5), 60)
}

// WithStrength [F1203-10] 啟用重訓 AI 解析；p 為 nil（AI 停用）時重訓句照規則與依組數數的退路處理.
func (h *WebhookHandler) WithStrength(p *fitness.StrengthParser) *WebhookHandler {
	h.strength = p
	return h
}

// strengthRoutable [F1203-13] 規則抓得到時間的組數句也要交給 stepWorkout 的 AI 路徑：含組數句型且含重訓動作詞或活動為重訓/划船.
// 條件與 stepWorkout 的前置（非問句、不含意圖提示字）及 strengthStep 的計畫判斷刻意同值：
// 交棒了卻被同一條件拒收，這句就沒有人記.
// [F1215-44][F1215-46] 計畫字與重訓訊號只看做完的那段（workoutDone）.
func strengthRoutable(text string, now time.Time) bool {
	done, _ := workoutDone(text, now)
	return !nutrition.LooksLikeQuestion(text) && !intent.PassesGate(text) && !nutrition.LooksLikePlan(done) && fitness.NeedsStrengthAI(done)
}

// workoutDayAt [F1215-46] 運動句的日期：句中未來字之前那段（做完的那段，決策 2a70fb42 ②）沒有任何紀錄訊號
// （「今天休息 明天跑步 30分鐘」，有量的只有明天那段）= 整句是之後的計畫，當未來日處理；其餘照整句判
// （未來字之後還寫了別天 → 照舊一句兩日拒收，不默默丟掉那天）.
func workoutDayAt(text string, now time.Time) (int, fitness.DayStatus) {
	if done, cut := fitness.DonePart(text, now); cut && !fitness.HasRecordSignal(done) {
		return 0, fitness.DayFuture
	}
	return fitness.ParseDayAt(text, now)
}

// workoutDone [F1215-46] 運動只記做完的那段：句中附註（fitness.DonePart）之前那段；沒有時，句中「下週X」附註前面那段
// 自己就有紀錄訊號（「昨天跑步30分鐘 下週三跑5公里」）也只拿那段 —— 前面沒訊號的照舊整句（「前幾天 下週要比賽 跑步 30分鐘」，ea8ee93a ②）.
func workoutDone(text string, now time.Time) (string, bool) {
	done, cut := fitness.DonePart(text, now)
	if before, ok := fitness.SplitAtWeekNote(done, now); ok && fitness.HasRecordSignal(before) {
		done, cut = before, true // [F1215-52] 「今天跑步30分鐘 下週三跑5公里 明天休息」：明天切完，前段裡的下週附註照樣切
	}
	if before, ok := workoutBeforeAsk(done); ok {
		return before, true
	}
	return done, cut
}

var (
	// reAskClause 以空白與標點切開的子句；句尾問號跟著子句，才判得出是不是問句.
	reAskClause = regexp.MustCompile(`[^\s，,。；;、！!？?]+[？?]*`)
	// reAskAmount 子句裡第一個「數字加單位」的位置.
	reAskAmount = regexp.MustCompile(`(?i)[0-9０-９.．零一二兩三四五六七八九十百半]+\s*個?半?\s*(?:分|小時|鐘頭|公里|km|k|組|下|秒|次|大?卡)`)
)

// lastAsk 最後一個符合 match 的問句子句的位置；沒有回 -1.
func lastAsk(text string, clauses [][]int, match func(string) bool) int {
	for i := len(clauses) - 1; i > 0; i-- {
		if c := text[clauses[i][0]:clauses[i][1]]; nutrition.LooksLikeQuestion(c) && match(c) {
			return i
		}
	}
	return -1
}

// workoutBeforeAsk [F1223-30] 「今天跑步30分鐘 再跑10公里會不會太多」只記 30 分鐘：問句裡的量還沒做.
// 照舊看整句：問句前面沒有量（「跑步了 30分鐘可以燃脂嗎」）、量緊接在前一個量後面（「30分鐘 5公里夠嗎」）、量前面有「了」（「又跑了10公里」）.
func workoutBeforeAsk(text string) (string, bool) {
	clauses := reAskClause.FindAllStringIndex(text, -1)
	ask := lastAsk(text, clauses, fitness.HasRecordSignal)
	if ask < 0 || fitness.HasRecordSignal(text[clauses[ask][1]:]) {
		return text, false
	}
	amount := reAskAmount.FindStringIndex(text[clauses[ask][0]:clauses[ask][1]])
	if amount == nil {
		return text, false
	}
	lead := text[clauses[ask][0] : clauses[ask][0]+amount[0]] // 量前面的字；「再跑 10公里」的動作在前一個子句
	for i := ask - 1; i >= 0; i-- {
		c := text[clauses[i][0]:clauses[i][1]]
		if fitness.HasRecordSignal(c) {
			return text[:clauses[i][1]], lead != "" && !strings.Contains(lead, "了")
		}
		if lead == "" {
			lead = c
		}
	}
	return text, false
}

// mealBeforeAsk [F1223-30] 「今天吃了一個漢堡 再吃一個會不會太多」只估第一個：「再」開頭的問句還沒吃；
// 「再加一顆蛋 熱量多少」的蛋是吃了才問，照舊看整句.
func mealBeforeAsk(text string) (string, bool) {
	clauses := reAskClause.FindAllStringIndex(text, -1)
	ask := lastAsk(text, clauses, func(c string) bool { return strings.HasPrefix(c, "再") && !strings.Contains(c, "了") })
	if ask < 0 || nutrition.SaysEaten(text[clauses[ask][1]:]) {
		return text, false
	}
	before := text[:clauses[ask-1][1]]
	return before, nutrition.HasMealContent(before)
}

// mealDonePart [F1215-46] 記餐只記吃過的那段：句中「明天」前面有今天 / 過去的日期，或那段明說吃過（「午餐吃了牛肉麵 明天再吃」，
// 決策 0183b061 例句）→ 只拿那段；回傳要估算的文字與這句是不是計畫（有計畫字，或切完只剩日期與餐別：「今天午餐 明天吃雞腿便當」）.
func mealDonePart(text string, now time.Time) (string, bool) {
	done := text
	before, found, anchored := fitness.SplitAtFuture(text, now)
	cut := found && (anchored || nutrition.SaysEaten(before))
	if cut {
		done = before
	}
	// 句中「下週X」附註（[F1215-52] 含明天切完的前段裡那個）：前面那段自己像一餐才切（「午餐吃了牛肉麵 下週再吃」）
	if wb, ok := fitness.SplitAtWeekNote(done, now); ok && nutrition.HasMealContent(wb) {
		done, cut = wb, true
	}
	if before, ok := mealBeforeAsk(done); ok {
		done = before
	}
	return done, nutrition.LooksLikePlan(done) || (cut && !nutrition.HasMealContent(done))
}

// answerDonePart [F1215-46] 追問的回答（做了幾組、份量補充）只取做完的那段：第一個句中未來字或「下週X」附註之前；
// 前一句已經說了做過 / 吃過，回答裡的明天 / 下週之後一律是附註，不需要日期錨點；句首的未來字不切（整句照舊判未來）.
func answerDonePart(text string, now time.Time) string {
	return answerCut(text, now, false)
}

// durationAnswerPart [F1215-54] 「多久呢」的回答：句中未來字要有日期錨點才算附註（決策 94d9db97，同 0c097103）——
// 「30分鐘 明天早上」「30分鐘 明天繼續」沒有錨點 → 不切，整段交日期判斷判未來不記；「昨天 30分鐘 明天 1公里」照切.
// [F1215-59] stated = 原句講過日期（「昨天游泳」）：那個日期就是錨點，回答裡的明天是附註（決策 22466aff）.
func durationAnswerPart(text string, now time.Time, stated bool) string {
	return answerCut(text, now, !stated)
}

// answerCut 回答的切法：未來字（needAnchor 時要錨點）與「下週X」附註取較前面的切點；
// [F1215-53] 切掉的後段另寫了日期（「30分鐘 明天再游 昨天的」「…前幾天的」）就不切 —— 整段交日期判斷
// （一句兩日拒收、出日期卡），不默默丟掉那天（987d1248 ②）.
func answerCut(text string, now time.Time, needAnchor bool) string {
	done := text
	if before, found, anchored := fitness.SplitAtFuture(text, now); found {
		if needAnchor && !anchored {
			return text // [F1215-58] 沒錨點的明天 = 整句是之後的計畫，不再找下週附註切（「30分鐘 下週三 明天早上」）
		}
		done = before
	}
	if before, found := fitness.SplitAtWeekNote(done, now); found {
		done = before
	}
	if done != text && laterPartHasDate(text, done, now) {
		return text
	}
	return done
}

// laterPartHasDate [F1215-53][F1215-57] 整句比切完的前段多了日期：一句兩日、說不清楚的日期、早於 14 天的日期（11/20），或多出一個標準日期.
func laterPartHasDate(text, done string, now time.Time) bool {
	_, st := fitness.ParseDayAt(text, now)
	return st == fitness.DayConflict || st == fitness.DayVague || st == fitness.DayUnsupported ||
		len(fitness.ExplicitDaysAt(text, now)) > len(fitness.ExplicitDaysAt(done, now))
}

// withText [F1215-46] 換掉文字的複本：記錄步驟只看做完的那段，路由器手上的原句（後面的問答步驟要用）不動.
func (m *textMessage) withText(text string) *textMessage {
	if text == m.text {
		return m
	}
	c := *m
	c.text = text
	return &c
}

// ruleRecordable [F1203-13] 規則（fitness.Parse）本來就記得起來：有活動且有明寫的時間、距離或熱量.
func ruleRecordable(p *fitness.Parsed) bool {
	return p.Activity != nil && p.HasAmount()
}

// 活動表（fitness.activities）裡重訓與划船的正名；兩者同屬走重訓路徑的活動.
const (
	strengthActivityName = "重訓"
	rowingActivityName   = "划船"
)

// activityIsStrength 文字對到的活動是重訓或划船.
func activityIsStrength(text string) bool {
	a := fitness.FindActivity(text)
	return a != nil && (a.Name == strengthActivityName || a.Name == rowingActivityName)
}

// fallbackOK [F1203-06] 依組數數的退路只在句子有重訓訊號時啟用：只有句型的「我買了兩組沙發」不記成重訓.
func fallbackOK(text string) bool {
	return fitness.HasStrengthLexicon(text) || activityIsStrength(text)
}

// [F1203-40] 沒寫入（或非 AI 寫入）的出口名稱，log 與回傳值共用.
const (
	exitQuestion       = "question"
	exitIntentGate     = "intent_gate"
	exitPlan           = "plan"
	exitDayFuture      = "day_future"
	exitDayConflict    = "day_conflict"
	exitDayUnsupported = "day_unsupported"
	exitPassed         = "passed"
	exitGuide          = "guide"
	exitRuleRecorded   = "rule_recorded"
	exitSetsFallback   = "sets_fallback"
	exitImplausible    = "implausible"
	exitWriteFailed    = "write_failed"
	exitAskDuration    = "ask_duration"
	exitAskSets        = "ask_sets" // [F1203-53] 回問組數（含 [F1203-54] 只有次數）
)

// [F1203-40] log 的 ai 欄取值.
const (
	aiOK          = "ok"
	aiOff         = "off"
	aiBudget      = "budget"
	aiDailyLimit  = "daily_limit"
	aiFailed      = "failed"
	aiNotStrength = "not_strength"
	aiEstInvalid  = "estimate_invalid"
	aiSkipped     = "skipped"
	aiOutOfRange  = "out_of_range" // [F1204-25] AI 答了結構合格的明細、但數值超出範圍：拒收
)

// logWorkoutNotRecorded [F1203-40] 句子像重訓卻沒記成（或非 AI 寫入）時留一行 log，只帶出口、AI 狀態與字數：
// NEVER 帶原文、動作名、userID（使用者文字不進 log）.
func logWorkoutNotRecorded(exit, aiState, text string) {
	if !fitness.LooksLikeStrength(text) {
		return
	}
	slog.Info("workout-like text not recorded", "exit", exit, "ai", aiState, "text_len", utf8.RuneCountInString(text))
}

// strengthEntry 一筆要寫入的重訓紀錄的材料.
type strengthEntry struct {
	details     []workout.Exercise
	durationMin float64
	estimate    *fitness.StrengthEstimate // nil = 使用者寫了總時間，不印「依組數估算」
	comment     string
	source      string
	fallback    bool
}

// durationBasis [F1203-25] 分鐘的來源：使用者寫了總時間（estimate 為 nil）→ user；依組數估算（AI 明細估算與組數退路）→ estimate.
func (e *strengthEntry) durationBasis() string {
	if e.estimate == nil {
		return workout.DurationBasisUser
	}
	return workout.DurationBasisEstimate
}

// strengthStep [F1203-06] stepWorkout 通過既有前置後的重訓流程：回傳 true 表示已處理.
// 順序：重訓訊號 → 計畫句 → AI（額度 → 每日計數 → 解析）→ 規則結果 → 非運動 → 依組數數的退路.
func (h *WebhookHandler) strengthStep(ctx context.Context, m *textMessage) bool {
	ctx = withProfileNote(ctx, m.text)
	strong := fitness.LooksLikeStrength(m.text)
	sport := fitness.LooksLikeWorkout(m.text)
	// [F1203-37] 日期先判：未來日是計畫，不記錄、不叫 AI、不回教學句（取代 plan 與 guide 的出口）；
	// 一句兩個日期或大前天（像運動才處理）回固定句、不寫入、不叫 AI.
	day, stop, handled := h.dayRoute(ctx, m, strong, sport)
	if stop {
		return handled
	}
	// [F1215-44][F1215-46] 日期判完只看做完的那段：句中附註不讓整句變計畫，明天那段不送 AI、不記.
	done, _ := workoutDone(m.text, h.dailyNow())
	m = m.withText(done)
	strong, sport = fitness.LooksLikeStrength(m.text), fitness.LooksLikeWorkout(m.text)
	if !strong {
		return h.guideOrPass(ctx, m, sport, exitPassed, aiSkipped)
	}
	if nutrition.LooksLikePlan(m.text) {
		return h.guideOrPass(ctx, m, sport, exitPlan, aiSkipped)
	}
	// [F1203-53] 動作詞加重量但完全沒有可數的東西（「我今天深蹲60公斤」）：回問組數、不寫入；日期與計畫句已在前面判過.
	// [F1204-32] 決策 542908f9：重量超限（「深蹲 600公斤」）先拒收，不先問組數.
	if fitness.NeedsSetsAnswer(m.text) {
		h.askStrengthSetsOrReject(ctx, m)
		return true
	}
	// [F1203-39] 有動作詞卻沒有任何數字：AI 不可能產生合法明細（估算會被擋），不燒額度與等待，直接放行.
	if !fitness.HasRecordSignal(m.text) {
		return h.guideOrPass(ctx, m, sport, exitPassed, aiSkipped)
	}
	res, ok, aiState := h.parseStrength(ctx, m)
	if ok {
		exit, good := h.applyStrengthResult(ctx, m, &res, day.offset)
		if good {
			if exit != "" { // AI 解析成功但數值不合理 / 寫入失敗；寫入成功 = 0 行 log
				logWorkoutNotRecorded(exit, aiOK, m.text)
			}
			return true
		}
		aiState = aiEstInvalid
		res.Kind = "" // 估算失敗視同 AI 失敗（不是「AI 答了非重訓」）
	}
	if h.rejectOverLimit(ctx, m, &res, aiState) {
		return true
	}
	parsed := fitness.Parse(m.text)
	if ruleRecordable(parsed) {
		exit := h.recordWorkout(ctx, m.userID, m.replyToken, parsed, workout.SourceText, day)
		logWorkoutNotRecorded(exitOrOK(exit, exitRuleRecorded), aiState, m.text)
		return true
	}
	if res.Kind != "" {
		return h.guideOrPass(ctx, m, sport, exitPassed, aiState)
	}
	// [F1203-54] 只有次數沒有組數（「槓鈴 20公斤 空槓 10下」）：AI 成功的在上面已照 AI 記；AI 失敗、關閉或額度用完時回問組數，不猜一組.
	if fitness.RepsOnlyNeedsSets(m.text) {
		h.askStrengthSets(ctx, m)
		return true
	}
	if fallbackOK(m.text) {
		if c, good := fitness.CountSetsRule(m.text); good {
			logWorkoutNotRecorded(exitOrOK(h.replyFallback(ctx, m, c, day.offset), exitSetsFallback), aiState, m.text)
			return true
		}
	}
	return h.guideOrPass(ctx, m, sport, exitPassed, aiState)
}

// rejectOverLimit [F1204-25][F1204-26] 超限重訓句的唯一拒收出口（決策 506208d7；放在規則與組數退路之前，超限句不論規則記不記得起來都拒收）：
// 回 implausibleWorkoutMessage、不寫入、不落問答；log 只帶出口、AI 狀態與字數；回傳 true = 已拒收.
// 第 1 層：AI 答了結構合格的明細、數值超出範圍（不走退路）.
// 第 2 層：AI 沒給可用答案（停用、失敗、額度、時間不足）、句子有重訓訊號且規則讀得到的字面超限；AI 答 other / none 時尊重 AI.
func (h *WebhookHandler) rejectOverLimit(ctx context.Context, m *textMessage, res *fitness.StrengthResult, aiState string) bool {
	if res.OutOfRange {
		return h.replyOverLimit(ctx, m, aiOutOfRange)
	}
	if res.Kind == "" && fallbackOK(m.text) && fitness.ExceedsStrengthLimits(m.text) {
		return h.replyOverLimit(ctx, m, aiState)
	}
	return false
}

// replyOverLimit [F1204-25][F1204-26] 兩層共用的拒收回覆（既有字串與按鈕，不新增回覆字串）與 log.
func (h *WebhookHandler) replyOverLimit(ctx context.Context, m *textMessage, aiState string) bool {
	_ = h.line.ReplyText(ctx, m.replyToken, implausibleWorkoutMessage, activityQuickReplies()...)
	logWorkoutNotRecorded(exitImplausible, aiState, m.text)
	return true
}

// askStrengthSetsOrReject [F1204-32] 回問組數之前先判上限（決策 542908f9）：超限走 replyOverLimit（不叫重訓 AI、不建回問狀態，
// log 的 ai 欄 = skipped 因為 AI 沒被叫），否則照舊回問組數.不另判 fallbackOK：NeedsSetsAnswer 已要求動作詞（詞表的子集）.
func (h *WebhookHandler) askStrengthSetsOrReject(ctx context.Context, m *textMessage) {
	if fitness.ExceedsStrengthLimits(m.text) {
		h.replyOverLimit(ctx, m, aiSkipped)
		return
	}
	h.askStrengthSets(ctx, m)
}

// dayRoute [F1203-37] strengthStep 最前面的日期判斷：stop=true 時 handled 就是 strengthStep 的回傳值.
// 未來日是計畫：不記錄、不叫 AI、不回教學句（取代 plan 與 guide 的出口）；像運動且帶紀錄訊號才回「這次沒有記錄」固定句，沒有訊號或不像運動的閒聊（「明天開會 2 小時」）落意圖/問答；
// 一句兩個日期或超過 14 天前（像運動且帶紀錄訊號才處理；沒有訊號的閒聊落問答）回固定句、不寫入、不叫 AI；
// [F1214-21] 沒說清楚是哪一天（DayVague）條件同未來日：出日期卡、不寫入，沒有訊號的閒聊照舊往下走；其餘回要寫入的日期偏移（0 到 -14）.
func (h *WebhookHandler) dayRoute(ctx context.Context, m *textMessage, strong, sport bool) (wd workoutDay, stop, handled bool) {
	offset, day := workoutDayAt(m.text, h.dailyNow()) // [F1214-20] 注入的時鐘，不看真實時間；[F1215-46] 只看做完的那段
	switch {
	case day == fitness.DayFuture && (strong || sport) && fitness.HasRecordSignal(m.text):
		h.rejectFuture(ctx, m.replyToken, m.text)
		return workoutDay{}, true, true
	case day == fitness.DayFuture:
		logWorkoutNotRecorded(exitDayFuture, aiSkipped, m.text)
		return workoutDay{}, true, false
	case day == fitness.DayVague && (strong || sport) && fitness.HasRecordSignal(m.text):
		// [F1214-21] 沒說清楚是哪一天：出日期卡、不記；條件同未來日，沒有紀錄訊號的閒聊照舊往下走.
		markRecordSkipAnswer(ctx, skipFollowUp)
		return workoutDay{}, true, h.askDayClarify(ctx, m, intent.LogWorkout)
	case (day == fitness.DayConflict || day == fitness.DayUnsupported) && (strong || sport) && fitness.HasRecordSignal(m.text):
		h.rejectDay(ctx, m.replyToken, m.text, day)
		return workoutDay{}, true, true
	}
	return workoutDay{offset: offset, stated: day == fitness.DayOK}, false, false // [F1214-48] 原句有沒有講日期（含今天）一路帶到等時長狀態
}

// exitOrOK [F1203-40] 寫入函式回 "" = 寫入成功，這時 log 的出口取 ok 值（規則記成、組數退路記成）；否則沿用沒寫入的出口.
func exitOrOK(failExit, okExit string) string {
	if failExit == "" {
		return okExit
	}
	return failExit
}

// guideOrPass [F1203-38] 只有「有運動名且帶紀錄訊號（數字加單位）」才回固定教學句；
// 沒有訊號的運動閒聊（「看來運動不夠多」）回 false，讓訊息往下走意圖/問答.
// [F1203-40] 兩種結果都留一行 log（像重訓才印）：passExit 是沒回教學句時的出口，回了教學句且 passExit 為 passed 時記 guide.
func (h *WebhookHandler) guideOrPass(ctx context.Context, m *textMessage, sport bool, passExit, aiState string) bool {
	if !sport || !fitness.HasRecordSignal(m.text) {
		logWorkoutNotRecorded(passExit, aiState, m.text)
		return false
	}
	exit := passExit
	if exit == exitPassed {
		exit = exitGuide
	}
	logWorkoutNotRecorded(exit, aiState, m.text)
	_ = h.line.ReplyText(ctx, m.replyToken, workoutGuideMessage, activityQuickReplies()...)
	return true
}

// parseStrength [F1203-06] 叫 AI 一次；任一前置不過（parser 為 nil、這則訊息的額度用完、每日 20 次用完）都視為失敗（Kind 為空）.
// 順序固定：額度 → 每日計數 → 輸入中 → 解析；額度用完不白扣每日計數.
// aiState 是 [F1203-40] log 的 ai 欄：ok / off / budget / daily_limit / failed / not_strength.
func (h *WebhookHandler) parseStrength(ctx context.Context, m *textMessage) (res fitness.StrengthResult, ok bool, aiState string) {
	// [F1204-23] AI 階段時限：只套在下面解析呼叫的子 ctx；時間不夠視同額度不足，排在每日計數之前（不白扣次數）.
	d, stageOK := aiStageTimeout(ctx, h.strength.Timeout())
	switch {
	case h.strength == nil:
		return fitness.StrengthResult{}, false, aiOff
	case !stageOK:
		return fitness.StrengthResult{}, false, aiBudget
	case !ai.CanSpend(ctx, false):
		return fitness.StrengthResult{}, false, aiBudget
	case !h.withinDailyLimit(ctx, "strength:count", m.userID, h.limits.strength()):
		return fitness.StrengthResult{}, false, aiDailyLimit
	}
	// [F1203-23] 動畫秒數由 AI 逾時推得，涵蓋整段等待.
	if err := h.line.StartLoading(ctx, m.userID, loadingSecondsFor(d)); err != nil {
		slog.Debug("start loading animation", "error", err)
	}
	pctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	res, ok = h.strength.Parse(pctx, m.text)
	// log 只記類別、動作數與供應商，不記原文、動作名、評價或 userID.
	slog.Info("strength parsed", "kind", res.Kind, "exercises", len(res.Exercises), "provider", res.Provider)
	switch {
	case ok:
		return res, true, aiOK
	case res.Kind != "":
		return res, false, aiNotStrength
	default:
		return res, false, aiFailed
	}
}

// applyStrengthResult [F1203-06] AI 回了重訓明細：使用者寫了總時間照寫的記，否則依組數估算.
// good=false = 估算不成立（視同 AI 失敗）；good=true 時 exit 為 "" = 寫入成功，否則是沒寫入的 exit.
func (h *WebhookHandler) applyStrengthResult(
	ctx context.Context, m *textMessage, res *fitness.StrengthResult, dayOffset int,
) (exit string, good bool) {
	var est *fitness.StrengthEstimate
	var e fitness.StrengthEstimate
	if res.TotalMinutes <= 0 {
		var estOK bool
		if e, estOK = fitness.EstimateFromExercises(res.Exercises); !estOK {
			return "", false
		}
		est = &e
	}
	// [F1203-41] 最終分鐘的決策抽到 fitness.FinalMinutes（評測共用）.
	duration := fitness.FinalMinutes(*res, e)
	return h.recordStrength(ctx, m.userID, m.replyToken, res, duration, est, dayOffset), true
}

// replyFallback [F1203-06] AI 不可用時依組數數：超出範圍回數字不合理句、不記；回傳 "" = 已寫入，否則是沒寫入的 exit.
func (h *WebhookHandler) replyFallback(ctx context.Context, m *textMessage, c fitness.SetCount, dayOffset int) string {
	est, good := fitness.EstimateFromCount(c)
	if !good {
		_ = h.line.ReplyText(ctx, m.replyToken, implausibleWorkoutMessage, activityQuickReplies()...)
		return exitImplausible
	}
	return h.recordSetsFallback(ctx, m.userID, m.replyToken, &est, dayOffset)
}

// recordStrength [F1203-06] AI 解析成功的重訓紀錄：Source=ai、附動作明細與評價；回傳值同 writeStrength.
func (h *WebhookHandler) recordStrength(
	ctx context.Context, userID, replyToken string, res *fitness.StrengthResult, durationMin float64, est *fitness.StrengthEstimate,
	dayOffset int,
) string {
	return h.writeStrength(ctx, userID, replyToken, &strengthEntry{
		details: res.Exercises, durationMin: durationMin, estimate: est, comment: res.Comment, source: workout.SourceAI,
	}, dayOffset)
}

// recordSetsFallback [F1203-06] 依組數數的退路：Source=text、沒有明細與評價；回傳值同 writeStrength.
func (h *WebhookHandler) recordSetsFallback(
	ctx context.Context, userID, replyToken string, est *fitness.StrengthEstimate, dayOffset int,
) string {
	return h.writeStrength(ctx, userID, replyToken, &strengthEntry{
		durationMin: est.DurationMin, estimate: est, source: workout.SourceText, fallback: true,
	}, dayOffset)
}

// writeStrength [F1203-06] 兩條重訓寫入路徑共用的寫入段，順序與 recordWorkout 相同：
// 數值檢查 → blockedByErasure → Insert → guardAfterWrite（只補刪這次寫的那筆）→ 失敗回覆 → 今日合計 → 快速回覆.
// 回傳 "" = 已寫入；否則是沒寫入的 exit（implausible / write_failed）.
func (h *WebhookHandler) writeStrength(ctx context.Context, userID, replyToken string, e *strengthEntry, dayOffset int) string {
	weight := h.weightOf(ctx, userID)
	calories := fitness.StrengthCalories(e.durationMin, weight)
	if !fitness.Plausible(e.durationMin, 0, calories) {
		_ = h.line.ReplyText(ctx, replyToken, implausibleWorkoutMessage, activityQuickReplies()...)
		return exitImplausible
	}
	// [F1203-34] now 取一次（h.dailyNow），DoneAt 依日期往前推，CreateTime 與今日合計用同一個 now.
	now := h.dailyNow()
	doneAt := nutrition.MealTime(now, "", dayOffset)
	w := &workout.Workout{
		UserID: userID, Activity: strengthActivityName, DurationMin: e.durationMin, Calories: calories,
		Source: e.source, Details: e.details, DurationBasis: e.durationBasis(), DoneAt: doneAt, CreateTime: now,
	}
	dayLabel := nutrition.DayPrefix(doneAt, now)
	// [F1203-16] 寫入段走共用 helper（與 recordWorkout 同一份）.
	if !h.writeWorkoutRecord(ctx, userID, replyToken, w, now, func(todayBurned float64) string {
		return fitness.FormatStrengthReply(fitness.StrengthReply{
			Workout: w, WeightKG: weight, TodayBurned: todayBurned, Estimate: e.estimate, Fallback: e.fallback, Comment: e.comment,
			DayLabel: dayLabel,
		})
	}) {
		return exitWriteFailed
	}
	return ""
}
