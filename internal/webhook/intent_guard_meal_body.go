package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/reqid"
	"context"
	"log/slog"
	"regexp"
	"strings"
)

// eatenThing 「吃」「喝」或餐別後面接的東西（「吃了牛肉麵」「午餐 牛肉麵」），到空白、標點或下一個「吃」「喝」為止（「早餐前吃了蛋餅」要看得到蛋餅）.
var eatenThing = regexp.MustCompile(`(?:(?:[早午中晚]餐|[早午晚]飯|[宵消]夜|下午茶|點心)\s*[:：]?\s*(?:[吃喝]了?)?|[吃喝]了?)\s*([^\s，,。；;、吃喝]+)`)

// [F1214-09] mealTimeOnly 接的是這些，就只是在講量體重的時間（「早餐前」「吃完晚餐」「吃了早餐後」「吃宵夜前」「點心後」「下午茶時」「剛吃飽」「吃太多」「晚餐沒吃」「早餐 空腹」），不是吃了什麼；「早餐店的蛋餅」「很辣的麵」是吃的.
// 宵夜 / 消夜 / 點心 / 下午茶只認後面緊接前 / 後 / 時；單獨結尾（「吃宵夜」「吃了點心」）是吃了東西，NEVER 加 $.
var mealTimeOnly = regexp.MustCompile(
	`^(?:[前後時完秤量測]|之[前後]|空腹|還?[沒不]$|` +
		`(?:[太很好]?[多少飽撐]了?|[早午中晚]餐|[早午晚]飯)(?:[前後時就才]|$)|(?:[宵消]夜|點心|下午茶)[前後時])`)

// [F1214-10] namesFood 拿掉身體資料片段後，有沒有說出吃了什麼；緊接在「沒」後面的吃 / 喝是沒吃（「午餐沒吃牛肉麵」），不算；同一句後面另有沒被否定的吃照舊算.
func namesFood(text string) bool {
	rest := fitness.StripProfileKeywords(text)
	for _, m := range eatenThing.FindAllStringSubmatchIndex(rest, -1) {
		if strings.HasSuffix(rest[:m[0]], "沒") {
			continue
		}
		if !mealTimeOnly.MatchString(rest[m[2]:m[3]]) {
			return true
		}
	}
	return false
}

// askMealOrProfile [F1209-20][F1211-11] 一句同時有身體資料和吃的（「我體重50公斤 午餐吃了牛肉麵」）：多問一句「記成一餐」還是「更新身體資料」讓使用者按，
// 不替使用者猜. 模型高信心判記餐照舊直接記，回覆附「身體資料沒有更新」提醒（定案 463a596b 第 1 點）.
// 只看記錄類意圖、mealRoutable（述詞不用身體數字判斷，會中食物重量）、沒有運動的句子.
// 這裡只改 Decision，不寫資料也不回覆，反問卡由後面的閘門出；看錯一句的代價是多問一次，或照模型原本的判定處理. log 不帶原文.
func (h *WebhookHandler) askMealOrProfile(ctx context.Context, text string, d *intent.Decision) bool {
	if !writeVetoScope[d.Intent] || !h.mealRoutable(text) || fitness.LooksLikeWorkout(text) || fitness.LooksLikeStrength(text) {
		return false
	}
	if !mealOrProfileUnclear(text, d) {
		return false
	}
	slog.InfoContext(ctx, "intent guard: meal with body data asked", "intent", d.Intent, "confidence", d.Confidence, reqid.Attr(ctx))
	d.Confidence = intent.ConfidenceLow
	if d.Intent == intent.UpdateProfile {
		d.Alt = intent.LogMeal // [F1211-13] 卡片只替第一個候選存 args：它排第一，模型抓到的數值才會跟著「更新身體資料」按鈕走
		return true
	}
	d.Intent, d.Alt = intent.LogMeal, intent.UpdateProfile
	return true
}

// mealOrProfileUnclear 要不要問：
//   - 高信心判記餐 → 不問，照記；
//   - 低信心又有備選 → 本來就會出卡. 備選也是記錄類就換成對得上這句的兩顆按鈕（常見的備選是不相干的「記成運動」）；
//     備選是問句 / 閒聊 / 改紀錄，是模型懷疑這句不是記錄，照舊出帶「只是問問」的卡 [F1211-04]；
//   - 其餘 → 說得出吃了什麼、不是問句也不是計畫句才問；「早餐前體重 65」照模型的判定寫體重.
func mealOrProfileUnclear(text string, d *intent.Decision) bool {
	high := d.Confidence == intent.ConfidenceHigh
	switch {
	case high && d.Intent == intent.LogMeal:
		return false
	case !high && d.Alt != "":
		return writeVetoScope[d.Alt]
	}
	return namesFood(text) && !nutrition.LooksLikeQuestion(text) && !nutrition.LooksLikePlan(text)
}
