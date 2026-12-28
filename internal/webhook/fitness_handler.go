package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/reqid"
	"chatbot-go/internal/storage/database/meal"
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"
)

// 運動與統計關鍵字.
const (
	keywordLogWorkout    = "記運動"
	keywordToday         = "今日統計"
	keywordWeek          = "本週統計"
	keywordDeleteWorkout = "刪除上一筆運動"
	keywordProfile       = "身體資料"
	keywordDeleteData    = "刪除我的資料"
	keywordConfirm       = "確認"
	keywordConfirmDelete = "確認刪除"
	keywordCancel        = "取消"
)

var (
	todayAliases   = map[string]bool{keywordToday: true, "今天消耗": true, "熱量收支": true, "今日熱量": true}
	weekAliases    = map[string]bool{keywordWeek: true, "週統計": true, "這週統計": true, "運動紀錄": true}
	profileAliases = map[string]bool{keywordProfile: true, "我的資料": true, "設定身體資料": true}
	confirmWords   = map[string]bool{keywordConfirm: true, "確認記錄": true, "確認刪除": true, "好": true, "對": true, "是": true, "ok": true}
)

// WithFitness 啟用運動紀錄；規則優先：重訓句規則記不了、或含組數句型的重訓句才叫 AI（見 WithStrength）.
func (h *WebhookHandler) WithFitness(workoutRepo WorkoutStore, profileRepo ProfileStore) *WebhookHandler {
	h.workoutRepo = workoutRepo
	h.profileRepo = profileRepo
	return h
}

// WithAlertHistory [F241-11] 設定警報推播紀錄的清除者；刪除資料時一併清掉.
func (h *WebhookHandler) WithAlertHistory(e AlertHistoryEraser) *WebhookHandler {
	h.alertHistory = e
	return h
}

// WithLIFF 設定 LIFF 統計頁網址；統計回覆會多一個「看圖表」按鈕.
func (h *WebhookHandler) WithLIFF(url string) *WebhookHandler {
	h.liffURL = url
	return h
}

// withChartButton 有 LIFF 時在最前面加「看圖表」.
func (h *WebhookHandler) withChartButton(items []models.QuickReplyItem) []models.QuickReplyItem {
	if h.liffURL == "" {
		return items
	}
	return append([]models.QuickReplyItem{models.URIItem("看圖表", h.liffURL)}, items...)
}

func statsQuickReplies() []models.QuickReplyItem {
	return []models.QuickReplyItem{
		models.MessageItem("今日統計", keywordToday),
		models.MessageItem("本週統計", keywordWeek),
		models.MessageItem("記運動", keywordLogWorkout),
		models.CameraItem("拍食物"),
	}
}

func activityQuickReplies() []models.QuickReplyItem {
	items := make([]models.QuickReplyItem, 0, len(fitness.QuickActivities))
	for _, a := range fitness.QuickActivities {
		items = append(items, models.MessageItem(a, a))
	}
	return items
}

func durationQuickReplies(activity string) []models.QuickReplyItem {
	items := []models.QuickReplyItem{}
	if activity == fitness.ActivityRunning || activity == fitness.ActivityWalking {
		items = append(items, models.MessageItem("3 公里", "3公里"), models.MessageItem("5 公里", "5公里"))
	}
	for _, m := range []int{15, 30, 45, 60, 90} {
		label := fmt.Sprintf("%d 分鐘", m)
		items = append(items, models.MessageItem(label, fmt.Sprintf("%d分鐘", m)))
	}
	return append(items, models.MessageItem("取消", keywordCancel))
}

// confirmQuickReplies 確認與取消按鈕；按下確認送出 sendText.
func confirmQuickReplies(label, sendText string) []models.QuickReplyItem {
	return []models.QuickReplyItem{models.MessageItem("✅ "+label, sendText), models.MessageItem("❌ 取消", keywordCancel)}
}

// handleFitnessKeyword 處理運動、統計、身體資料相關文字；回傳 true 表示已處理.
func (h *WebhookHandler) handleFitnessKeyword(ctx context.Context, userID, text, replyToken string) bool {
	if h.workoutRepo == nil {
		return false
	}
	switch {
	case text == keywordLogWorkout:
		_ = h.line.ReplyText(ctx, replyToken, "做了什麼運動？點選或直接輸入，例如「跑步 5公里 30分鐘」「重訓 1小時」", activityQuickReplies()...)
	case todayAliases[text]:
		h.replyTodayStats(ctx, userID, replyToken)
	case weekAliases[text]:
		h.replyWeekStats(ctx, userID, replyToken)
	case text == keywordDeleteWorkout:
		h.deleteLatestWorkout(ctx, userID, replyToken)
	case profileAliases[text]:
		h.replyProfile(ctx, userID, replyToken)
	case text == keywordDeleteData:
		h.askDeleteData(ctx, userID, replyToken)
	default:
		return h.handleWorkoutText(ctx, userID, text, replyToken)
	}
	return true
}

// profileNotUpdatedNote [F1203-50] 句子同時有明寫的身體資料關鍵字、但被當成運動或餐點記錄時，附在記錄回覆尾端的固定提醒（不含使用者輸入）.
const profileNotUpdatedNote = "\n（身體資料沒有更新；要改請另外傳「體重 70」）"

// profileNoteKey [F1203-50] ctx 裡「這句帶身體資料關鍵字」旗標的 key.
type profileNoteKey struct{}

// withProfileNote [F1203-50] 句子有 體重/身高/年齡/性別 關鍵字時，在 ctx 記一個旗標，記錄回覆就會附上 profileNotUpdatedNote.
func withProfileNote(ctx context.Context, text string) context.Context {
	if !fitness.HasProfileKeyword(text) {
		return ctx
	}
	return context.WithValue(ctx, profileNoteKey{}, true)
}

// profileHandledKey [F1225-86] ctx 裡「身體資料已處理」旗標的 key.
type profileHandledKey struct{}

// withProfileHandled [F1225-86] 同一則已經另外處理身體資料（兩個都記），記餐或運動回覆不再附「沒有更新」.
func withProfileHandled(ctx context.Context) context.Context {
	return context.WithValue(ctx, profileHandledKey{}, true)
}

// profileNote [F1203-50] 回覆尾端要附的提醒；沒有旗標回空字串.
func profileNote(ctx context.Context) string {
	if done, _ := ctx.Value(profileHandledKey{}).(bool); done {
		return ""
	}
	if on, _ := ctx.Value(profileNoteKey{}).(bool); on {
		return profileNotUpdatedNote
	}
	return ""
}

// sexNotUpdatedNote [F1208-95] 決策 cbf13ec3 H：句子有性別關鍵字、但根修規則拒寫（整句不是純身體資料、有問號、否定…）時，附在回覆尾端的固定提示（不含使用者輸入）.
const sexNotUpdatedNote = "\n（性別沒有更新；要設定請只傳「性別女」或「性別男」）"

// sexHintKey [F1208-95] ctx 裡「這句的性別沒有被寫入」旗標的 key.
type sexHintKey struct{}

// withSexHint [F1208-95] 入口設一次：句子有性別關鍵字且 ParseProfile 不會寫入性別時，在 ctx 記旗標；
// 讀的出口只有四處（answerWith 兩個回覆、updateProfile 的「已更新」、askWorkoutOrProfile 的反問卡），記錄類回覆已有 profileNotUpdatedNote，不疊第二句.
func withSexHint(ctx context.Context, text string) context.Context {
	if !fitness.SexKeywordRejected(text) {
		return ctx
	}
	return context.WithValue(ctx, sexHintKey{}, true)
}

// sexHint [F1208-95] 回覆尾端要附的設定提示；沒有旗標回空字串.
func sexHint(ctx context.Context) string {
	if on, _ := ctx.Value(sexHintKey{}).(bool); on {
		return sexNotUpdatedNote
	}
	return ""
}

// profileUpdateArgs [F1208-91] 規則解析出的欄位格式化成 AI 路徑 args 的同一個形狀（數字字串、sex 英文值），給 vetoThirdPersonFields 在原文找數字記號.
// [F1214-13] 原文寫「70.0」「六十五」時，第三人比對以數值比、並對正規化後的原文再判一次（thirdPersonNearNormalized），所以也否決（原本是已知殘餘，決策 dc4326fb E）.
func profileUpdateArgs(u *fitness.ProfileUpdate) map[string]string {
	args := map[string]string{}
	if u.WeightKG > 0 {
		args["weight_kg"] = strconv.FormatFloat(u.WeightKG, 'f', -1, 64)
	}
	if u.HeightCM > 0 {
		args["height_cm"] = strconv.FormatFloat(u.HeightCM, 'f', -1, 64)
	}
	if u.Age > 0 {
		args["age"] = strconv.Itoa(u.Age)
	}
	if u.Sex != "" {
		args["sex"] = u.Sex
	}
	return args
}

// vetoLegacyProfile [F1208-91][F1208-94] 退路與混合句按鈕的第三人否決：與 AI 路徑 routeUpdateProfile 同一個 vetoThirdPersonFields（詞表只有一份）；
// [F1208-97] 再加右側歸屬檢查（只在退路與按鈕；AI 路徑不加，決策 6756ddbd）.
// text 必須是使用者原文（按鈕文字已丟掉「朋友」）；回被否決欄位清零後的 update；log 只記欄位數、不記原文.
func vetoLegacyProfile(ctx context.Context, text string, u fitness.ProfileUpdate) fitness.ProfileUpdate {
	args := profileUpdateArgs(&u)
	// 左側否決先跑（Go 由左到右求值），右側只處理仍非零的欄位，兩者相加不重算；對調只會讓 log 的 fields 數虛高.
	if n := vetoThirdPersonFields(text, args, &u) + vetoRightAttributedFields(text, args, &u); n > 0 {
		slog.InfoContext(ctx, "legacy profile third-person veto", "fields", n, reqid.Attr(ctx))
	}
	return u
}

// mealRoutable [F1203-55] 這句是「帶身體資料關鍵字的記餐句」：不看記餐功能有沒有開 —— 沒開時往下落到問答、身體資料不變，
// 不能因為記餐關閉就把餐點句裡的體重寫進去. 餐別詞只認句首，所以先拿掉關鍵字片段再判（「我體重50公斤 晚餐吃便當」）.
func (h *WebhookHandler) mealRoutable(text string) bool {
	if !fitness.HasProfileKeyword(text) {
		return false
	}
	// 贅字清單含「了」，會把「吃了」剝成「吃」，所以兩種剝法各判一次.
	return nutrition.LooksLikeMealLog(fitness.StripProfileKeywords(text)) ||
		nutrition.LooksLikeMealLog(fitness.StripProfileKeywordsAndFillers(text))
}

// 運動句同時帶身體資料關鍵字時的反問（固定句、固定按鈕名稱，不含使用者輸入）.
const (
	workoutOrProfileAskMessage   = "這句同時有運動和身體資料，要記哪一個？"
	workoutOrProfileSplitMessage = "這句同時有運動和身體資料，請分開傳送"
	labelRecordWorkout           = "記成運動"
	labelUpdateProfile           = "更新身體資料"
	// maxQuickReplyTextLen LINE message action text 的上限（UTF-16 code unit，見 models.TextLen）.
	maxQuickReplyTextLen = 300
)

// mixedProfileText [F1208-94] 決策 dc4326fb F：「更新身體資料」按鈕文字由欄位重組、已丟掉「朋友」，按下去走一般訊息會寫進傳訊者資料；
// 所以出按鈕前對使用者原文 text 跑第三人否決：被否決的欄位不進按鈕文字，全被否決回空字串（askWorkoutOrProfile 不出這顆）.
func mixedProfileText(ctx context.Context, text, profileText string) string {
	u, ok := fitness.ParseProfile(profileText)
	if !ok {
		return profileText
	}
	kept := vetoLegacyProfile(ctx, text, u)
	if kept == u {
		return profileText
	}
	return kept.CanonicalText()
}

// askWorkoutOrProfile [F1203-56] 反問：什麼都不寫；[F1225-84] m 非 nil（AI 路徑）時存狀態讓打字也選得到、問句加原句，nil = 無狀態.按鈕把拆好的句子當一般訊息送回來，再走既有的規則解析與範圍檢查.
// 按鈕 text 是唯一由使用者原文衍生的字串：空的、超過 300 字、或解析不出運動／身體資料的那顆不出；兩顆都不出就請使用者分開傳.
func (h *WebhookHandler) askWorkoutOrProfile(ctx context.Context, m *textMessage, replyToken, workoutText, profileText string) bool {
	var items []models.QuickReplyItem
	pending := &conversation.PendingIntentClarify{Kind: conversation.IntentClarifyMixed, Question: workoutOrProfileAskMessage}
	add := func(cand, label, text string) {
		items = append(items, models.MessageItem(label, text))
		pending.Candidates = append(pending.Candidates, cand)
		pending.Options = append(pending.Options, label)
		pending.ButtonTexts = append(pending.ButtonTexts, text)
	}
	if p := fitness.Parse(workoutText); p.Activity != nil && p.HasAmount() && usableButtonText(workoutText) {
		add(intent.LogWorkout, labelRecordWorkout, workoutText)
	}
	if _, ok := fitness.ParseProfile(profileText); ok && usableButtonText(profileText) {
		add(intent.UpdateProfile, labelUpdateProfile, profileText)
	}
	if len(items) == 0 {
		_ = h.line.ReplyText(ctx, replyToken, workoutOrProfileSplitMessage)
		return true
	}
	items = append(items, models.MessageItem("取消", keywordCancel))
	question := workoutOrProfileAskMessage
	if m != nil {
		pending.Text = m.text
		if h.saveAsk(ctx, m.userID, replyToken, pending) {
			return true
		}
		question = askAbout(withAIStage(ctx), m.text, question)
	}
	_ = h.line.ReplyText(ctx, replyToken, question+sexHint(ctx), items...) // [F1208-99] 決策 cbf13ec3 H：混合句的性別一律不寫，反問卡附設定提示
	return true
}

// usableButtonText 按鈕要送出的 text 不是空的、不超過 LINE 的 300 字上限.
func usableButtonText(text string) bool {
	// [F1203-56] LINE 以 UTF-16 code unit 計字（emoji 算 2），用 models.TextLen 而不是 rune 數.
	n := models.TextLen(text)
	return n > 0 && n <= maxQuickReplyTextLen
}

// handleWorkoutText 規則解析身體資料或運動描述.
func (h *WebhookHandler) handleWorkoutText(ctx context.Context, userID, text, replyToken string) bool {
	ctx = withProfileNote(ctx, text)
	workoutText, profileText, mixed := fitness.SplitMixedSport(text)
	// [F1203-56] 問句一律交給後面的步驟落問答：不反問、不寫身體資料、不以規則記運動（決策 c372af46）.
	// 例：「跑步 30分鐘 體重 70 會瘦嗎」「體重 70 公斤 怎麼減肥?」「跑步 30分鐘 會瘦嗎」。
	// 已知代價（user 已接受）：問句詞表含「可以」「多少」「呢」，「今天跑步 30分鐘 消耗多少」也只回答、不記.
	if nutrition.LooksLikeQuestion(text) {
		return false
	}
	// [F1203-56] 非重訓運動句加身體資料關鍵字（「跑步 30分鐘 體重 70」）：反問要記運動還是更新身體資料，什麼都不先寫.
	if mixed {
		return h.askWorkoutOrProfile(ctx, nil, replyToken, workoutText, mixedProfileText(ctx, text, profileText))
	}
	// [F1203-55] 體重等關鍵字加餐點（「我體重50公斤 午餐吃了牛肉麵」）：不在這裡寫身體資料，交給記餐步驟記餐點（回覆附提醒）.
	if h.mealRoutable(text) {
		return false
	}
	if update, ok := fitness.ParseProfile(text); ok {
		// [F1208-91] 決策 463a596b：AI 停用的退路也不把他人數值寫進傳訊者資料；全被否決就落後續步驟（與 AI 路徑的 Declined 對稱，決策 dc4326fb G）.
		update = vetoLegacyProfile(ctx, text, update)
		if update == (fitness.ProfileUpdate{}) {
			return false
		}
		h.updateProfile(ctx, userID, replyToken, &update)
		return true
	}
	parsed := fitness.Parse(text)
	if parsed.Activity == nil {
		return false
	}
	// [F1203-13] 含組數句型的重訓句即使規則抓得到時間也交給 stepWorkout 的 AI 路徑；AI 失敗時它會退回這裡本來會記的結果.
	if strengthRoutable(text, h.dailyNow()) {
		return false
	}
	if parsed.HasAmount() {
		// [F1214-20] 日期以注入的時鐘（h.dailyNow）判斷，不看真實時間.
		offset, day := fitness.ParseDayAt(text, h.dailyNow())
		switch day {
		case fitness.DayVague:
			// [F1214-21] 沒說清楚是哪一天（上週、單獨星期字）：出「是哪一天？」卡、不記；只在 HasAmount 的句子判，閒聊（「上週去健身房好累」）照舊往下走.
			markRecordSkipAnswer(ctx, skipFollowUp)
			h.askDayClarify(ctx, &textMessage{userID: userID, text: text, replyToken: replyToken}, intent.LogWorkout)
			return true
		case fitness.DayFuture:
			// [F1203-37] 未來日是計畫：不記錄、不問時長；這裡一定帶金額/時間（HasAmount），所以回「這次沒有記錄」固定句.
			h.rejectFuture(ctx, replyToken, text)
			return true
		case fitness.DayConflict, fitness.DayUnsupported:
			h.rejectDay(ctx, replyToken, text, day)
			return true
		}
		// [F1215-46] 只記做完的那段：「跑步 30 分鐘，明天繼續」只拿「跑步 30 分鐘」；那段規則記不起來就交給後面的步驟（它們同樣只看這段）.
		if done, cut := workoutDone(text, h.dailyNow()); cut {
			if parsed = fitness.Parse(done); !ruleRecordable(parsed) {
				return false
			}
		}
		// [F1214-48] 帶著原句有沒有講日期（含今天）
		wd := workoutDay{offset: offset, stated: day == fitness.DayOK}
		h.recordWorkout(ctx, userID, replyToken, parsed, workout.SourceText, wd)
		return true
	}
	if fitness.IsActivityOnly(text) {
		h.askDuration(ctx, userID, replyToken, parsed.Activity.Name, workoutDay{}) // [F1214-22] 整句只有運動名，沒有日期
		return true
	}
	return false
}

// handleFitnessConversation 處理運動相關的多輪對話；回傳 true 表示已處理.
func (h *WebhookHandler) handleFitnessConversation(
	ctx context.Context, userID, text, replyToken string, state *conversation.State,
) bool {
	switch state.Type {
	case conversation.TypeWorkoutDuration:
		h.handlePendingDuration(ctx, userID, text, replyToken, state)
	case conversation.TypeWorkoutConfirm:
		h.handlePendingConfirm(ctx, userID, text, replyToken, state)
	case conversation.TypeDeleteDataConfirm:
		h.handleDeleteDataConfirm(ctx, userID, text, replyToken)
	default:
		return false
	}
	return true
}

// workoutDay [F1214-48] 一筆運動要記到哪天：offset（0、-1…-14）與原句有沒有講日期（stated；offset 0 分不出「沒講」與「講了今天」）.
type workoutDay struct {
	offset int
	stated bool
}

// pendingWorkoutDay [F1214-48] 從等時長 / 確認狀態還原 workoutDay；舊狀態沒有 DayStated，以 DayOffset != 0 判有沒有講.
func pendingWorkoutDay(p *conversation.PendingWorkout) workoutDay {
	if p == nil {
		return workoutDay{}
	}
	return workoutDay{offset: p.DayOffset, stated: p.DayStated || p.DayOffset != 0}
}

// askDuration 問「多久呢？」；[F1214-22] day 是原句說的日期：存進 PendingWorkout.DayOffset / DayStated，收答時記到那天，沒有日期的句子傳 workoutDay{}.
func (h *WebhookHandler) askDuration(ctx context.Context, userID, replyToken, activity string, day workoutDay) {
	markRecordSkipAnswer(ctx, skipFollowUp) // [F1204-21] 使用者要先回答「多久」：記錄又問不接問答
	if !h.convManager.Available() {
		_ = h.line.ReplyText(ctx, replyToken, "請一次輸入運動與時間，例如「"+activity+" 30分鐘」")
		return
	}
	state := &conversation.State{
		Type:    conversation.TypeWorkoutDuration,
		Workout: &conversation.PendingWorkout{Activity: activity, DayOffset: day.offset, DayStated: day.stated}, // [F1214-48]
	}
	err := h.convManager.Set(ctx, userID, state)
	// [F291-03] 寫入之後才發現使用者已刪除資料：整份對話狀態清掉（寫入回錯也複查，可能已落地）.
	if h.guardAfterWrite(ctx, userID, replyToken, h.undoState(userID)) {
		return
	}
	if err != nil {
		slog.Error("set workout state", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "請一次輸入運動與時間，例如「"+activity+" 30分鐘」")
		return
	}
	_ = h.line.ReplyText(ctx, replyToken, activity+"多久呢？", durationQuickReplies(activity)...)
}

func (h *WebhookHandler) handlePendingDuration(ctx context.Context, userID, text, replyToken string, state *conversation.State) {
	if text == keywordCancel {
		h.clearState(ctx, userID)
		_ = h.line.ReplyText(ctx, replyToken, "已取消")
		return
	}
	// [F1215-46][F1215-54] 「昨天 30分鐘 明天 5公里」只記昨天 30 分鐘；日期也只看這段。原句講過日期 = 錨點（[F1215-59] 22466aff）.
	text = durationAnswerPart(text, h.dailyNow(), pendingWorkoutDay(state.Workout).stated)
	parsed := fitness.Parse(text)
	if !parsed.HasAmount() {
		_ = h.line.ReplyText(ctx, replyToken, "請輸入時間或距離，例如「30分鐘」「1小時」「5公里」", durationQuickReplies(state.Workout.Activity)...)
		return
	}
	h.clearState(ctx, userID)
	if parsed.Activity == nil {
		parsed.Activity = fitness.ActivityByName(state.Workout.Activity)
	}
	// [F1214-22] 記到原句說的那天；舊狀態沒有 dayOffset 欄位 = 0（今天）.
	// [F1214-45] 回答裡講了日期也算：原句沒講（0）用回答的；原句講了且不同天 → 一次只能記一天（決策 0fd385ce）.
	day, ok := h.durationAnswerDay(ctx, userID, text, replyToken, state)
	if !ok {
		return
	}
	h.recordWorkout(ctx, userID, replyToken, parsed, workout.SourceText, day)
}

// durationAnswerDay [F1214-45] 「多久呢？」回答的日期：回傳要記的 offset；ok = false 表示已回固定句 / 反問卡、不記.
// [F1214-48] 原句有沒有講日期看 pendingWorkoutDay（DayStated；舊狀態以 DayOffset != 0 判），講了「今天」也算.
func (h *WebhookHandler) durationAnswerDay(
	ctx context.Context, userID, text, replyToken string, state *conversation.State,
) (workoutDay, bool) {
	prior, activity := pendingWorkoutDay(state.Workout), ""
	if state.Workout != nil {
		activity = state.Workout.Activity
	}
	offset, day := fitness.ParseDayAt(text, h.dailyNow())
	switch day {
	case fitness.DayOK:
		if prior.stated && offset != prior.offset {
			h.rejectDay(ctx, replyToken, text, fitness.DayConflict)
			return workoutDay{}, false
		}
		return workoutDay{offset: offset, stated: true}, true
	case fitness.DayVague:
		if prior.stated { // [F1214-58] 原句講了日期、回答又說不清楚的日期：一次只能記一天，不出反問卡
			h.rejectDay(ctx, replyToken, text, fitness.DayConflict)
			return workoutDay{}, false
		}
		markRecordSkipAnswer(ctx, skipFollowUp)
		h.askDayClarify(ctx, &textMessage{userID: userID, text: activity + " " + text, replyToken: replyToken}, intent.LogWorkout)
		return workoutDay{}, false
	case fitness.DayFuture:
		h.rejectFuture(ctx, replyToken, text)
		return workoutDay{}, false
	case fitness.DayConflict, fitness.DayUnsupported:
		h.rejectDay(ctx, replyToken, text, day)
		return workoutDay{}, false
	}
	return prior, true
}

func (h *WebhookHandler) handlePendingConfirm(ctx context.Context, userID, text, replyToken string, state *conversation.State) {
	h.clearState(ctx, userID)
	if !confirmWords[text] || state.Workout == nil {
		_ = h.line.ReplyText(ctx, replyToken, "已取消，沒有記錄", activityQuickReplies()...)
		return
	}
	p := state.Workout
	h.recordWorkout(ctx, userID, replyToken, &fitness.Parsed{
		Activity: fitness.ActivityByName(p.Activity), DurationMin: p.DurationMin, DistanceKM: p.DistanceKM, Calories: p.Calories,
	}, workout.SourceAI, pendingWorkoutDay(p)) // [F1214-22] 同 handlePendingDuration，記到暫存的日期
}

// workoutGuideMessage [F36-05] 像在記運動、規則解析不出來時的固定教學句（決策 12c6e8e6、fcfd7d54）；不含使用者輸入.
const workoutGuideMessage = "可以這樣記：跑步 30 分鐘、游泳 1 公里"

// [F1203-37] 一句兩個日期、或日期超出前天時的固定句（不含使用者輸入）.
const (
	dayConflictMessage = "一次只能記一天的運動，請分開傳，例如「昨天 跑步 30 分鐘」"
	// dayFutureMessage [F1203-37] 帶紀錄訊號的未來日句（決策 c153cd5f）：明說沒記錄，免得使用者以為有記.
	dayFutureMessage = "這次沒有記錄（看起來是之後的計畫）；要記今天的運動請直接傳，例如「跑步 30 分鐘」"
)

// rejectDay [F1203-37] 一句兩個日期（DayConflict）或超過 14 天前（DayUnsupported，回 dayTooOldMessage）：回固定句、不寫入、不叫 AI；像重訓時留一行 log.
func (h *WebhookHandler) rejectDay(ctx context.Context, replyToken, text string, day fitness.DayStatus) {
	msg, exit := dayConflictMessage, exitDayConflict
	if day == fitness.DayUnsupported {
		msg, exit = dayTooOldMessage, exitDayUnsupported
	}
	_ = h.line.ReplyText(ctx, replyToken, msg)
	logWorkoutNotRecorded(exit, aiSkipped, text)
}

// rejectFuture [F1203-37] 帶紀錄訊號的未來日句：回固定句、不寫入、不叫 AI；像重訓時留一行 log.
func (h *WebhookHandler) rejectFuture(ctx context.Context, replyToken, text string) {
	_ = h.line.ReplyText(ctx, replyToken, dayFutureMessage)
	logWorkoutNotRecorded(exitDayFuture, aiSkipped, text)
}

// implausibleWorkoutMessage 數值不合理時的回覆.
const implausibleWorkoutMessage = "這筆數字看起來不太對（時間超過一天、距離超過 500 公里或熱量超過 10000 大卡），請再確認一次"

// recordWorkout 計算熱量、存檔並回覆；day.offset 為 0、-1、-2（今天、昨天、前天）.
// 回傳 "" = 已寫入；否則是沒寫入的 exit（供 [F1203-40] log 用）.
func (h *WebhookHandler) recordWorkout(
	ctx context.Context, userID, replyToken string, p *fitness.Parsed, source string, day workoutDay,
) string {
	dayOffset := day.offset // [F1214-48] day 一路帶到 askDuration，存進等時長狀態
	weight := h.weightOf(ctx, userID)
	duration := p.DurationMin
	// [F1203-25] 分鐘來源：使用者／App 給的 → user；距離換算出來的 → estimate；兩者皆無（只有熱量）→ 留空.
	basis := ""
	if duration > 0 {
		basis = workout.DurationBasisUser
	}
	if duration == 0 {
		duration = fitness.EstimateDuration(p.Activity, p.DistanceKM)
		if duration > 0 {
			basis = workout.DurationBasisEstimate
		}
	}
	calories := p.Calories
	fromApp := calories > 0
	if !fromApp {
		calories = fitness.Burned(p.Activity, duration, p.DistanceKM, weight)
	}
	if calories <= 0 {
		h.askDuration(ctx, userID, replyToken, p.Activity.Name, day) // [F1214-22] 帶著原句的日期，收答時記到那天
		return exitAskDuration
	}
	if !fitness.Plausible(duration, p.DistanceKM, calories) {
		_ = h.line.ReplyText(ctx, replyToken, implausibleWorkoutMessage, activityQuickReplies()...)
		return exitImplausible
	}
	// [F1203-34] now 取一次（h.dailyNow，測試可釘時鐘），DoneAt 依日期往前推、保留當下時分，CreateTime 與今日合計用同一個 now.
	now := h.dailyNow()
	doneAt := nutrition.MealTime(now, "", dayOffset)
	w := &workout.Workout{
		UserID: userID, Activity: p.Activity.Name, DurationMin: duration, DistanceKM: p.DistanceKM,
		Calories: calories, Source: source, DurationBasis: basis, DoneAt: doneAt, CreateTime: now,
	}
	dayLabel := nutrition.DayPrefix(doneAt, now)
	// [F1203-16] 寫入段（擋刪除 → 寫入 → 補刪 → 失敗回覆 → 今日合計 → 快速回覆）走共用 helper.
	if !h.writeWorkoutRecord(ctx, userID, replyToken, w, now, func(todayBurned float64) string {
		return fitness.FormatRecordedAt(w, weight, todayBurned, fromApp, dayLabel)
	}) {
		return exitWriteFailed
	}
	return ""
}

// recordScreenshot 存下運動 App 截圖讀出的紀錄.
func (h *WebhookHandler) recordScreenshot(ctx context.Context, userID, replyToken string, r *nutrition.ExerciseReading) {
	if h.workoutRepo == nil {
		_ = h.line.ReplyText(ctx, replyToken, "運動紀錄功能目前未啟用")
		return
	}
	h.recordWorkout(ctx, userID, replyToken, &fitness.Parsed{
		Activity: fitness.ActivityByName(r.Activity), DurationMin: r.DurationMin, DistanceKM: r.DistanceKM, Calories: r.Calories,
	}, workout.SourceScreenshot, workoutDay{})
}

func (h *WebhookHandler) weightOf(ctx context.Context, userID string) float64 {
	if h.profileRepo == nil {
		return 0
	}
	p, err := h.profileRepo.Get(ctx, userID)
	if err != nil || p == nil {
		return 0
	}
	return p.WeightKG
}

func (h *WebhookHandler) todayWorkouts(ctx context.Context, userID string) ([]workout.Workout, error) {
	from, to := nutrition.DayRange(time.Now())
	return h.workoutRepo.FindByUserBetween(ctx, userID, from, to)
}

func (h *WebhookHandler) replyTodayStats(ctx context.Context, userID, replyToken string) {
	from, to := nutrition.DayRange(time.Now())
	meals, workouts, err := h.loadPeriod(ctx, userID, from, to)
	if err != nil {
		slog.Error("load today stats", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "讀取統計失敗，請稍後再試")
		return
	}
	var base float64
	if h.profileRepo != nil {
		if p, err := h.profileRepo.Get(ctx, userID); err == nil {
			base = fitness.DailyBase(p)
		}
	}
	_ = h.line.ReplyText(ctx, replyToken, fitness.FormatToday(meals, workouts, base), h.withChartButton(statsQuickReplies()[1:])...)
}

const weekDays = 7

func (h *WebhookHandler) replyWeekStats(ctx context.Context, userID, replyToken string) {
	todayStart, tomorrow := nutrition.DayRange(time.Now())
	days := make([]time.Time, weekDays)
	for i := range days {
		days[i] = todayStart.AddDate(0, 0, i-(weekDays-1))
	}
	meals, workouts, err := h.loadPeriod(ctx, userID, days[0], tomorrow)
	if err != nil {
		slog.Error("load week stats", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "讀取統計失敗，請稍後再試")
		return
	}
	week := fitness.FormatWeek(fitness.Summarize(days, meals, workouts))
	_ = h.line.ReplyText(ctx, replyToken, week, h.withChartButton(statsQuickReplies())...)
}

func (h *WebhookHandler) loadPeriod(ctx context.Context, userID string, from, to time.Time) ([]meal.Meal, []workout.Workout, error) {
	var meals []meal.Meal
	if h.mealRepo != nil {
		m, err := h.mealRepo.FindByUserBetween(ctx, userID, from, to)
		if err != nil {
			return nil, nil, err
		}
		meals = m
	}
	workouts, err := h.workoutRepo.FindByUserBetween(ctx, userID, from, to)
	if err != nil {
		return nil, nil, err
	}
	return meals, workouts, nil
}

func (h *WebhookHandler) deleteLatestWorkout(ctx context.Context, userID, replyToken string) {
	deleted, err := h.workoutRepo.DeleteLatest(ctx, userID, time.Now().Add(-deleteWindow))
	switch {
	case err != nil:
		slog.Error("delete latest workout", "error", err)
		_ = h.line.ReplyText(ctx, replyToken, "刪除失敗，請稍後再試")
	case deleted == nil:
		_ = h.line.ReplyText(ctx, replyToken, "24 小時內沒有可以刪除的運動紀錄")
	default:
		_ = h.line.ReplyText(ctx, replyToken, "已刪除："+fitness.Describe(deleted), statsQuickReplies()[:3]...)
	}
}

func (h *WebhookHandler) replyProfile(ctx context.Context, userID, replyToken string) {
	var p *profile.Profile
	if h.profileRepo != nil {
		got, err := h.profileRepo.Get(ctx, userID)
		if err != nil {
			slog.Error("get profile", "error", err)
		}
		p = got
	}
	_ = h.line.ReplyText(ctx, replyToken, fitness.FormatProfile(p))
}

func (h *WebhookHandler) updateProfile(ctx context.Context, userID, replyToken string, update *fitness.ProfileUpdate) {
	if h.profileRepo == nil {
		_ = h.line.ReplyText(ctx, replyToken, "身體資料功能目前未啟用")
		return
	}
	// 只更新這次提到的欄位（原子操作），連續傳的幾則設定同時處理也不會互相覆蓋.
	patch := &profile.Profile{UserID: userID, UpdateTime: time.Now()}
	update.Apply(patch)
	if h.blockedByErasure(ctx, userID, replyToken) {
		return
	}
	p, err := h.profileRepo.Merge(ctx, patch)
	// [F291-05] 身體資料是單一文件，無法只刪這次的欄位，補刪整份（刪除後的窗口內重送一次即可）.
	if h.guardAfterWrite(ctx, userID, replyToken, func(cctx context.Context) error {
		return h.profileRepo.Delete(cctx, userID)
	}) {
		return
	}
	if err != nil {
		slog.Error("save profile", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, replyToken, "儲存失敗，請稍後再試")
		return
	}
	// [F1208-95] 性別被拒寫（句子有性別關鍵字）時，回覆尾端附設定提示.
	_ = h.line.ReplyText(ctx, replyToken, "已更新！\n"+fitness.FormatProfile(p)+sexHint(ctx), statsQuickReplies()[:3]...)
}

// staleDeleteConfirmMessage [F293-05] 沒有在等刪除確認時收到「確認刪除」（舊按鈕或已過期）的回覆.
const staleDeleteConfirmMessage = "刪除確認已經過期，要刪除請再輸入「" + keywordDeleteData + "」"

func (h *WebhookHandler) askDeleteData(ctx context.Context, userID, replyToken string) {
	if !h.convManager.Available() {
		_ = h.line.ReplyText(ctx, replyToken, "目前無法處理，請稍後再試")
		return
	}
	err := h.convManager.Set(ctx, userID, &conversation.State{Type: conversation.TypeDeleteDataConfirm})
	// [F291-03] 刪除之後殘留的「確認刪除」狀態，會讓一則無關的「確認」再觸發刪除；寫入回錯（刪除確認必須存共享儲存）也複查.
	if h.guardAfterWrite(ctx, userID, replyToken, h.undoState(userID)) {
		return
	}
	if err != nil {
		slog.Error("set delete confirm state", "error", redact.Error(err))
		_ = h.line.ReplyText(ctx, replyToken, "目前無法處理，請稍後再試")
		return
	}
	// [F293-05] 按鈕送出「確認刪除」：舊的刪除按鈕被按到時，才分得出是刪除確認過期了.
	_ = h.line.ReplyText(ctx, replyToken, "確定要刪除你所有的個人資料嗎？包含飲食紀錄、運動紀錄、身體資料、問答紀錄、記住的地點，"+
		"以及天氣特報與地震通知的訂閱。刪除後無法復原。", confirmQuickReplies("確認刪除", keywordConfirmDelete)...)
}

func (h *WebhookHandler) handleDeleteDataConfirm(ctx context.Context, userID, text, replyToken string) {
	if !confirmWords[text] {
		h.clearState(ctx, userID)
		_ = h.line.ReplyText(ctx, replyToken, "已取消，資料都還在")
		return
	}
	// [F30-04] 刪除邏輯只留一份：聊天確認與 LIFF 刪除帳號都走 EraseAll（第一步就清掉確認狀態，所以單獨再按「確認刪除」不會再觸發刪除）.
	// 標記寫不進共享儲存時資料照刪，但回刪除失敗：其他實例看不到標記，不能說已刪除；使用者重新走一次刪除流程會重寫標記.
	if err := h.EraseAll(ctx, userID); err != nil {
		_ = h.line.ReplyText(ctx, replyToken, eraseFailedMessage)
		return
	}
	_ = h.line.ReplyText(ctx, replyToken, "已刪除你的所有個人資料：飲食紀錄、運動紀錄、身體資料、問答紀錄、記住的地點和通知訂閱。")
}

// EraseAll [F30-04] 刪除使用者全部個人資料（聊天「確認刪除」與 LIFF 刪除帳號共用），順序固定：
// ① 清對話狀態（刪帳號時殘留的「確認刪除」/ 選地區狀態不得存活）→ ② 記刪除標記 → ③ eraseUserData（逐項刪，含 user 文件）.
// 每一步都會嘗試；回傳 errors.Join 合併的失敗，子錯誤只帶項目名（例 "erase meals"），不帶 userID 與使用者資料（細節已用 redact 記在 log）.
func (h *WebhookHandler) EraseAll(ctx context.Context, userID string) error {
	var errs []error
	if err := h.convManager.Delete(ctx, userID); err != nil {
		slog.Error("clear conversation state", "error", redact.Error(err))
		errs = append(errs, errors.New("clear conversation state"))
	}
	if err := h.erased.mark(ctx, userID); err != nil {
		errs = append(errs, errors.New("record erasure mark"))
	}
	for _, part := range h.eraseUserData(ctx, userID) {
		errs = append(errs, errors.New("erase "+part))
	}
	return errors.Join(errs...)
}

// eraseUserData 刪除使用者的所有個人資料；每一部分都會嘗試，回傳失敗的部分.
func (h *WebhookHandler) eraseUserData(ctx context.Context, userID string) []string {
	var failed []string
	attempt := func(part string, err error) {
		if err != nil {
			failed = append(failed, part)
			slog.Error("delete user data", "part", part, "error", redact.Error(err))
		}
	}
	if h.mealRepo != nil {
		attempt("meals", h.mealRepo.DeleteAllByUser(ctx, userID))
	}
	if h.workoutRepo != nil {
		attempt("workouts", h.workoutRepo.DeleteAllByUser(ctx, userID))
	}
	if h.profileRepo != nil {
		attempt("profile", h.profileRepo.Delete(ctx, userID))
	}
	if h.alertSubRepo != nil {
		attempt("alert subscriptions", h.alertSubRepo.DeleteByUser(ctx, userID))
	}
	// [F241-11] 排在刪訂閱之後：下一輪警報就讀不到這個人，再清掉已寫下的推播紀錄.
	if h.alertHistory != nil {
		attempt("alert history", h.alertHistory.ForgetRecipient(ctx, userID))
	}
	attempt("qa history", h.assistant.Forget(ctx, userID))
	attempt("locations", h.locations.Forget(ctx, userID))
	attempt("recent meal", h.recent.Forget(ctx, userID))
	// [F33-24] 待確認的修改提議含品名與熱量快照（個人資料）：刪除資料時一併清掉.
	if h.editStore != nil {
		attempt("pending edit", h.editStore.Delete(ctx, userID))
	}
	// [F1227-39] 上網查待查問題是使用者打的原句；功能關閉時也清.
	attempt("pending search", h.search.forget(ctx, userID))
	// [F241-10] eraseUserData 在 mark 之後才執行，這裡清掉 clearState 與 mark 之間寫入的對話狀態
	attempt("conversation", h.convManager.Delete(ctx, userID))
	if h.userRepo != nil {
		attempt("user", h.userRepo.Delete(ctx, userID))
	}
	return failed
}

// clearDeleteConfirm [F24-06] 非文字訊息打斷「確認刪除」：只清刪除確認狀態，其他狀態（等店家位置、等補照片）保留.
func (h *WebhookHandler) clearDeleteConfirm(ctx context.Context, userID string) {
	h.clearStateOfType(ctx, userID, conversation.TypeDeleteDataConfirm, "delete confirm")
}

// clearStateOfType 只清指定型別的對話狀態（clearDeleteConfirm、clearRecordFix 共用）.
func (h *WebhookHandler) clearStateOfType(ctx context.Context, userID string, typ conversation.StateType, what string) {
	h.clearStateOfTypes(ctx, userID, what, typ)
}

// clearStateOfTypes [F1208-06] 只清集合內型別的對話狀態：一次 GetStrict；讀不到就保守清掉.
func (h *WebhookHandler) clearStateOfTypes(ctx context.Context, userID, what string, typs ...conversation.StateType) {
	state, err := h.convManager.GetStrict(ctx, userID)
	if err != nil {
		// [F24-63] 讀不到就無法確認是不是這個狀態：保守地直接清掉，避免舊狀態在非文字訊息後仍有效
		slog.Warn("read conversation state for "+what+" failed, clearing it", "error", redact.Error(err))
		h.clearState(ctx, userID)
		return
	}
	if state != nil && slices.Contains(typs, state.Type) {
		h.clearState(ctx, userID)
	}
}

func (h *WebhookHandler) clearState(ctx context.Context, userID string) {
	if err := h.convManager.Delete(ctx, userID); err != nil {
		slog.Error("clear conversation state", "error", redact.Error(err))
	}
}
