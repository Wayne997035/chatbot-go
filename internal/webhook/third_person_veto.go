package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"strconv"
	"strings"
	"unicode/utf8"
)

// thirdPersonWords [F1208-23][F1208-31][F1208-33] 第三人詞：唯一一份（決策 77fb2a5e），數字欄與 sex 欄共用.
// 收單字代名詞「他」「她」：取捨是寧可多問一次也不要把他人數值寫進傳訊者資料（決策 463a596b）；
// 「他說我體重 70」靠「我」豁免保住，「其他」「吉他」靠 thirdPersonExcludedPrefix 排除.
// 詞表外的稱謂（「學長」「表哥」）與中文數字仍是已知殘餘風險.
var thirdPersonWords = []string{
	"朋友", "同事", "同學", "室友", "男友", "女友", "老公", "老婆", "先生", "太太",
	"媽媽", "爸爸", "哥哥", "姐姐", "弟弟", "妹妹", "兒子", "女兒", "小孩", "孩子", "客戶", "老闆", "老師",
	"我媽", "我爸", "我哥", "我姊", "我姐", "我弟", "我妹", "姊姊", "老媽", "老爸", "阿嬤", "阿公", "奶奶", "爺爺", "外婆", "外公",
	// [F1214-40] 簡體寫法（與繁體不同形的 11 個）.
	"同学", "妈妈", "儿子", "女儿", "客户", "老板", "老师", "我妈", "老妈", "阿嬷", "爷爷",
	"他", "她",
}

// thirdPersonExcludedPrefix [F1208-33] 前一個字是這些時，該次出現不算第三人詞（其他、吉他）.
var thirdPersonExcludedPrefix = map[string]string{"他": "其吉"}

// thirdPersonClauseBreaks 子句邊界；'.' 不算，免得切斷小數點.
const thirdPersonClauseBreaks = "，,。；;！!？?\n"

// thirdPersonNear [F1208-23][F1208-61][F1208-62][F1208-64] num 在原文每一次以完整的數字記號出現時（與 intent 的 numberInText 同一套切法，見 intent.NumberSpans）：
// 該次出現的數字左邊原文經 thirdPersonBefore 判第三人就回 true（子句與豁免規則見 thirdPersonBefore）；
// 任一次出現被判第三人就算（寧可問也不要猜，決策 463a596b）；小數（65.5）同樣整段比對.
func thirdPersonNear(text, num string) bool {
	if num == "" {
		return false
	}
	for _, sp := range intent.NumberSpans(text) {
		if sameNumber(text[sp[0]:sp[1]], num) && thirdPersonBefore(text[:sp[0]]) {
			return true
		}
	}
	return false
}

// sameNumber [F1214-13] 原文切出的數字記號 tok 與 num 是同一個數值：字串相等，或兩邊都 ParseFloat 成功且數值相等（「65.0」等於「65」）.
func sameNumber(tok, num string) bool {
	if tok == num {
		return true
	}
	a, errA := strconv.ParseFloat(tok, 64)
	b, errB := strconv.ParseFloat(num, 64)
	return errA == nil && errB == nil && a == b
}

// thirdPersonNearNormalized [F1214-13] 對原文判一次，判不出再對 fitness.NormalizeNumbers(text)（全形轉半形、中文數字轉阿拉伯數字）判一次：「朋友體重六十五」也否決.
func thirdPersonNearNormalized(text, num string) bool {
	return thirdPersonNear(text, num) || thirdPersonNear(fitness.NormalizeNumbers(text), num)
}

// thirdPersonAfterNormalized [F1214-13] 同 thirdPersonNearNormalized，右側版.
func thirdPersonAfterNormalized(text, num string) bool {
	return thirdPersonAfter(text, num) || thirdPersonAfter(fitness.NormalizeNumbers(text), num)
}

// lastThirdPersonWordEnd [F1208-33] s 裡第三人詞 w 最後一次有效出現的結尾位移；沒有回 -1.
// 數字欄與 sex 欄共用這一個判斷，排除「其他」「吉他」.
func lastThirdPersonWordEnd(s, w string) int {
	for {
		i := strings.LastIndex(s, w)
		if i < 0 {
			return -1
		}
		if ex, ok := thirdPersonExcludedPrefix[w]; ok && i > 0 {
			if r, _ := utf8.DecodeLastRuneInString(s[:i]); strings.ContainsRune(ex, r) {
				s = s[:i]
				continue
			}
		}
		return i + len(w)
	}
}

// hasThirdPersonWord s 裡有沒有任何有效的第三人詞.
func hasThirdPersonWord(s string) bool {
	for _, w := range thirdPersonWords {
		if lastThirdPersonWordEnd(s, w) >= 0 {
			return true
		}
	}
	return false
}

// othersVerbs 各項目裡「自己做了」的動詞；「媽媽煮的」「老闆送的」不是在說誰吃的.
var othersVerbs = map[string]string{
	intent.LogMeal:    "吃喝",
	intent.LogWorkout: "跑走做練练動动騎骑游打",
}

// othersDidIt [F1226-40] answer 是否在說 name 這件事是別人做的（「是我弟吃的」「不是我跑的」）：第三人詞或「不是我」後面緊接動詞.
// 和那個人一起的（「跟我弟吃的」）不算.
func othersDidIt(answer, name string) bool {
	did := func(rest string) bool {
		r, _ := utf8.DecodeRuneInString(strings.TrimPrefix(rest, "自己"))
		return strings.ContainsRune(othersVerbs[name], r)
	}
	if _, rest, ok := strings.Cut(answer, "不是我"); ok && did(rest) {
		return true
	}
	for _, w := range thirdPersonWords {
		end := lastThirdPersonWordEnd(answer, w)
		if end < 0 || !did(answer[end:]) {
			continue
		}
		r, _ := utf8.DecodeLastRuneInString(strings.TrimRight(answer[:end-len(w)], "我的男女"))
		if !strings.ContainsRune("跟和與与同陪", r) {
			return true
		}
	}
	return false
}

// selfSpeaking [F1208-32][F1208-37] rest（詞之後到 region 結尾）最後一個「我」是自述 → true；
// 沒有「我」（「自己」不算，「我媽自己量」指媽），或「我」前一個字屬 selfObjectMarkers
// （「朋友比我重」「沒我重」「不像我」是比較句）→ false.
func selfSpeaking(rest string) bool {
	i := strings.LastIndex(rest, "我")
	if i < 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(rest[:i])
	return !strings.ContainsRune(selfObjectMarkers, r)
}

// selfObjectMarkers 「我」前一個字是這些時，「我」是比較或轉述的對象，不是自述.
const selfObjectMarkers = "比沒像如起跟"

// vetoedByWord region 內任一第三人詞、其後（一路到 region 結尾）不是自述 → true.
func vetoedByWord(region string) bool {
	for _, w := range thirdPersonWords {
		end := lastThirdPersonWordEnd(region, w)
		if end >= 0 && !selfSpeaking(region[end:]) {
			return true
		}
	}
	return false
}

// thirdPersonBefore [F1208-32][F1208-36][F1208-55] prefix = 數字左邊的原文.
// 取捨：①視窗只到子句邊界，不設字數上限（長句不漏）；②只有「我」豁免、只認最後一個，前一字屬 selfObjectMarkers 時不豁免；
// ③本子句沒有表內詞也沒有「我」時，繼續逐子句往前帶（清單寫法「我媽身高160，體重55，60歲」；
// 連續的邊界字元視為同一個邊界），直到某子句有表內詞或「我」、或到字串開頭；全程 rune 索引.
// 取捨：多句訊息（「昨天和朋友吃火鍋，回家，今天體重70」）與「朋友跟我一樣 80公斤」會多問一次，
// 方向是問、不寫錯資料（決策 463a596b）.
func thirdPersonBefore(prefix string) bool {
	rs := []rune(prefix)
	end := len(rs)
	for {
		start := end
		for start > 0 && !strings.ContainsRune(thirdPersonClauseBreaks, rs[start-1]) {
			start--
		}
		// [F1208-55] 第二輪起，較後的子句已確認沒有表內詞也沒有「我」，所以只看本子句和看到數字為止等價.
		clause := string(rs[start:end])
		if vetoedByWord(clause) {
			return true
		}
		if hasThirdPersonWord(clause) || strings.Contains(clause, "我") {
			return false
		}
		for start > 0 && strings.ContainsRune(thirdPersonClauseBreaks, rs[start-1]) {
			start--
		}
		if start == 0 {
			return false
		}
		end = start
	}
}

// vetoThirdPersonFields [F1208-23][F1208-24] 逐欄否決：把貼著第三人詞的欄位清成零值，回被否決的欄位數.
// sex 沒有數字可貼，原文任何位置有第三人詞就否決該欄.
func vetoThirdPersonFields(text string, args map[string]string, u *fitness.ProfileUpdate) int {
	n := 0
	if v, ok := args["weight_kg"]; ok && thirdPersonNearNormalized(text, v) {
		u.WeightKG = 0
		n++
	}
	// [F1208-65] 身高帶小數（158.5）同樣否決.
	if v, ok := args["height_cm"]; ok && thirdPersonNearNormalized(text, v) {
		u.HeightCM = 0
		n++
	}
	if v, ok := args["age"]; ok && thirdPersonNearNormalized(text, v) {
		u.Age = 0
		n++
	}
	if _, ok := args["sex"]; ok && hasThirdPersonWord(text) {
		u.Sex = ""
		n++
	}
	return n
}

// thirdPersonAfter [F1208-97][F1214-14] 決策 6756ddbd：num 在原文每一次以完整數字記號出現時，右邊到子句邊界為止的原文有第三人詞就回 true
// （「體重80公斤是我朋友」）；決策 9e21065f：數字左邊到子句邊界那一段 selfSpeaking 為 true 就不看右邊；AI 開關兩條路共用（vetoLegacyProfile、routeUpdateProfile）.
func thirdPersonAfter(text, num string) bool {
	if num == "" {
		return false
	}
	for _, sp := range intent.NumberSpans(text) {
		if !sameNumber(text[sp[0]:sp[1]], num) {
			continue
		}
		// [F1214-14] 決策 9e21065f：數字左邊到子句邊界那一段有自述的「我」就不看右邊（「我體重80公斤 朋友75」「我30歲 男朋友28歲」照寫）.
		left := text[:sp[0]]
		if i := strings.LastIndexAny(left, thirdPersonClauseBreaks); i >= 0 {
			_, w := utf8.DecodeRuneInString(left[i:])
			left = left[i+w:]
		}
		if selfSpeaking(left) {
			continue
		}
		right := text[sp[1]:]
		if i := strings.IndexAny(right, thirdPersonClauseBreaks); i >= 0 {
			right = right[:i]
		}
		if hasThirdPersonWord(right) {
			return true
		}
	}
	return false
}

// vetoRightAttributedFields [F1208-97] 決策 6756ddbd：weight_kg / height_cm / age 三欄在 u 裡仍非零、且數字右邊同一子句有第三人詞時清零，
// 回清掉的欄位數（已被 vetoThirdPersonFields 左側否決的欄位不重算）；性別欄不在此處理.
func vetoRightAttributedFields(text string, args map[string]string, u *fitness.ProfileUpdate) int {
	n := 0
	if u.WeightKG != 0 && thirdPersonAfterNormalized(text, args["weight_kg"]) {
		u.WeightKG = 0
		n++
	}
	if u.HeightCM != 0 && thirdPersonAfterNormalized(text, args["height_cm"]) {
		u.HeightCM = 0
		n++
	}
	if u.Age != 0 && thirdPersonAfterNormalized(text, args["age"]) {
		u.Age = 0
		n++
	}
	return n
}
