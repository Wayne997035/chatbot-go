package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/nutrition"
	"regexp"
	"strings"
	"unicode"
)

// 又做又問 [F1223-30]：「今天跑步30分鐘 再跑10公里會不會太多」只記做完的 30 分鐘.
// 「再」也可以是「然後」，所以整段話要完整符合「再＋動作＋量＋會不會太多 / 可以嗎」或「要不要＋動作＋量」才算還沒做；
// 其他說法一律照舊看整句，不能為了擋沒做的而少記做完的.

const (
	// askAmount 數字加單位；單位與 fitness.Parse、HasRecordSignal 認得的一致.
	askAmount = `(?:[\d\x{FF10}-\x{FF19}.．零一二兩三四五六七八九十百千半]+個?半?(?:分鐘|分|小時|鐘頭|公里|公尺|米|km|k|m|組|下|秒|次|大卡|千卡|卡)|半馬|全馬|半程馬拉松|馬拉松)`
	// askAllowed 問的是能不能做；「太累了」「消耗多少」「膝蓋痛怎麼辦」都不是.
	askAllowed = `(?:會不會(?:太|過)[多久少量累晚]|會?(?:太|過)[多久少量累晚]嗎|可以嗎|可以[?？]|好嗎|好不好|行嗎|ok嗎)[?？]?`
)

var (
	// reAskClause 以空白與標點切開的子句；句尾問號跟著子句.
	reAskClause = regexp.MustCompile(`[^\s，,。；;、！!？?]+[？?]*`)
	// reAskWorkout、reAskMeal 比對去掉空白與標點的整段話；前面可以有一小句感想（「累了再跑…」）.
	reAskWorkout = regexp.MustCompile(`(?i)^(?:[^0-9再]{0,6}了)?` +
		`(?:再[^了完過後]{0,4}` + askAmount + `+` + askAllowed + `|要不要[^了完過後]{0,5}` + askAmount + `+[?？]?)$`)
	reAskMeal  = regexp.MustCompile(`(?i)^再[吃喝來點][^了完過後剛熱]{1,8}` + askAllowed + `$`)
	reAskAlone = regexp.MustCompile(`(?i)^(?:這樣)?` + askAllowed + `$`)
	reAskMore  = regexp.MustCompile(`再|要不要`)
	// reAskOrder 有先後順序的說法：後面的「再」是做完的下一件事.
	reAskOrder = regexp.MustCompile(`先|然後|接著|之後|後來`)
)

// matchAsk 子句 from 到 to（含）接起來是否完整符合 re.
func matchAsk(re *regexp.Regexp, text string, clauses [][]int, from, to int) bool {
	if from < 1 || to >= len(clauses) {
		return false
	}
	var sb strings.Builder
	for _, c := range clauses[from : to+1] {
		sb.WriteString(text[c[0]:c[1]])
	}
	return re.MatchString(sb.String())
}

// workoutBeforeAsk 運動句只留第一個「能不能再做」的量之前的部分；問句後面又說了別的量就照舊看整句.
func workoutBeforeAsk(text string) (string, bool) {
	clauses := reAskClause.FindAllStringIndex(text, -1)
	done := -1 // 最後一個做完的量所在的子句
	for i, c := range clauses {
		if !fitness.HasRecordSignal(text[c[0]:c[1]]) {
			continue
		}
		end := -1
		for _, span := range [][2]int{{i, i}, {i, i + 1}, {i - 1, i}, {i - 1, i + 1}} { // 動作與問句可能各自被空白分開
			if done >= 0 && span[0] > done && matchAsk(reAskWorkout, text, clauses, span[0], span[1]) {
				end = span[1]
				break
			}
		}
		if end < 0 {
			done = i
			continue
		}
		before := text[:clauses[done][1]]
		if reAskOrder.MatchString(text[:clauses[end][1]]) || saysExercise(text[len(before):]) || laterAmount(text, clauses[end+1:]) {
			return text, false
		}
		return before, true
	}
	return text, false
}

// saysExercise 「再 / 要不要」之前還說了別的運動或數字（「深蹲60公斤 再做5組會不會太多」的深蹲）：那是做完的，不能跟著丟掉.
func saysExercise(rest string) bool {
	if more := reAskMore.FindStringIndex(rest); more != nil {
		rest = rest[:more[0]]
	}
	return namesExercise(rest) || strings.ContainsFunc(rest, unicode.IsDigit)
}

func namesExercise(text string) bool {
	return fitness.LooksLikeWorkout(text) || fitness.HasStrengthLexicon(text)
}

// laterAmount 後面的子句還說了別的運動，或有不是問句的量（「平常都跑5公里」「還有深蹲60公斤」）.
func laterAmount(text string, clauses [][]int) bool {
	for _, c := range clauses {
		t := text[c[0]:c[1]]
		if namesExercise(t) || fitness.HasRecordSignal(t) && !nutrition.LooksLikeQuestion(t) {
			return true
		}
	}
	return false
}

// mealBeforeAsk 餐點句拿掉「再吃一個會不會太多」那段，前後吃掉的都留著；「再加一顆蛋」的蛋多半已經吃了，不拿掉.
func mealBeforeAsk(text string) (string, bool) {
	clauses := reAskClause.FindAllStringIndex(text, -1)
	for i := 1; i < len(clauses); i++ {
		end := i
		if !matchAsk(reAskMeal, text, clauses, i, end) {
			end++
			if !matchAsk(reAskMeal, text, clauses, i, end) || !matchAsk(reAskAlone, text, clauses, end, end) { // 下一個子句只能是問能不能
				continue
			}
		}
		before := text[:clauses[i-1][1]]
		if !nutrition.HasMealContent(before) || reAskOrder.MatchString(text[:clauses[end][1]]) {
			return text, false
		}
		rest, _ := mealBeforeAsk(before + text[clauses[end][1]:])
		return rest, true
	}
	return text, false
}
