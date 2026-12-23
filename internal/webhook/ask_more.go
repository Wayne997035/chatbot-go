package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/nutrition"
	"regexp"
	"strings"
)

// 又做又問 [F1223-30]：「今天跑步30分鐘 再跑10公里會不會太多」只記做完的 30 分鐘.
// 只有說「再」「要不要」的量才算還沒做；分不出來就照舊看整句，不能為了擋沒做的而少記做完的.

var (
	// reAskClause 以空白與標點切開的子句；句尾問號跟著子句，才判得出是不是問句.
	reAskClause = regexp.MustCompile(`[^\s，,。；;、！!？?]+[？?]*`)
	// reAskAmount 第一個「數字加單位」的位置；單位與 fitness.Parse、HasRecordSignal 認得的一致.
	reAskAmount = regexp.MustCompile(`(?i)[0-9０-９.．零一二兩三四五六七八九十百千半]+\s*個?半?\s*(?:分|小時|鐘頭|h|min|公里|公尺|米|k|m|組|下|秒|次|大卡|千卡|卡|cal)|半馬|全馬|半程馬拉松|馬拉松`)
	// reAskDone 問的是熱量或消耗：多半是做完、吃完才問（「再跑5公里消耗多少」「再加一顆蛋熱量多少」）.
	reAskDone = regexp.MustCompile(`多少|幾|熱量|消耗|燃脂`)
	// reAskAllowed 獨立一句的「會不會太多」「可以嗎」：問的是前一個子句能不能做.
	reAskAllowed = regexp.MustCompile(`^(?:這樣|那|是不是|應該)?(?:會不會|會|是不是)?(?:太|過)[多久少量累晚]|^(?:這樣)?(?:可以|好|行|ok|OK)(?:嗎|不好|[?？])`)
)

// askedClauses 回傳每個子句的位置，以及一個判斷：第 i 個子句是不是在問「能不能再做」；回傳問句結束在第幾個子句，不是就回 -1.
func askedClauses(text string) (clauses [][]int, askEnd func(i int) int) {
	clauses = reAskClause.FindAllStringIndex(text, -1)
	at := func(i int) string { return text[clauses[i][0]:clauses[i][1]] }
	return clauses, func(i int) int {
		switch {
		case reAskDone.MatchString(at(i)):
			return -1
		case nutrition.LooksLikeQuestion(at(i)):
			return i
		case i+1 < len(clauses) && reAskAllowed.MatchString(at(i+1)):
			return i + 1
		}
		return -1
	}
}

// moreAsked 量前面那段字說了「再」或「要不要」，而且從那裡到量之間沒有「了」（「再跑了10公里」是做完的）.
func moreAsked(span string) bool {
	amount := reAskAmount.FindStringIndex(span)
	if amount == nil {
		return false
	}
	lead := span[:amount[0]]
	mark := max(strings.LastIndex(lead, "再"), strings.LastIndex(lead, "要不要"))
	return mark >= 0 && !strings.Contains(lead[mark:], "了")
}

// workoutBeforeAsk 運動句拿掉第一個「能不能再做」的量之後的部分；問句後面又說了別的量就照舊看整句.
func workoutBeforeAsk(text string) (string, bool) {
	clauses, askEnd := askedClauses(text)
	done := -1 // 最後一個做完的量結束的位置
	for i, c := range clauses {
		if !fitness.HasRecordSignal(text[c[0]:c[1]]) {
			continue
		}
		end := askEnd(i)
		if done < 0 || end < 0 || !moreAsked(text[done:c[1]]) {
			done = c[1]
			continue
		}
		for _, later := range clauses[end+1:] {
			if t := text[later[0]:later[1]]; fitness.HasRecordSignal(t) && !nutrition.LooksLikeQuestion(t) {
				return text, false
			}
		}
		return text[:done], true
	}
	return text, false
}

// mealBeforeAsk 餐點句拿掉「再吃一個會不會太多」那段，前後吃掉的都留著；「再加一顆蛋」的蛋多半已經吃了，不拿掉.
func mealBeforeAsk(text string) (string, bool) {
	clauses, askEnd := askedClauses(text)
	for i := 1; i < len(clauses); i++ {
		c := text[clauses[i][0]:clauses[i][1]]
		if !strings.HasPrefix(c, "再") || strings.HasPrefix(c, "再加") || strings.Contains(c, "了") {
			continue
		}
		before, end := text[:clauses[i-1][1]], askEnd(i)
		if end < 0 || !nutrition.HasMealContent(before) {
			continue
		}
		rest, _ := mealBeforeAsk(before + text[clauses[end][1]:])
		return rest, true
	}
	return text, false
}
