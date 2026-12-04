package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 意圖分派表 [F1204-03]：AI 判出的意圖 → handler 的唯一來源。
// 新增意圖 = intent.registry 加一列 + 這裡加一列 + 語料加一列，router 不動；TestRegistryAndRoutesInSync 鎖住三方同步.
// 本單只建表與 stub、不接進分流：沒有任何既有路徑會呼叫這張表.

// routeOutcome 一個意圖 handler 的結果.
type routeOutcome int

// 分派結果：Declined = 前置條件不成立（功能未啟用、讀取失敗等），交給問答，絕不回 legacy 規則.
const (
	routeHandled routeOutcome = iota
	routeDeclined
	// routeNotMigrated [F1204-04] 這個意圖的處理還沒搬進分派表（T3 之前）：交給舊意圖分派 dispatchLegacyIntent；T3 全部完成後由收尾單刪除.
	routeNotMigrated
)

// intentRoute 一個意圖的處理入口；Decision 的欄位都經過 intent.Parse 驗證，但仍不得當回覆文字、userID 或文件 ID 使用.
type intentRoute struct {
	Handle func(*WebhookHandler, context.Context, *textMessage, *intent.Decision) routeOutcome
}

// intentRoutes 每個註冊意圖一列（不用 init() 自註冊）；各 stub 住在 intent_route_*.go，T3a–e 只改自己那檔.
var intentRoutes = map[string]intentRoute{
	intent.AskQuestion:       {(*WebhookHandler).routeAskQuestion},
	intent.Chitchat:          {(*WebhookHandler).routeChitchat},
	intent.None:              {(*WebhookHandler).routeNone},
	intent.WeatherQuery:      {(*WebhookHandler).routeWeatherQuery},
	intent.ListSubscriptions: {(*WebhookHandler).routeListSubscriptions},
	intent.ShowReport:        {(*WebhookHandler).routeShowReport},
	intent.ShowHelp:          {(*WebhookHandler).routeShowHelp},
	intent.LogMeal:           {(*WebhookHandler).routeLogMeal},
	intent.LogWorkout:        {(*WebhookHandler).routeLogWorkout},
	intent.UpdateProfile:     {(*WebhookHandler).routeUpdateProfile},
	intent.EditRecord:        {(*WebhookHandler).routeEditRecord},
	intent.AdjustPortion:     {(*WebhookHandler).routeAdjustPortion},
	intent.AddToMeal:         {(*WebhookHandler).routeAddToMeal},
	intent.WeatherWarningOn:  {(*WebhookHandler).routeWeatherWarningOn},
	intent.WeatherWarningOff: {(*WebhookHandler).routeWeatherWarningOff},
	intent.QuakeOn:           {(*WebhookHandler).routeQuakeOn},
	intent.QuakeOff:          {(*WebhookHandler).routeQuakeOff},
}

// composeAlsoAsk 「記錄又問」：記錄成功後，把記錄回覆與問答回答合成同一則回覆（同一個 reply token 只能呼叫一次 Reply API）.
// 預建 stub：回傳 recordReply 原樣，T3a / T3b 只呼叫、不改簽名；真正的問答接線在 T3.
func (h *WebhookHandler) composeAlsoAsk(_ context.Context, _ *textMessage, recordReply string) string {
	return recordReply
}
