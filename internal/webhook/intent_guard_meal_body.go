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

// otherPersonWords [F1211-03] 指別人的詞. 只用來決定「不強制改寫」，多認只會退回模型原本的判定，所以寧可多認.
var otherPersonWords = []string{
	"他", "她", "我弟", "我妹", "我哥", "我姊", "我姐", "我爸", "我媽", "我爺", "我奶", "我兒", "我女", "我老公", "我老婆", "我先生", "我太太", "我室友",
	"弟弟", "妹妹", "哥哥", "姊姊", "姐姐", "爸爸", "媽媽", "爺爺", "奶奶", "阿公", "阿嬤", "兒子", "女兒", "小孩", "朋友", "同事", "同學", "男友", "女友",
}

// notPersonMasker 含「他」但不是指人的常見詞，比對前先遮蔽（「吃了維他命」「其他」）.
var notPersonMasker = strings.NewReplacer("其他", "□", "維他", "□", "吉他", "□")

// companion 一起吃的人（「和同事吃了火鍋」）：吃的還是自己，比對前先拿掉.
var companion = regexp.MustCompile(`[和跟與陪]我?(?:` + strings.Join(otherPersonWords, "|") + `)`)

// mentionsOtherPerson [F1211-03] 句子講的是別人：「我弟體重50公斤 午餐吃了牛肉麵」不是自己的餐，不強制記到發話者名下.
func mentionsOtherPerson(text string) bool {
	text = companion.ReplaceAllString(notPersonMasker.Replace(text), "")
	for _, w := range otherPersonWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// beforeEating 最後一個「吃」「喝」之前的那一段：誰吃的、哪天吃的寫在這裡，後面是吃了什麼（「吃了明日葉」「吃了媽媽煮的麵 下週要回診」）. 沒有這兩個字就看整句.
func beforeEating(text string) string {
	if i := strings.LastIndexAny(text, "吃喝"); i >= 0 {
		return text[:i]
	}
	return text
}

// canForceMeal 強制記餐要有把握，任一不成立就維持模型原本的判定（低信心照舊出反問卡，寧可問也不要猜）：
//   - [F1211-04] 模型低信心、且備選是問句 / 閒聊 / 改紀錄這類「不是記錄」的意圖 → 它在懷疑這句不是記餐，不蓋掉；
//   - [F1211-04] 原文是問句：mealRoutable 判的是剝過贅字的字串，句尾的「呢」「？」已經不見，所以對原文再判一次；
//   - [F1211-05] 沒說出吃了什麼（「早餐前體重 65」是在量體重）；
//   - [F1211-02] 還沒到的日子（「明日午餐…」）；
//   - [F1211-03] 別人吃的（「我弟…午餐吃了…」）.
func canForceMeal(text string, d *intent.Decision) bool {
	if d.Confidence != intent.ConfidenceHigh && d.Alt != "" && !writeVetoScope[d.Alt] {
		return false
	}
	who := beforeEating(text)
	return !fitness.MentionsFuture(who) && !mentionsOtherPerson(who) &&
		!nutrition.LooksLikeQuestion(text) && nutrition.NamesFood(fitness.StripProfileKeywordsAndFillers(text))
}

// forceMealWithBody [F1209-20] 帶身體資料關鍵字、沒有運動的記餐句（「我體重50公斤 午餐吃了牛肉麵」）由程式保證記餐並附提醒（定案 463a596b 第 1 點），
// 不論模型給的信心：低信心會出「記成一餐 / 記成運動」卡、判 log_workout 不記餐、判 update_profile 會把體重寫成 50.
// 條件全成立才改寫：意圖在 writeVetoScope、mealRoutable（述詞 NEVER 用 HasBodyData，會中食物重量）、沒有運動、不是計畫句、canForceMeal.
// 只改 Decision 的 intent / confidence / alt / args（AlsoAsk、Provider、Model 保留）；log 不帶原文.
func (h *WebhookHandler) forceMealWithBody(ctx context.Context, text string, d *intent.Decision) bool {
	if !writeVetoScope[d.Intent] || !h.mealRoutable(text) {
		return false
	}
	if fitness.LooksLikeWorkout(text) || fitness.LooksLikeStrength(text) || nutrition.LooksLikePlan(text) {
		return false
	}
	if !canForceMeal(text, d) {
		return false
	}
	slog.InfoContext(ctx, "intent guard: meal with body data forced to log_meal",
		"intent", d.Intent, "confidence", d.Confidence, reqid.Attr(ctx))
	d.Intent = intent.LogMeal
	d.Confidence = intent.ConfidenceHigh
	d.Alt = ""
	d.Args = map[string]string{}
	return true
}
