package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/reqid"
	"context"
	"log/slog"
	"math"
	"strconv"
)

// 身體資料、報表、說明類意圖的 route（T3c 擁有）[F1204-14][F1204-15]：
// 三條路由的第一步都是 profileRouteConfident（非 high → routeDeclined，且在那之前不讀任何 handler 欄位）；
// 前置不成立一律 routeDeclined（交問答）；AI 輸出的字串不進回覆文字.

// profileRouteConfident 防呆：只有 high 才處理（窄字集否決與低信心反問在分派前的閘門，裁決 c-L1、c-L2）.
func profileRouteConfident(d *intent.Decision) bool {
	return d.Confidence == intent.ConfidenceHigh
}

// profileRouteParseArgs [F1204-14] 把 AI 給的 args（T1 Parse 已驗過在原文且在範圍）轉成 ProfileUpdate，只含 AI 給的欄位.
// 任一鍵轉型失敗，或一個欄位都沒有 → ok=false.
func profileRouteParseArgs(args map[string]string) (fitness.ProfileUpdate, bool) {
	var u fitness.ProfileUpdate
	n := 0
	if v, ok := args["weight_kg"]; ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fitness.ProfileUpdate{}, false
		}
		u.WeightKG = f
		n++
	}
	if v, ok := args["height_cm"]; ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fitness.ProfileUpdate{}, false
		}
		u.HeightCM = f
		n++
	}
	if v, ok := args["age"]; ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f != math.Trunc(f) || f > math.MaxInt32 {
			return fitness.ProfileUpdate{}, false
		}
		u.Age = int(f)
		n++
	}
	if v, ok := args["sex"]; ok {
		u.Sex = v
		n++
	}
	if n == 0 {
		return fitness.ProfileUpdate{}, false
	}
	return u, true
}

// profileNumberUnclearMessage [F1211-13] 使用者按了「更新身體資料」，但看不出原句的哪個數字才是：不猜、不寫，請使用者直接傳（固定句，不含使用者輸入）.
const profileNumberUnclearMessage = "我看不出要更新成多少，請直接傳，例如「體重 65」"

// routeUpdateProfile [F1204-14] high 且 args 轉得出 → 經既有 updateProfile 寫入（刪除守門與原子 Merge 都在裡面）；否則 Declined → 問答.
func (h *WebhookHandler) routeUpdateProfile(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !profileRouteConfident(d) {
		return routeDeclined
	}
	// [F1209-09] 模型把「跑步 30分鐘 體重 70」判成 update_profile high 也走同一道混合句反問：身體資料不寫、運動不丟（W51 第 1 版原錯）.
	if !m.clarified && h.askMixedSport(ctx, m) {
		return routeHandled
	}
	update, ok := profileRouteParseArgs(d.Args)
	// [F1211-12] 使用者按了反問卡的「更新身體資料」，但判定沒帶數值（卡片只替第一個候選存 args）：原句寫得明確才用，按下去不落到問答.
	if !ok && m.clarified {
		if update, ok = fitness.ClearProfile(m.text); !ok {
			_ = h.line.ReplyText(ctx, m.replyToken, profileNumberUnclearMessage)
			return routeHandled
		}
	}
	if !ok {
		return routeDeclined
	}
	// [F1208-23][F1208-25] 他人身體資料逐欄否決：直達與反問卡按鈕都經這裡；放 route 層而非 Validate（Validate 失敗會掉進退路照寫）.
	// log 只帶欄位數、不帶原文（F37-08）.
	if n := vetoThirdPersonFields(m.text, d.Args, &update); n > 0 {
		slog.InfoContext(ctx, "profile third-person veto", "fields", n, reqid.Attr(ctx))
		if update == (fitness.ProfileUpdate{}) {
			return routeDeclined
		}
	}
	h.updateProfile(ctx, m.userID, m.replyToken, &update)
	return routeHandled
}

// routeShowReport [F1204-15] report 封閉值對映既有四個回覆函式；對應 repo 沒接或值不在表內 → Declined → 問答.
// 讀取失敗由既有函式自己回固定失敗句（與按鈕一致，裁決 c-L4）.
func (h *WebhookHandler) routeShowReport(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !profileRouteConfident(d) {
		return routeDeclined
	}
	switch d.Args["report"] {
	case "today_stats":
		if h.workoutRepo == nil {
			return routeDeclined
		}
		h.replyTodayStats(ctx, m.userID, m.replyToken)
	case "week_stats":
		if h.workoutRepo == nil {
			return routeDeclined
		}
		h.replyWeekStats(ctx, m.userID, m.replyToken)
	case "today_meals":
		if h.mealRepo == nil {
			return routeDeclined
		}
		h.replyToday(ctx, m.userID, m.replyToken)
	case "profile":
		if h.profileRepo == nil {
			return routeDeclined
		}
		h.replyProfile(ctx, m.userID, m.replyToken)
	default:
		return routeDeclined
	}
	return routeHandled
}

// routeShowHelp [F1204-15] 與「說明」按鈕同一則回覆（helpMessage + helpQuickReplies）.
func (h *WebhookHandler) routeShowHelp(ctx context.Context, m *textMessage, d *intent.Decision) routeOutcome {
	if !profileRouteConfident(d) {
		return routeDeclined
	}
	_ = h.line.ReplyText(ctx, m.replyToken, helpMessage, helpQuickReplies()...)
	return routeHandled
}
