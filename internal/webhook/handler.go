package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/assistant/recordedit"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/httputil"
	"chatbot-go/internal/line"
	"chatbot-go/internal/models"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/platform/background"
	"chatbot-go/internal/platform/localcache"
	"chatbot-go/internal/recentmeal"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/reqid"
	"chatbot-go/internal/storage/database/meal"
	"chatbot-go/internal/storage/database/quakereport"
	userstore "chatbot-go/internal/storage/database/user"
	"chatbot-go/internal/subscription"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/redis/go-redis/v9"
)

const maxWebhookBodyBytes int64 = 1 << 20

// eventTypeMessage 是 LINE webhook 事件類型：使用者傳了訊息.
const eventTypeMessage = "message"

// actionTypeMessage 是 LINE 訊息動作（MessageAction）類型：點了之後替使用者送出一則文字.
const actionTypeMessage = "message"

// dailyLimitWarnAbove 每日計數筆數超過這個值才發 Warn（不拒收）.
// 算式：使用者 U=500 × 次數種類 4（photo、qa:count、mealtext、intent:count）× 同時存活的日期 key 2（TTL 26 小時，跨兩個台灣日）
// = 4_000 筆（U 為估算值，未實測）；門檻 100_000 約為其 25 倍，超過代表異常成長.
const dailyLimitWarnAbove = 100000

var errWebhookBodyTooLarge = errors.New("webhook body exceeds size limit")

// AlertHistoryEraser [F241-11] 刪除使用者的警報推播紀錄（由 alert 套件實作；這裡不 import alert）.
type AlertHistoryEraser interface {
	ForgetRecipient(ctx context.Context, userID string) error
}

// WebhookHandler LINE Webhook 處理器.
type WebhookHandler struct {
	line          *line.Client // 回覆、推播、下載圖片
	userRepo      UserStore
	weatherLookup *weather.Lookup
	alertSubRepo  SubscriptionStore
	convManager   *conversation.Manager
	geocoder      geocoding.Geocoder // 可為 nil（降級：不做 geocoding）
	weatherRepo   DistrictLister
	advisor       *weather.Advisor // 可為 nil（不附建議）
	nutrition     *nutrition.Analyzer
	mealRepo      meal.MealRepository
	limiter       *redis.Client
	daily         *localcache.Counter // [F24-32] 每日次數上限的本地計數（Redis 沒設定或出錯時用，不淘汰）
	clock         func() time.Time    // 僅供測試注入；nil 時用 time.Now
	loadingDelay  time.Duration       // [F40-03] 僅供測試注入「輸入中」延遲；<=0 時用 geocodeLoadingDelay
	workoutRepo   WorkoutStore
	strength      *fitness.StrengthParser // [F1203-10] 可為 nil（AI 停用或接線缺）：退路照規則
	limits        DailyLimits             // [F1203-24] 每日上限；零值 = 全預設
	profileRepo   ProfileStore
	liffURL       string // 空字串表示未啟用 LIFF
	assistant     *assistant.Assistant
	intent        IntentClassifier // [F30-61] 可為 nil（AI 停用：不判斷意圖）
	locations     *weather.UserLocations
	recent        *recentmeal.Store    // 剛記錄的那一餐（份量、補照片、店家等後續操作用）
	erased        *erasures            // 最近刪除資料的時間（擋住刪除前送出、刪除後才完成的寫入）
	alertHistory  AlertHistoryEraser   // [F241-11] 可為 nil（沒有警報推播紀錄可清）
	work          *background.Group    // 背景處理中的事件；關機時等它們做完
	subs          subscription.Service // [F30-02] 通知訂閱的唯一入口；nil 時以 alertSubRepo 惰性建預設服務
	editStore     recordedit.Store     // [F33-25] 待確認的修改提議暫存；nil = 聊天修改紀錄停用
	editPlanner   recordedit.Planner   // [F33-26] 修改規劃器（WithAssistant 內設定）；nil = 停用
	subsOnce      sync.Once
	fallbacks     intentFallbackCounts // [F1204-28] AI 先判斷的退路原因計數（零值可用；只在記憶體）

	// weekAI [F1221-06] 一週分析的 AI；nil = 只回程式摘要.
	weekAI weather.WeekCompleter
	// quakes [F1223-20] 地震與海嘯報告；nil = 地震問句走問答.
	quakes quakereport.Reader
	// search [F1227-33] 上網查；nil = 沒接.
	search *searchFeature
}

// 背景處理的上限：同時處理的批次與「處理中 + 排隊中」的批次（每批最大 1 MB）.
const (
	maxConcurrentBatches = 50
	maxQueuedBatches     = 200
)

func newEventWork() *background.Group {
	return background.New(maxConcurrentBatches, maxQueuedBatches)
}

// NewWebhookHandler 建立 Webhook 處理器.
func NewWebhookHandler(
	lineClient *line.Client,
	userRepo UserStore,
	weatherLookup *weather.Lookup,
	alertSubRepo SubscriptionStore,
	convManager *conversation.Manager,
) *WebhookHandler {
	return &WebhookHandler{
		line:          lineClient,
		userRepo:      userRepo,
		weatherLookup: weatherLookup,
		alertSubRepo:  alertSubRepo,
		convManager:   convManager,
		erased:        newErasures(nil),
		daily:         localcache.NewCounter("daily_limit", dailyLimitWarnAbove),
		work:          newEventWork(),
	}
}

// NewWebhookHandlerWithOptions 建立 Webhook 處理器（含 geocoder 與 weatherRepo 選項）.
func NewWebhookHandlerWithOptions(
	lineClient *line.Client,
	userRepo UserStore,
	weatherLookup *weather.Lookup,
	alertSubRepo SubscriptionStore,
	convManager *conversation.Manager,
	geocoder geocoding.Geocoder,
	weatherRepo DistrictLister,
) *WebhookHandler {
	return &WebhookHandler{
		line:          lineClient,
		userRepo:      userRepo,
		weatherLookup: weatherLookup,
		alertSubRepo:  alertSubRepo,
		convManager:   convManager,
		geocoder:      geocoder,
		weatherRepo:   weatherRepo,
		erased:        newErasures(nil),
		daily:         localcache.NewCounter("daily_limit", dailyLimitWarnAbove),
		work:          newEventWork(),
	}
}

// WithAdvisor 設定天氣建議產生器.
func (h *WebhookHandler) WithAdvisor(advisor *weather.Advisor) *WebhookHandler {
	h.advisor = advisor
	return h
}

// WithSubscription [F30-02] 注入共用訂閱服務（與 LIFF 同一個）；不呼叫時聊天用 alertSubRepo 建預設服務，聊天路徑永遠只有一條.
func (h *WebhookHandler) WithSubscription(svc subscription.Service) *WebhookHandler {
	h.subs = svc
	return h
}

// subscriptions [F30-02] 目前使用的訂閱服務；未注入時惰性建預設（刪除標記查詢就是自己）.
func (h *WebhookHandler) subscriptions() subscription.Service {
	h.subsOnce.Do(func() {
		if h.subs == nil {
			h.subs = subscription.New(h.alertSubRepo).WithErasureCheck(h)
		}
	})
	return h.subs
}

// HandleWebhook 接收 LINE Webhook 事件.
func (h *WebhookHandler) HandleWebhook(c *echo.Context) error {
	body, err := readWebhookBody(c.Request().Body)
	if err != nil {
		if errors.Is(err, errWebhookBodyTooLarge) {
			return c.JSON(http.StatusRequestEntityTooLarge, httputil.ErrorWithCode(
				httputil.ErrorCodeInvalidParameter, "Request body too large"))
		}
		return c.JSON(http.StatusBadRequest, httputil.ErrorWithCode(
			httputil.ErrorCodeInvalidParameter, "Failed to read request body"))
	}

	// 非同步處理，立即回覆 200（LINE 要求幾秒內回覆）. 關機中或排隊已滿時回 503：
	// 在 LINE Developers 開啟「Webhook redelivery」的話 LINE 會稍後重送.
	if !h.work.Go(func(ctx context.Context) { h.processEvents(ctx, body) }) {
		slog.Warn("webhook not accepted: shutting down or too many queued")
		return c.JSON(http.StatusServiceUnavailable, httputil.ErrorWithCode(httputil.ErrorCodeServerError, "Busy, please retry"))
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// Shutdown 不再接受新的 webhook，等處理中與排隊中的事件做完；ctx 到期時取消剩下的（AI 呼叫等會中止）.
func (h *WebhookHandler) Shutdown(ctx context.Context) error {
	return h.work.Shutdown(ctx)
}

func readWebhookBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxWebhookBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxWebhookBodyBytes {
		return nil, errWebhookBodyTooLarge
	}
	return body, nil
}

func (h *WebhookHandler) processEvents(ctx context.Context, body []byte) {
	var wrapper models.EventWrapper
	if err := json.Unmarshal(body, &wrapper); err != nil {
		slog.Error("parse webhook events", "error", err)
		return
	}

	ctx, done := eventContext(ctx)
	defer done()

	for i := range wrapper.Events {
		// [SEC29-03][F292-03] 期限到了（或關機取消了）就不再處理剩下的事件；只帶筆數，不帶事件內容或 userID.
		if ctx.Err() != nil {
			slog.Warn("webhook events dropped after deadline", "remaining", len(wrapper.Events)-i)
			return
		}
		h.handleEventSafely(ctx, &wrapper.Events[i])
	}
}

// eventContext [SEC29-03][F292-03] 一批事件的 ctx：看圖分析最多 40 秒，整體要在 LINE reply token 失效前完成（55 秒期限）；
// 關機逾時時 ctx 會被取消. 同時掛上刪除複查的共用預算，回傳的 func 依序結束預算與期限.
func eventContext(ctx context.Context) (eventCtx context.Context, done func()) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	ctx, doneBudget := withErasureBudget(ctx)
	return ctx, func() { doneBudget(); cancel() }
}

// welcomeMessage 加好友時的歡迎訊息.
const welcomeMessage = "嗨，我是生活小幫手 👋\n" + helpMessage

// welcome 加好友：建立使用者並說明功能.
func (h *WebhookHandler) welcome(ctx context.Context, userID, replyToken string) {
	h.saveUser(ctx, userID)
	_ = h.line.ReplyText(ctx, replyToken, welcomeMessage, helpQuickReplies()...)
}

// stopNotifications 被封鎖：停止所有通知（推不到也會白白嘗試）. 其他資料依保留政策處理.
func (h *WebhookHandler) stopNotifications(ctx context.Context, userID string) {
	if h.alertSubRepo == nil {
		return
	}
	if err := h.alertSubRepo.DeleteByUser(ctx, userID); err != nil {
		slog.Error("stop notifications after unfollow", "error", err)
	}
}

// groupNotice 被加進群組或聊天室時的說明（回覆免費，不佔推播額度）.
const groupNotice = "我目前只支援一對一聊天，請加我好友後私訊我 😊"

// panicReplyMessage [F1203-22] panic 後的固定回覆：不含使用者輸入，不宣稱已記錄或失敗，請使用者先確認再決定要不要重送.
const panicReplyMessage = "處理時出了點狀況，請輸入「今日統計」確認內容，確認後再決定要不要重送。"

// panicReplyTimeout [F1203-22] panic 後回覆的期限：脫離事件取消，只給短時間.
const panicReplyTimeout = 3 * time.Second

// replyAfterPanic [F1203-22] panic 後 best-effort 回固定句：沒有 ReplyToken（例如 unfollow）不回；
// 回覆本身再 panic 也不外洩（先例 erasure.go 的 WithoutCancel 加逾時）.
func (h *WebhookHandler) replyAfterPanic(ctx context.Context, replyToken string) {
	defer func() {
		if r := recover(); r != nil {
			// [F1203-22] 內層 recover 不外洩，但要留痕（不帶使用者輸入、不帶 stack）.
			slog.ErrorContext(ctx, "panic while replying after event panic", "panic", fmt.Sprint(r), reqid.Attr(ctx))
		}
	}()
	if replyToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), panicReplyTimeout)
	defer cancel()
	if err := h.line.ReplyText(ctx, replyToken, panicReplyMessage); err != nil {
		slog.WarnContext(ctx, "reply after event panic failed", "error", redact.Error(err), reqid.Attr(ctx)) // [F1203-22]
	}
}

// handleEventSafely 處理一則事件；任何 panic 只影響這一則，不會讓整個服務結束.
func (h *WebhookHandler) handleEventSafely(ctx context.Context, event *models.Event) {
	// [F37-08] 每個 LINE 事件一個隨機請求代號，同一則訊息的步驟 log 與 DB 寫入 log 共用.
	ctx = reqid.With(ctx)
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "panic while handling LINE event", "panic", fmt.Sprint(r), "stack", string(debug.Stack()), reqid.Attr(ctx))
			h.replyAfterPanic(ctx, event.ReplyToken) // [F1203-22]
		}
	}()
	if event.Type == "join" {
		_ = h.line.ReplyText(ctx, event.ReplyToken, groupNotice)
		return
	}
	// [F36-01] 一個 event = 一則 user 訊息 = 一份 AI 額度；文字、照片、位置、postback、follow 全包.
	ctx = ai.EnsureBudget(ctx)
	// 只處理一對一聊天：群組裡每則訊息都處理的話，沒對上的會全部送去付費的 AI；
	// 沒有 userId 的訊息也不能處理，否則不同人的資料會混在空字串底下.
	if event.Source.Type != "user" || event.Source.UserID == "" {
		return
	}
	switch event.Type {
	case "follow":
		// [F291-05] saveUser 的寫後再查要比對事件時間，加好友路徑也要帶.
		h.welcome(withSentAt(ctx, event.Timestamp), event.Source.UserID, event.ReplyToken)
		return
	case "unfollow":
		h.stopNotifications(ctx, event.Source.UserID)
		return
	case eventTypeMessage:
	case "postback":
		// [F33-19] 修改紀錄的確認 / 取消 / 候選按鈕；以前 postback 事件被直接丟掉.
		h.handlePostback(withSentAt(ctx, event.Timestamp), event)
		return
	default:
		return
	}

	// [F291-05] 先帶上 LINE 事件時間：saveUser 的寫後再查要知道這則訊息是什麼時候送出的.
	ctx = withSentAt(ctx, event.Timestamp)
	// 儲存使用者（同步執行，processEvents 本身已在 goroutine 中）
	saveCtx, saveCancel := context.WithTimeout(ctx, 5*time.Second)
	h.saveUser(saveCtx, event.Source.UserID)
	saveCancel()

	h.handleMessage(ctx, event)
}

func (h *WebhookHandler) saveUser(ctx context.Context, userID string) {
	if userID == "" {
		return
	}
	user := &userstore.User{
		ID:         userID,
		CreateTime: time.Now(),
	}
	err := h.userRepo.Upsert(ctx, user)
	// [F37-06] 已接受的取捨：複查讀取維持 erasureOpTimeout（5 秒）不縮短——縮短後 Redis 慢時可能漏看刪除標記，已刪資料的人會被重建 user 文件（隱私保證退步）；代價只是 Redis 掛住時每則訊息多等最多 5 秒.
	// [F291-05] 寫後再查（回錯也查）：刪除後落地的 user 文件補刪；沒有 replyToken，補刪失敗只記 Error（helper 內已記）.
	erased, undoErr := h.recheckAfterWrite(ctx, userID, func(cctx context.Context) error {
		return h.userRepo.Delete(cctx, userID)
	})
	if erased {
		slog.Info("dropped user save after data erasure", "undo_failed", undoErr != nil)
		return
	}
	if err != nil {
		slog.Error("save user", "error", redact.Error(err))
	}
}
