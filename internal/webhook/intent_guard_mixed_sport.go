package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/reqid"
	"context"
	"log/slog"
)

// forceMixedSportAsk [F1211-01] 非重訓運動加身體數值的句子（「跑步 30分鐘 身高 175 30歲」）由程式保證走「記運動還是更新身體資料」反問（定案 463a596b 第 2 點），
// 不論模型給的意圖與信心：判 log_meal low 會問「記成一餐嗎」，判 log_meal high 會把跑步拿去記餐（T5 的 W51、M19 被 gpt-oss-120b 判成 log_meal low）.
// 這裡只改 Decision，不寫資料也不回覆；後面的 recordWorkoutIntent 先過日期與願望句否決，再由 askMixedSport 出反問卡.
// 條件全成立才改寫：判定牽涉記餐（asksAboutMeal）、SplitMixedSport 拆得開、沒提到吃喝、不是計畫句、不是問句. log 不帶原文.
func forceMixedSportAsk(ctx context.Context, text string, d *intent.Decision) bool {
	if !asksAboutMeal(d) {
		return false
	}
	if _, _, mixed := fitness.SplitMixedSport(text); !mixed {
		return false
	}
	if nutrition.MentionsMeal(text) || nutrition.LooksLikePlan(text) || nutrition.LooksLikeQuestion(text) {
		return false
	}
	slog.InfoContext(ctx, "intent guard: sport with body data forced to ask", "intent", d.Intent, "confidence", d.Confidence, reqid.Attr(ctx))
	d.Intent = intent.LogWorkout
	d.Confidence = intent.ConfidenceHigh
	d.Alt = ""
	d.Args = map[string]string{}
	return true
}

// asksAboutMeal 這個判定會記餐，或會出帶「記成一餐」的反問卡. 其餘不改寫：log_workout / update_profile 的 high 本來就走 askMixedSport
// （F1209-08、F1209-09），兩者互為備選的 low 出的通用卡本來就在問「記成運動 / 更新身體資料」（F1204-19）；讀類意圖不碰.
func asksAboutMeal(d *intent.Decision) bool {
	if d.Intent == intent.LogMeal {
		return true
	}
	return writeVetoScope[d.Intent] && d.Confidence != intent.ConfidenceHigh && d.Alt == intent.LogMeal
}
