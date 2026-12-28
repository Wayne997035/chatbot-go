// Package app 組裝層：建立所有依賴（資料庫、LINE、AI、各功能的處理器與排程），啟動服務，關機時依序收尾.
// 其他套件不讀全域設定、不自己建立連線，需要什麼都由這裡傳入.
package app

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/alert"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/liff"
	"chatbot-go/internal/line"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/platform/cwa"
	"chatbot-go/internal/platform/driver"
	"chatbot-go/internal/platform/health"
	"chatbot-go/internal/platform/server"
	"chatbot-go/internal/redact"
	"chatbot-go/internal/storage/database"
	"chatbot-go/internal/storage/database/alertsub"
	"chatbot-go/internal/storage/database/pendingedit"
	"chatbot-go/internal/storage/database/profile"
	userstore "chatbot-go/internal/storage/database/user"
	"chatbot-go/internal/subscription"
	"chatbot-go/internal/user"
	"chatbot-go/internal/weather"
	"chatbot-go/internal/webhook"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// Run 連線資料庫、組裝服務並執行，直到收到關機訊號；回傳前會關閉所有連線.
func Run(ctx context.Context, cfg *config.Config) error {
	mongoClient, db, err := driver.ConnectMongo(ctx, &cfg.Database.Mongo)
	if err != nil {
		return err
	}
	defer driver.CloseMongo(ctx, mongoClient)

	// Redis 連不上不影響啟動，降級為無快取（各元件都接受 nil）.
	redisClient, err := driver.ConnectRedis(ctx, &cfg.Database.Redis)
	if err != nil {
		slog.Warn("Redis unavailable, running without cache", "error", err)
		redisClient = nil
	}
	defer driver.CloseRedis(redisClient)

	a, err := build(cfg, db, redisClient) //nolint:contextcheck // 路由的 middleware 用的是每個請求自己的 context
	if err != nil {
		return err
	}
	a.startSchedulers(cfg)
	return server.Run(ctx, a.echo, fmt.Sprintf(":%d", cfg.Server.Port), a.stoppers())
}

// app 組裝好的服務.
type app struct {
	echo             *echo.Echo
	webhook          *webhook.WebhookHandler
	userHandler      *user.UserHandler // [F1204-28] 管理員統計處理器（接線測試讀它的退路計數讀取器）
	weatherHandler   *weather.WeatherHandler
	weatherScheduler *weather.Scheduler
	alertScheduler   *alert.Scheduler
	alertChecker     *alert.Checker
	// cwaLedger 氣象署用量記帳與額度判斷（警報端與預報端共用同一份；F30-37）.
	cwaLedger *cwa.Ledger
	// taipei 氣象署排程用的 Asia/Taipei；載入失敗為 nil（所有氣象署排程都不註冊）.
	taipei *time.Location
}

// loadTaipei 載入台灣時區；測試可替換以模擬失敗.
var loadTaipei = func() (*time.Location, error) { return cwa.LoadTaipei(nil) }

// build 建立所有元件並註冊路由；不啟動任何背景工作.
func build(cfg *config.Config, db *mongo.Database, redisClient *redis.Client) (*app, error) {
	repos := database.NewRepositories(db)
	// [F30-37] 氣象署時區與記帳：時區載入失敗不讓服務起不來，只是氣象署排程都不註冊.
	taipei, err := loadTaipei()
	if err != nil {
		slog.Error("taipei timezone unavailable, CWA schedulers disabled", "error", redact.Error(err))
		taipei = nil
	}
	cwaSettings := cfg.CWASettings()
	cwaLedger := cwa.NewLedger(redisClient, &cwaSettings, taipei, time.Now)
	lineClient := line.NewClient(lineConfig(&cfg.Line), nil)

	// 天氣查詢（webhook 與天氣 API 共用）
	weatherLookup := weather.NewLookup(repos.Weather, redisClient, cfg.Weather.CacheTTLSeconds)
	convManager := conversation.NewManager(redisClient)
	// 地名查詢（Nominatim + Redis 快取）
	geocoder := geocoding.NewCachedGeocoder(geocoding.NewNominatimClient(), redisClient, 24*time.Hour)

	// AI（Gemini / Groq / NVIDIA / Claude 自動選模與故障切換；金鑰都沒設時停用）
	aiRouter := newAIRouter(&cfg.AI)
	searchOn := searchAvailable(cfg, redisClient)
	var (
		analyzer *nutrition.Analyzer
		helper   *assistant.Assistant
		classify webhook.IntentClassifier // [F30-61] AI 停用時維持 nil 介面
	)
	locations := weather.NewUserLocations(redisClient, weatherLookup)
	if aiRouter != nil {
		// [F37-41] 記餐文字估算快取（跨使用者共用）；redisClient 可能是 nil，快取內部以 == nil 判斷.
		analyzer = nutrition.NewAnalyzer(aiRouter).WithEstimateCache(nutrition.NewEstimateCache(redisClient))
		classify = intent.New(aiRouter)
		var weatherContext assistant.WeatherContext
		if locations != nil {
			weatherContext = locations
		}
		helper = assistant.New(&assistant.Config{
			Completer: aiRouter,
			Meals:     repos.Meal,
			Workouts:  repos.Workout,
			Profiles:  repos.Profile,
			Weather:   weatherContext,
			Alerts:    repos.AlertSub,
			History:   assistant.NewRedisHistory(redisClient),
			Order:     cfg.AI.QAOrder(),
			// [F1209-12a] 查紀錄白名單（env AI_LOOKUP_USER_IDS）；空 = 沒有人能用.
			LookupUsers: config.SplitUserIDs(cfg.AI.LookupUserIDs),
			SearchOffer: searchOn, // [F1227-41]
		})
	}

	// [F30-01] 通知訂閱的唯一入口：聊天與 LIFF 共用同一個服務；刪除標記查詢在 webhookHandler 建好後注入（解建構循環）.
	subscriptions := subscription.New(repos.AlertSub)
	webhookHandler := webhook.NewWebhookHandlerWithOptions(
		lineClient, repos.User, weatherLookup, repos.AlertSub, convManager, geocoder, repos.Weather,
	).WithSubscription(subscriptions).WithAdvisor(weather.NewAdvisor()).
		WithNutrition(analyzer, repos.Meal, redisClient).
		WithFitness(repos.Workout, repos.Profile).
		WithStrength(newStrengthParser(aiRouter).WithTimeout(cfg.Limits.Settings().StrengthAITimeout)). // [F1203-24] nil 安全
		WithLimits(limitsOf(&cfg.Limits)).
		WithWeekAnalysis(newWeekCompleter(aiRouter)). // [F1221-06] nil 安全
		WithQuakeReports(repos.QuakeReport).          // [F1223-20] 問答讀排程存好的報告
		WithAssistant(helper, locations).WithIntent(classify).
		WithSearch(webhook.SearchConfig{ // [F1227-41] 關閉時也接：刪除資料要清得到先前留下的暫存.
			Enabled: searchOn, OwnerUserIDs: config.SplitUserIDs(cfg.AI.SearchOwnerUserIDs),
			MaxUses: cfg.AI.SearchUses(), Redis: redisClient,
		}).
		WithRecordEdit(pendingedit.Select(redisClient, repos.PendingEdit)) // [F33-25] 啟動時依 Redis 有沒有連上選暫存後端
	if cfg.LIFF.Enabled() {
		webhookHandler.WithLIFF(cfg.LIFF.URL())
	}
	subscriptions.WithErasureCheck(webhookHandler)

	// [F30-56] 預報排程與手動觸發共用同一個客戶端與 app 的記帳（cwaLedger）.
	forecastClient := cwa.NewClient(cwa.ClientOptions{
		BaseURL: cfg.Weather.CWABaseURL, AuthKey: cfg.Weather.CWAAuthKey, AttemptTimeout: cwa.ForecastAttemptTimeout,
	}, cwaLedger, &cwaSettings)
	weatherScheduler, err := weather.NewScheduler(repos.Weather, cfg, forecastClient, taipei)
	if err != nil {
		return nil, err
	}
	alertChecker := alert.NewChecker(repos.AlertSub, lineClient, redisClient, cfg).
		WithCWAClient(cwa.NewClient(cwa.ClientOptions{
			BaseURL: cfg.Weather.CWABaseURL, AuthKey: cfg.Weather.CWAAuthKey, AttemptTimeout: cwa.AlertAttemptTimeout,
		}, cwaLedger, &cwaSettings)).
		WithReportStore(repos.QuakeReport) // [F1223-05] 不論有沒有訂閱者都抓並存
	// [F241-11][F241-12] 刪除資料時清警報推播紀錄；推播前查刪除標記（標記由 webhook 擁有，這裡借用）.
	webhookHandler.WithAlertHistory(alertChecker)
	alertChecker.WithErasureCheck(webhookHandler)
	alertScheduler, err := alert.NewScheduler(alertChecker, cfg, taipei)
	if err != nil {
		return nil, err
	}

	handlers := &server.Handlers{
		Health:  health.NewHealthHandler(dependencyChecks(db, redisClient)...).WithKeepAlive(redisKeepAlive(redisClient), time.Now),
		Webhook: webhookHandler,
		User: user.NewUserHandler(user.NewStatsStore(
			userstore.NewUserRepository(db), alertsub.NewAlertSubRepository(db), profile.NewProfileRepository(db)),
			cwaLedger).WithIntentFallbacks(webhookHandler), // [F1204-28] 管理員統計讀退路原因計數
		Weather: weather.NewWeatherHandler(repos.Weather, cfg).WithCWAClient(forecastClient),
		Alert:   alert.NewAlertHandler(repos.AlertSub),
	}
	if cfg.LIFF.Enabled() {
		page, static, err := liff.Page(cfg.LIFF.ID, liff.WithAIRouter(aiRouter),
			liff.WithSearchDaily(cfg.Limits.Settings().SearchDaily))
		if err != nil {
			return nil, fmt.Errorf("load LIFF page: %w", err)
		}
		liffVerifier := liff.NewVerifier(cfg.LIFF.ChannelID, &http.Client{Timeout: 10 * time.Second}, redisClient)
		liffAPI := liff.NewHandler(repos.Meal, repos.Workout, repos.Profile).WithErasureCheck(webhookHandler).
			WithClaimsVerifier(liffVerifier).WithAccountStore(repos.User).WithAccountEraser(webhookHandler).WithSubscription(subscriptions)
		handlers.LIFF = &server.LIFF{
			Page:     page,
			Static:   static,
			API:      liffAPI,
			Verifier: liffVerifier,
		}
		slog.Info("LIFF stats page enabled")
	} else {
		slog.Info("LIFF not configured, stats page disabled")
	}

	e, err := server.New(cfg.Server.TrustedProxies)
	if err != nil {
		return nil, err
	}
	server.Routes(e, handlers, server.Security{
		ChannelSecret: cfg.Line.ChannelSecret,
		AdminToken:    cfg.Security.AdminToken,
		Replay:        redisClient,
	})

	return &app{
		echo:             e,
		webhook:          webhookHandler,
		userHandler:      handlers.User,
		weatherHandler:   handlers.Weather,
		weatherScheduler: weatherScheduler,
		alertScheduler:   alertScheduler,
		alertChecker:     alertChecker,
		cwaLedger:        cwaLedger,
		taipei:           taipei,
	}, nil
}

// startSchedulers 有氣象署金鑰才啟動天氣同步與警報檢查.
func (a *app) startSchedulers(cfg *config.Config) {
	if cfg.Weather.CWAAuthKey == "" {
		slog.Warn("CWA auth key not set, weather scheduler and alerts disabled")
		return
	}
	// [F30-45] 時區載入失敗：預報與警報排程都不啟動（build 已印一次 Error）.
	if a.taipei == nil {
		slog.Warn("CWA schedulers disabled: taipei timezone unavailable")
		return
	}
	if err := a.weatherScheduler.Start(); err != nil {
		slog.Error("weather scheduler start failed", "error", err)
	}
	if err := a.alertScheduler.Start(); err != nil {
		slog.Error("alert scheduler start failed", "error", err)
	}
}

// stoppers 關機時要停止的背景工作（同時進行）.
func (a *app) stoppers() []server.Stopper {
	return []server.Stopper{
		{Name: "webhook events", Stop: a.webhook.Shutdown},
		{Name: "manual weather sync", Stop: a.weatherHandler.Stop},
		{Name: "alert checks", Stop: a.alertScheduler.Stop},
		{Name: "weather sync", Stop: a.weatherScheduler.Stop},
	}
}

// lineConfig 把設定檔的 LINE 區段轉成 LINE 用戶端的設定.
func lineConfig(c *config.LineConfig) *line.Config {
	return &line.Config{
		Token:      c.ChannelToken,
		ReplyURL:   c.ReplyURL,
		PushURL:    c.PushURL,
		ContentURL: c.ContentURL,
		LoadingURL: c.LoadingURL,
	}
}

// aiSettings [F33-11] 把設定檔的 AI 區段組成 ai.Settings：順序沿用 SplitList、模型清單與四個秒數逐一對應；
// 0 值交給 ai 套件補預設（預設值只在 ai 定義一份）.
func aiSettings(c *config.AIConfig) ai.Settings {
	s := c.Settings()
	models := map[string][]string{}
	for key, list := range map[string][]string{
		ai.ProviderNVIDIA: s.Models["nvidia"],
		ai.ProviderGroq:   s.Models["groq"],
		ai.ProviderGemini: s.Models["gemini"],
	} {
		if len(list) > 0 {
			models[key] = list
		}
	}
	return ai.Settings{
		TextOrder:        config.SplitList(c.ProviderOrder),
		VisionOrder:      config.SplitList(c.VisionProviderOrder),
		Models:           models,
		AttemptTimeout:   s.AttemptTimeout,
		ProviderBudget:   s.ProviderBudget,
		ProviderCooldown: s.ProviderCooldown,
		RateLimitWait:    s.RateLimitWait,
	}
}

// newStrengthParser [F1203-10] 重訓解析器；AI 停用（r 為 nil）時回 nil parser：
// 直接把 nil *ai.Router 傳給 NewStrengthParser 會得到「非 nil 的 Completer 介面裝著 nil 指標」，Parse 時 panic.
func newStrengthParser(r *ai.Router) *fitness.StrengthParser {
	if r == nil { // [F1203-10]
		return nil
	}
	return fitness.NewStrengthParser(r)
}

// newWeekCompleter [F1221-06] 一週分析的 AI 轉接器；AI 停用（r 為 nil）時回未具型別的 nil：
// 介面裝著 nil *ai.Router 會被當成可用，呼叫時 panic.
func newWeekCompleter(r *ai.Router) weather.WeekCompleter {
	if r == nil {
		return nil
	}
	return webhook.NewRouterWeekCompleter(r)
}

// limitsOf [F1203-24] 把設定檔的 limits 區段映射成 webhook.DailyLimits（九個上限一一對應）；0 值交給 webhook 補預設.
func limitsOf(c *config.LimitsConfig) *webhook.DailyLimits {
	s := c.Settings()
	return &webhook.DailyLimits{
		Question: s.QADaily, Photo: s.PhotoDaily, Intent: s.IntentDaily, MealText: s.MealTextDaily,
		RecordEdit: s.RecordEditDaily, Strength: s.StrengthDaily, IntentTimeout: s.IntentTimeout,
		Search: s.SearchDaily, SearchOwner: s.SearchOwnerDaily, SearchTotal: s.SearchTotalDaily, // [F1227-41]
	}
}

// newAIRouter 依設定建立 AI 路由；沒有任何金鑰時回傳 nil.
func newAIRouter(c *config.AIConfig) *ai.Router {
	client := &http.Client{Timeout: 60 * time.Second}
	settings := aiSettings(c)
	providers := []ai.Provider{
		ai.NewGemini(c.GeminiAPIKey, client),
		ai.NewGroq(c.GroqAPIKey, client),
		ai.NewNVIDIA(c.NVIDIAAPIKey, client),
		ai.NewClaude(c.AnthropicAPIKey, c.ClaudeModel),
	}
	if c.SearchOn() { // [F1227-41] 開關沒開就沒有上網查供應商.
		providers = append(providers, ai.NewClaudeSearch(c.AnthropicAPIKey, c.SearchModel))
	}
	router := ai.NewRouter(&settings, providers...)
	if len(router.Configured()) == 0 {
		slog.Warn("no AI provider key set, AI features disabled")
		return nil
	}
	slog.Info("AI providers enabled", "providers", strings.Join(router.Configured(), ","))
	// [F33-11] 只記清單數量，不記內容（誤貼的金鑰不外流）.
	slog.Info("AI model lists",
		"nvidia", len(settings.Models[ai.ProviderNVIDIA]),
		"groq", len(settings.Models[ai.ProviderGroq]),
		"gemini", len(settings.Models[ai.ProviderGemini]),
	)
	return router
}

// searchAvailable [F1227-41] 上網查這次啟動要不要開：設定開啟，而且設了 Redis 就要連得上.
// 每日次數與待查問題都靠 Redis；啟動時沒連上會改用行程內的計數，重啟就歸零，付費的功能不這樣跑.
// 沒有設定 Redis（單一行程）照常開.
func searchAvailable(cfg *config.Config, redisClient *redis.Client) bool {
	if !cfg.AI.SearchOn() {
		return false
	}
	if cfg.Database.Redis.Addr != "" && redisClient == nil {
		slog.Warn("web search stays off until the next start", "reason", "redis_not_connected")
		return false
	}
	return true
}

// dependencyChecks /ready 要檢查的依賴：MongoDB 必要，Redis 非必要（沒有它只是功能變少）.
func dependencyChecks(db *mongo.Database, redisClient *redis.Client) []health.Check {
	return []health.Check{
		{Name: "mongo", Required: true, Ping: func(ctx context.Context) error {
			return db.Client().Ping(ctx, nil)
		}},
		{Name: "redis", Ping: func(ctx context.Context) error {
			if redisClient == nil {
				return errors.New("redis not connected")
			}
			return redisClient.Ping(ctx).Err()
		}},
	}
}

// redisKeepAliveKey [F24-81] 保活寫入的固定 key；值只有時間，不含任何請求資料.
const redisKeepAliveKey = "keepalive:health"

// redisKeepAliveTTL [F24-81] 保活 key 的存活時間.
const redisKeepAliveTTL = time.Hour

// redisKeepAlive [F24-81] 回傳 /health 觸發的保活寫入函式，讓免費 Redis 不因閒置被刪；Redis 沒連上回 nil（不啟用）.
func redisKeepAlive(redisClient *redis.Client) func(ctx context.Context) error {
	if redisClient == nil {
		return nil
	}
	return func(ctx context.Context) error {
		return redisClient.Set(ctx, redisKeepAliveKey, time.Now().UTC().Format(time.RFC3339), redisKeepAliveTTL).Err()
	}
}
