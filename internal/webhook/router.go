package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/reqid"
	"chatbot-go/internal/storage/database/alertsub"
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 這個檔案是訊息的路由表：一則訊息依序交給哪些處理步驟，順序就是優先權.
// 新增功能時在表裡找到它該在的位置，並在旁邊寫明為什麼排在那裡.

// lineMessageTypeText LINE 文字訊息的類型字串；路由表鍵與「非文字就清掉武裝狀態」的比較共用同一份.
const lineMessageTypeText = "text"

// lineMessageTypeLocation LINE 位置訊息的類型字串.
const lineMessageTypeLocation = "location"

// messageHandlers 依訊息類型分派；沒有列出的類型回覆支援的類型.
var messageHandlers = map[string]func(h *WebhookHandler, ctx context.Context, event *models.Event){
	lineMessageTypeText: func(h *WebhookHandler, ctx context.Context, event *models.Event) {
		h.handleTextMessage(ctx, event.Source.UserID, event.Message.Text, event.ReplyToken)
	},
	lineMessageTypeLocation: func(h *WebhookHandler, ctx context.Context, event *models.Event) {
		// 正在問「在哪吃的」時，位置是這餐的店家；否則照常查天氣.
		if h.handleMealLocation(ctx, event.Source.UserID, &event.Message, event.ReplyToken) {
			return
		}
		h.handleLocationMessage(ctx, event.Source.UserID, event.Message.Address, event.ReplyToken)
	},
	"image": func(h *WebhookHandler, ctx context.Context, event *models.Event) {
		h.handleImageMessage(ctx, event)
	},
}

// nonTextClearedStates [F1208-03][F1208-04] 非文字訊息要清掉的對話狀態：等組數的回答、反問卡（只對緊接著的文字有效）.
// 刻意不含 Meal*（等店家的答案可以是位置、追問餐點的答案可以是照片）與 LocationClarify（規格驗收 2c 定案保留）.
var nonTextClearedStates = []conversation.StateType{
	conversation.TypeStrengthSets, conversation.TypeIntentClarify, conversation.TypeDayClarify,
}

func (h *WebhookHandler) handleMessage(ctx context.Context, event *models.Event) {
	// [F24-06] 刪除確認只對緊接著的文字回覆有效；其他訊息類型（照片、貼圖、位置…）視為取消
	if event.Message.Type != lineMessageTypeText {
		h.clearDeleteConfirm(ctx, event.Source.UserID)
		h.clearRecordFix(ctx, event.Source.UserID) // [F34-64] 武裝只對緊接著的文字有效
		h.clearStateOfTypes(ctx, event.Source.UserID, "non-text interrupt", nonTextClearedStates...)
		// [F1232-04] 等地點時位置就是答案，其他非文字訊息才清掉.
		if event.Message.Type != lineMessageTypeLocation {
			h.clearStateOfType(ctx, event.Source.UserID, conversation.TypeWeatherPlace, "week place")
		}
	}
	if handle, ok := messageHandlers[event.Message.Type]; ok {
		handle(h, ctx, event)
		return
	}
	_ = h.line.ReplyText(ctx, event.ReplyToken, "目前支援文字、位置與照片訊息，輸入「說明」看所有功能", weatherQuickReplies()...)
}

// 文字長度限制.
const (
	// maxInputRunes 一般訊息（問答、打字記餐）的上限.
	maxInputRunes = 500
	// maxPlaceQueryRunes 超過這個長度不可能是地名，不查天氣（Nominatim 查詢也有長度限制）.
	maxPlaceQueryRunes = 50
	// minPlaceQueryRunes [F26-05] 一個字不查地名：Nominatim 模糊比對會把單字（「嗨」「好」）對到不相干的地點.
	minPlaceQueryRunes = 2
)

// textMessage 一則已整理過的文字訊息與使用者目前的對話狀態.
type textMessage struct {
	userID, text, replyToken string
	state                    *conversation.State // 沒有進行中的對話時為 nil
	// editTried [F33-22] 這則訊息已經叫過修改規劃器（無論結果）；同一則訊息不叫第二次.
	editTried bool
	// fixedCommand [F1204-05] 這則是程式產生的固定指令（stepFixedCommand 設定）：沒被處理也不送 AI 分類，直接走退路步驟表.
	fixedCommand bool
	// legacyStep [F1204-04] 退路步驟表裡實際處理這則訊息的步驟名；有值時 log 記它而不是 aiIntent（維持原本每步一個名字的觀測性）.
	legacyStep string
	// clarified [F1209-10] 這則是使用者在通用確認卡點按後、以原句重新分派的複本（只由 dispatchClarified 設定）：同一則訊息最多反問 1 次，混合句不再反問.
	clarified bool
	// afterWeather [F1215-66] 上一輪回的是天氣預報（進路由時取走標記）：「那士林呢」是在接著查天氣.
	afterWeather bool
	// fromRoute [F1225-90] 這則訊息是經意圖分派進到處理的（AI 路徑）；退路步驟不會設.
	fromRoute bool
	// pending [F1225-80] 這則可能在回答剛才的反問卡（只由對話步驟設定），分類時一併送出.
	pending *pendingAsk
}

// textStep 文字訊息的一個處理步驟；回傳 true 表示已處理，後面的步驟不再執行.
type textStep struct {
	name string
	run  func(h *WebhookHandler, ctx context.Context, m *textMessage) bool
}

// textSteps 文字訊息依序嘗試的步驟 [F1204-04]：AI 先判斷，規則只剩程式產生的固定指令與 AI 不可用時的退路（legacySteps）.
var textSteps = []textStep{
	// [F293-05] 「確認刪除」只回應等待中的刪除確認；其他時候是舊按鈕或確認已過期：回過期提示、不動對話狀態，
	// 否則會被當成地名查天氣、交給 AI，或在等運動確認時記成一筆運動.
	{"staleDeleteConfirm", (*WebhookHandler).stepStaleDeleteConfirm},
	// 進行中的對話優先：選地點、選縣市、追問餐點、確認刪除…；使用者換話題時會清掉狀態、往下走.
	{"conversation", (*WebhookHandler).stepConversation},
	// [F1225-89] 沒有對話狀態卻送來卡片按鈕的字 = 卡片過期了：排在 AI 之前，不分類、不寫入.
	{"staleClarify", (*WebhookHandler).stepStaleClarify},
	// [F1204-05] 固定指令：只收程式自己產生的按鈕字與文法（全等，見 fixed_commands.go），直接交給既有處理；手打的別名不在這裡，先經 AI.
	{"fixedCommand", (*WebhookHandler).stepFixedCommand},
	// [F1215-60] 只有官方縣市鄉鎮名的訊息（士林、士林區、士林 內湖）不經 AI 直接回天氣：正式環境 AI 把「士林」判成 none/low 落到問答.
	{"placeOnly", (*WebhookHandler).stepPlaceOnly},
	// [F1204-04] AI 先判斷意圖再依分派表處理（含問答前的所有意圖）；AI 不可用（未設定、逾時、全失敗、無效輸出、額度、時間不足）時走 legacySteps.
	// AI 判斷成功後規則不得再搶訊息：handler 回 Declined 就交給後面的 assistant.
	{"aiIntent", (*WebhookHandler).stepAIIntent},
	// 都對不上 → 當成問題交給 AI 問答（未啟用時回覆查無地點）. 一定會處理，所以放最後.
	{"assistant", (*WebhookHandler).stepAssistant},
}

// legacySteps [F1204-04] AI 不可用時的退路步驟表（只由 runLegacy 呼叫）：順序與 b083edf 的 textSteps 去掉已前移與已移除的步驟相同；
// 行為由 TestLegacyGolden / TestFallbackMatchesLegacyGolden 鎖住（例外 stepWeather 不再送單打短句，決策 ca1567e6；
// 超限重訓句改回 implausibleWorkoutMessage，決策 506208d7）.
var legacySteps = []textStep{
	// [F33-22] 「跑步改成 30 分鐘」會被 keyword 步驟裡的規則式運動解析直接記成一筆新運動，所以這種句子的修改快判要排在 keyword 之前；
	// 規劃器回 None（或功能停用）時回 false，keyword 照舊把它記成運動，行為不變.
	{"recordEditWorkoutRule", (*WebhookHandler).stepRecordEditWorkoutRule},
	// 說明、查天氣、今日統計、開關通知與各種手打別名…
	{"keyword", (*WebhookHandler).stepKeyword},
	// [F33-22] 「把午餐改成牛肉麵」符合記餐、「跑步改成 30 分鐘」符合記運動，所以修改的快判一定要排在 meal 與 workout 之前，
	// 否則會被記成新的一筆. 沒命中關鍵字、功能沒啟用、規劃器回 None 時回 false，後面的步驟照舊.
	{"recordEdit", (*WebhookHandler).stepRecordEdit},
	// 「午餐吃了牛肉麵」：要在查地名之前，否則店名（如「鼎泰豐」）會被當成地名去查天氣.
	{"meal", (*WebhookHandler).stepMeal},
	// 地名查天氣（官方縣市鄉鎮名的精確 → 模糊比對；[F1204-09] 單打短句一律不送地名服務）；太長的不可能是地名.
	{"weather", (*WebhookHandler).stepWeather},
	// [F36-05] 像在描述運動但規則看不懂的：[F1203-18] 重訓句走 strengthStep（AI 解析 → 規則 → 依組數退路）；
	// 只有運動名且規則看不懂的回固定教學句；兩者都不落問答.
	{"workout", (*WebhookHandler).stepWorkout},
}

// runLegacy 依序跑退路步驟表；回傳 true 表示已處理，false 交給 textSteps 最後的 assistant（與 b083edf「規則都不處理 → 問答」等價）.
func (h *WebhookHandler) runLegacy(ctx context.Context, m *textMessage) bool {
	for _, step := range legacySteps {
		if step.run(h, ctx, m) {
			m.legacyStep = step.name
			return true
		}
	}
	return false
}

// stepAIIntent [F1204-04] AI 先判斷：分類失敗或不能分類的所有原因（分類器 nil、剩餘時間不足、額度用完、逾時、全失敗、無效輸出）
// 都收斂到同一個退路出口；分類成功後只查分派表，絕不回 legacy 規則.
func (h *WebhookHandler) stepAIIntent(ctx context.Context, m *textMessage) bool {
	res, fallback := h.classifyIntent(ctx, m)
	if fallback != "" {
		h.fallbacks.add(fallback) // [F1204-28] 8 種原因全計（含 log 不記的 disabled 與 fixed_command）
		if fallback != fallbackDisabled && fallback != fallbackFixedCommand {
			slog.InfoContext(ctx, "intent fallback to legacy", "fallback", fallback, reqid.Attr(ctx)) // [F1204-27] 補 req
		}
		return h.runLegacy(ctx, m)
	}
	// [F1225-80][F1225-81] 在回答剛才的反問直接照卡片執行（講別的事照一般流程往下走），排在兩個改寫之前（它們看的是回答這句，不是原句）.
	if m.pending != nil && res.Reply == intent.ReplyAnswer {
		h.runPendingAnswer(ctx, m, &res)
		return true
	}
	h.askMealOrProfile(ctx, m.text, &res) // [F1211-11] 同時有身體資料和吃的就多問一句，在閘門之前改寫
	forceMixedSportAsk(ctx, m.text, &res) // [F1211-01] 跑步加身體數值由程式保證反問，在閘門之前改寫
	// [F1204-20] 反問卡閘門：分類成功（含快取命中）後、分派前；退路已在上面返回，不經閘門.
	if clarifyGate(h, ctx, m, &res) {
		logIntentRouted(ctx, &res, routeLogGate) // [F1204-27] 出卡與直接問答都記 gate
		return true
	}
	return h.routeIntent(ctx, m, &res)
}

// 不經 textSteps 就結束的兩種訊息的步驟名 [F37-08].
const (
	stepEmptyText = "emptyText"
	stepTooLong   = "tooLong"
)

// logTextHandled [F37-08] 每則文字訊息恰好一行 INFO：由哪一步處理 + 請求代號.
// NEVER 帶 userId、名稱、訊息原文；step 只會是 textSteps、legacySteps 的固定名稱或上面兩個常數.
func logTextHandled(ctx context.Context, step string) {
	slog.InfoContext(ctx, "text message handled", "step", step, reqid.Attr(ctx))
}

func (h *WebhookHandler) handleTextMessage(ctx context.Context, userID, text, replyToken string) {
	// [F36-01] 冪等：經 handleEventSafely 來的已有額度，直呼本函式的測試也受管.
	ctx = ai.EnsureBudget(ctx)
	// [F1208-70] 全形數字與全形小數點先轉半形：AI 路徑、numberInText、第三人否決與退路看到同一份文字.
	text = foldFullwidthNumber(strings.ReplaceAll(strings.TrimSpace(text), "臺", "台"))
	ctx = withSexHint(ctx, text)                // [F1208-95] 性別關鍵字被拒寫的旗標，入口設一次、回覆出口讀
	ctx = withRestNote(ctx, text, h.dailyNow()) // [F1225-63] 明天之後漏記的今天內容，同樣入口設一次.
	// [F1215-66][F1215-73] 每則文字訊息一進來就取走「上一輪是查天氣」標記（含下面提前回覆的空白、超長訊息），只代表緊接在前的那一輪.
	afterWeather := h.locations.TakeWeatherTurn(ctx, userID)

	// 只有空白（例如只打了換行）
	if text == "" {
		_ = h.line.ReplyText(ctx, replyToken, "輸入「說明」看看我能做什麼 😊", weatherQuickReplies()...)
		logTextHandled(ctx, stepEmptyText)
		return
	}
	// 超長輸入直接拒絕（避免拖慢服務與浪費 AI 額度）
	if utf8.RuneCountInString(text) > maxInputRunes {
		_ = h.line.ReplyText(ctx, replyToken, fmt.Sprintf("訊息有點長，請精簡到 %d 字以內", maxInputRunes))
		logTextHandled(ctx, stepTooLong)
		return
	}

	state, err := h.convManager.Get(ctx, userID)
	if err != nil {
		slog.Error("get conversation state", "error", err)
	}
	m := &textMessage{userID: userID, text: text, replyToken: replyToken, state: state, afterWeather: afterWeather}
	for _, step := range textSteps {
		if step.run(h, ctx, m) {
			name := step.name
			if m.legacyStep != "" {
				name = m.legacyStep
			}
			logTextHandled(ctx, name)
			return
		}
	}
}

// stepStaleDeleteConfirm [F293-05] 沒有在等刪除確認時收到「確認刪除」：回過期提示；等待中的刪除確認交給 stepConversation.
func (h *WebhookHandler) stepStaleDeleteConfirm(ctx context.Context, m *textMessage) bool {
	if m.text != keywordConfirmDelete || (m.state != nil && m.state.Type == conversation.TypeDeleteDataConfirm) {
		return false
	}
	_ = h.line.ReplyText(ctx, m.replyToken, staleDeleteConfirmMessage)
	return true
}

// stepConversation 進行中的對話.
func (h *WebhookHandler) stepConversation(ctx context.Context, m *textMessage) bool {
	if m.state == nil {
		return false
	}
	switch m.state.Type {
	case conversation.TypeLocationClarify:
		// [F26-04] 回傳 false 表示使用者換了話題（狀態已清除），照一般流程處理這則訊息.
		return h.handleLocationClarify(ctx, m.userID, m.text, m.replyToken, m.state)
	case conversation.TypeWeatherRegionSelect:
		h.handleRegionSelection(ctx, m.userID, m.text, m.replyToken, m.state)
		return true
	case conversation.TypeMealClarify, conversation.TypeMealPlace:
		// 回傳 false 表示使用者換了話題（狀態已清除），照一般流程處理這則訊息.
		return h.handleMealConversation(ctx, m.userID, m.text, m.replyToken, m.state)
	case conversation.TypeStrengthSets:
		// [F1203-58] 回問組數的答案；回傳 false 表示取消以外的換話題或沒有紀錄訊號（狀態已清），照一般流程處理.
		return h.answerStrengthSets(ctx, m)
	case conversation.TypeRecordFix:
		// [F34-64] 回傳 false 表示直通（選單指令、打字確認／取消）或規劃器沒出卡；狀態已清，照一般流程處理.
		return h.handleRecordFixConversation(ctx, m)
	case conversation.TypeIntentClarify:
		// [F1204-20] 反問卡的按鈕回覆；回傳 false 表示照一般流程處理.
		return clarifyAnswer(h, ctx, m)
	case conversation.TypeDayClarify:
		// [F1214-19] 「是哪一天？」卡的回覆；回傳 false 表示照一般流程處理（狀態已清）.
		return h.answerDayClarify(ctx, m)
	case conversation.TypeWeatherPlace:
		// [F1232-03][F1232-04] 「想看哪裡」的回覆；回傳 false 表示不是地名，照一般流程處理（狀態已清）.
		return h.answerWeekPlace(ctx, m)
	default:
		return h.handleFitnessConversation(ctx, m.userID, m.text, m.replyToken, m.state)
	}
}

func (h *WebhookHandler) stepKeyword(ctx context.Context, m *textMessage) bool {
	return h.handleKeyword(ctx, m.userID, m.text, m.replyToken)
}

func (h *WebhookHandler) stepMeal(ctx context.Context, m *textMessage) bool {
	return h.handleTextMeal(ctx, m.userID, m.text, m.replyToken, false)
}

func (h *WebhookHandler) stepWeather(ctx context.Context, m *textMessage) bool {
	n := utf8.RuneCountInString(m.text)
	if n < minPlaceQueryRunes || n > maxPlaceQueryRunes {
		return false
	}
	// [F1204-09] 只走官方縣市鄉鎮名的本地比對（精確、模糊），比對不到回 false 交給後面的步驟；
	// 任何單打短句原文一律不送地名服務（決策 ca1567e6，取代 7334212e 只修游/走別名的做法）. AI 抽出的地名由意圖路徑送，不在這裡.
	if h.replyWeatherQuery(ctx, m.userID, m.text, m.replyToken, geocodeOff) {
		return true
	}
	// [F1215-61] AI 不可用（限流、逾時、地名不合格整筆作廢）時「士林內湖的天氣如何」整句比不到 → 用句中的官方地名回.
	// [F1215-64] 只接「整句只由官方地名、分隔字與查天氣用語組成、且有天氣字眼」的句子；多一個別的字就不是單純查天氣
	// （「我在內湖 體溫幾度算發燒」「天氣好冷 士林有什麼好吃的」「我住在士林」），不搶，照舊往後交給問答.
	return h.replyPlacesInText(ctx, m.userID, m.text, m.replyToken, placesInWeatherQuery)
}

// stepPlaceOnly [F1215-60] 整句只由官方縣市鄉鎮名（與分隔字）組成 → 不經 AI 直接回天氣；這種訊息只有查天氣一種意思，
// 結果不受 AI 判斷或限流影響. 只走本地精確 → 模糊，不送地名服務（決策 ca1567e6）；查不到回 false 照舊交給 AI.
func (h *WebhookHandler) stepPlaceOnly(ctx context.Context, m *textMessage) bool {
	n := utf8.RuneCountInString(m.text)
	if n < minPlaceQueryRunes || n > maxPlaceQueryRunes {
		return false
	}
	if h.replyPlacesInText(ctx, m.userID, m.text, m.replyToken, placesOnlyMessage) {
		return true
	}
	if !m.afterWeather {
		return false
	}
	// [F1215-66] 上一輪剛回天氣：只換地點的追問（「那士林呢」「內湖的呢」）= 換個地點再查，不經 AI.
	// [F1221-13] 含明天的追問（「那士林明天呢」「那明天呢」）不在這裡接，交意圖分類帶日期範圍走一週分析.
	return h.replyPlacesFollowUp(ctx, m)
}

// stepWorkout [F36-05] 規則優先：走到這裡代表 keyword 步驟的 handleWorkoutText 沒接住.
// 問句與含意圖提示字的訊息（通知句、含時段字/吃/喝的句子）照舊往下走意圖/問答（決策 fcfd7d54）；
// [F1203-06] 其餘交給 strengthStep：重訓句叫 AI 解析並記錄，只有運動名的句子仍回固定教學句（不叫 AI）.
func (h *WebhookHandler) stepWorkout(ctx context.Context, m *textMessage) bool {
	if h.workoutRepo == nil {
		return false
	}
	// [F1203-40] 早退的出口也留一行 log（像重訓才印），讓「為什麼沒記」查得到.
	switch {
	case nutrition.LooksLikeQuestion(m.text):
		logWorkoutNotRecorded(exitQuestion, aiSkipped, m.text)
		return false
	case intent.PassesGate(m.text):
		logWorkoutNotRecorded(exitIntentGate, aiSkipped, m.text)
		return false
	}
	return h.strengthStep(ctx, m)
}

func (h *WebhookHandler) stepAssistant(ctx context.Context, m *textMessage) bool {
	h.answer(ctx, m.userID, m.text, m.replyToken, m.editTried) // [F34-04] 規劃器試過沒出卡 → 問答帶【系統備註】
	return true
}

// keywordStep 一組固定指令；回傳 true 表示是它的指令且已處理.
type keywordStep struct {
	name string
	run  func(h *WebhookHandler, ctx context.Context, userID, text, replyToken string) bool
}

// keywordSteps 固定指令依序比對. 各組指令互不重疊，順序只影響比對的先後.
var keywordSteps = []keywordStep{
	{"help", (*WebhookHandler).handleHelpKeyword},
	{"ask", (*WebhookHandler).handleAskKeyword},
	// [F34-60] 單打「記錄」：排在 food 與 meal 之前、不依賴任何 AI 元件，才不會落到意圖 AI 或問答被誤答「已登錄」.
	{"bareLog", (*WebhookHandler).handleBareLogKeyword},
	// [F34-63] 「修正這筆」：全等才處理、停用時往下；排在 meal 之前（含「修正」會被聊天改紀錄的快判吃掉而燒額度）.
	{"fixThis", (*WebhookHandler).handleFixThisKeyword},
	{"food", (*WebhookHandler).handleFoodKeyword},
	{"meal", (*WebhookHandler).handleMealCommand},
	{"fitness", (*WebhookHandler).handleFitnessKeyword},
	{"alert", (*WebhookHandler).handleAlertKeyword},
}

// handleKeyword 處理固定指令；回傳 true 表示已處理.
func (h *WebhookHandler) handleKeyword(ctx context.Context, userID, text, replyToken string) bool {
	for _, step := range keywordSteps {
		if step.run(h, ctx, userID, text, replyToken) {
			return true
		}
	}
	return false
}

// weatherPromptMessage [F38-04] 「查天氣」按鈕的回覆：單打地名或景點可直接查（天母、日月潭會出選項卡），查不到改打所在鄉鎮區或傳送位置（決策 4bc70c3f、29567d91）.
const weatherPromptMessage = "輸入地名或景點（如：大安區、天母、日月潭可直接打；查不到請改打所在鄉鎮區），或點下方按鈕傳送位置"

// handleHelpKeyword 說明與「查天氣」按鈕.
func (h *WebhookHandler) handleHelpKeyword(ctx context.Context, _, text, replyToken string) bool {
	switch {
	case helpAliases[strings.ToLower(text)]:
		_ = h.line.ReplyText(ctx, replyToken, helpMessage, helpQuickReplies()...)
	case text == keywordWeather:
		_ = h.line.ReplyText(ctx, replyToken, weatherPromptMessage, weatherQuickReplies()...)
	default:
		return false
	}
	return true
}

// handleAlertKeyword 開關天氣特報與地震海嘯通知.
func (h *WebhookHandler) handleAlertKeyword(ctx context.Context, userID, text, replyToken string) bool {
	switch text {
	case keywordQuakeOn:
		h.handleEarthquakeTsunamiSubscribe(ctx, userID, replyToken)
	case keywordQuakeOff:
		h.handleUnsubscribe(ctx, userID, replyToken, alertsub.TypeEarthquakeTsunami, "已關閉地震及海嘯警告通知。")
	case keywordWeatherWarningOn:
		h.handleWeatherWarningSubscribe(ctx, userID, replyToken)
	case keywordWeatherWarningOff:
		h.handleUnsubscribe(ctx, userID, replyToken, alertsub.TypeWeatherWarning, "已關閉天氣特報通知。")
	default:
		// [F24-98] 選地區的對話已過期，使用者還在點舊卡片：提示重來，不誤查天氣、不誤存訂閱.
		if !isPickerTap(text) {
			return false
		}
		_ = h.line.ReplyText(ctx, replyToken, "地區選擇已逾時（超過 5 分鐘沒有動作），請重新開始",
			models.MessageItem("開啟天氣特報", keywordWeatherWarningOn))
	}
	return true
}

// bareLogCommands [F34-60] 單獨一個「記錄／登錄」的封閉集合（恰好 12 句；比對前先 trimBareLogSuffix）.
// 這些句子沒有內容可記，規則與意圖 AI 都接不住，會落到問答而被誤答「已登錄」；改回固定指引，不靠 AI.
var bareLogCommands = map[string]bool{
	"記錄": true, "登錄": true, "記錄一下": true, "登錄一下": true,
	"幫我記錄": true, "幫我登錄": true, "幫我記錄一下": true, "幫我登錄一下": true,
	"記錄進去": true, "登錄進去": true, "幫我記錄進去": true, "幫我登錄進去": true,
}

// bareLogGuide [F34-60] 單字記錄指令的固定指引.
const bareLogGuide = "要記錄的話，直接傳吃了什麼或做了什麼運動就可以，例如「午餐吃了牛肉麵」「跑步 5公里 30分鐘」"

// bareLogParticles [F34-60] 句尾語助詞（精確 6 字）.
const bareLogParticles = "喔唷啊吧哦啦"

// isBareLogTail [F34-60] 句尾可以去掉的字元：空白、標點（P*）、語助詞、符號類（S*：表情、～）與 emoji 序列組成字元（變體選擇符、零寬連字、外框）.
func isBareLogTail(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) ||
		strings.ContainsRune(bareLogParticles, r) || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf)
}

// trimBareLogSuffix [F34-60] 只從句尾一次去一個字元，到尾字元不符合為止；句首與句中的字元一律保留.
func trimBareLogSuffix(text string) string {
	rs := []rune(text)
	end := len(rs)
	for end > 0 && isBareLogTail(rs[end-1]) {
		end--
	}
	return string(rs[:end])
}

// isBareLogCommand [F34-60] 去尾後與 bareLogCommands 之一全等.
func isBareLogCommand(text string) bool { return bareLogCommands[trimBareLogSuffix(text)] }

// handleBareLogKeyword [F34-60] 去尾後與 bareLogCommands 之一全等才回指引（沒命中時原文照舊往下，不傳去尾後的字串）；
// 不依賴 mealRepo、nutrition、intent，AI 全停用也成立.
func (h *WebhookHandler) handleBareLogKeyword(ctx context.Context, _, text, replyToken string) bool {
	if !isBareLogCommand(text) {
		return false
	}
	_ = h.line.ReplyText(ctx, replyToken, bareLogGuide, foodQuickReplies()[:2]...)
	return true
}

// reDecimalMark [F1208-75][F1208-77][F1208-81] 數字夾著「。」「｡」「・」「･」且後面剛好一位數字、再後面不是數字或已到結尾，才當小數點（注音中文模式按「.」常打成「。」）；非重疊替換，「1。2。3」只摺第一個.
var reDecimalMark = regexp.MustCompile(`(\d)[。｡・･](\d)(\D|$)`)

// foldFullwidthNumber [F1208-70][F1208-75] 全形數字（０-９）與全形小數點（．）轉半形，再把「數字＋。｡・･＋單一位數字」摺成小數點（多位數不摺，避免兩個數字被併成一個）；其他字元原樣保留.
func foldFullwidthNumber(s string) string {
	return reDecimalMark.ReplaceAllString(strings.ReplaceAll(asciiDigits(s), "．", "."), "$1.$2$3")
}
