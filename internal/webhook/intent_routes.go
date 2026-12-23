package webhook

import (
	"chatbot-go/internal/intent"
	"context"
)

// 意圖分派表 [F1204-03]：AI 判出的意圖 → handler 的唯一來源。
// 新增意圖 = intent.registry 加一列 + 這裡加一列 + 語料加一列，router 不動；TestRegistryAndRoutesInSync 鎖住三方同步.
// [F1204-29] 分類成功並過反問閘門後由 routeIntent 查這張表；route 只回 routeHandled / routeDeclined，各 route 住在 intent_route_*.go.

// routeOutcome 一個意圖 handler 的結果.
type routeOutcome int

// 分派結果：Declined = 前置條件不成立（功能未啟用、讀取失敗等），交給問答，絕不回 legacy 規則.
const (
	routeHandled routeOutcome = iota
	routeDeclined
)

// intentRoute 一個意圖的處理入口；Decision 的欄位都經過 intent.Parse 驗證，但仍不得當回覆文字、userID 或文件 ID 使用.
type intentRoute struct {
	Handle func(*WebhookHandler, context.Context, *textMessage, *intent.Decision) routeOutcome
}

// intentRoutes 每個註冊意圖一列（不用 init() 自註冊）；各 route 住在 intent_route_*.go，分類成功並過閘門後由 routeIntent 查表.
var intentRoutes = map[string]intentRoute{
	intent.AskQuestion:       {(*WebhookHandler).routeAskQuestion},
	intent.Chitchat:          {(*WebhookHandler).routeChitchat},
	intent.None:              {(*WebhookHandler).routeNone},
	intent.WeatherQuery:      {(*WebhookHandler).routeWeatherQuery},
	intent.QuakeQuery:        {(*WebhookHandler).routeQuakeQuery}, // [F1223-14]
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
