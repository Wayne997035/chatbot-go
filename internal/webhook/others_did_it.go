package webhook

import (
	"chatbot-go/internal/intent"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 打字回答反問卡時說「那是別人吃的、別人做的」：選到的項目不寫進使用者的紀錄. 人稱沿用 thirdPersonWords.
// 說法列不完，所以預設就擋：提到別人、又不是和他一起或他煮的送的，就當作不要記；回覆會明講沒有記錄.

// othersMatter 選了就直接寫進餐點或運動紀錄的項目. 其他寫入項目為什麼不在內，見 TestOthersMatterCoversEveryWrite.
var othersMatter = map[string]bool{intent.LogMeal: true, intent.AddToMeal: true, intent.AdjustPortion: true, intent.LogWorkout: true}

// othersTogether 人稱前面有這些字，是和那個人一起.
const othersTogether = "跟和與与陪帶带"

// togetherWho 「跟」與人稱之間可以有的修飾：跟著老師、跟我的兩個大學同學、跟公司同事.
const togetherWho = "著着我的他她那這这一兩两三四幾几個个位群些大學学高國国小中公司好老男女前新 "

// notWith 食物與外帶的「帶、和」不是「和誰一起」；換成一樣長的字，位置才對得上.
var notWith = strings.NewReplacer("外帶", "□□", "外带", "□□", "海帶", "□□", "海带", "□□", "和牛", "□□", "和風", "□□")

// othersHelped 提到那個人是因為東西是他弄的、送的、說的，或兩個人分著吃，不是在說只有他吃.
var othersHelped = []string{
	"煮", "做", "弄", "煎", "炒", "烤", "滷", "包", "買", "买", "送", "給", "给", "請", "请", "加", "帶", "带", "點的", "点的", "切", "分", "準備",
	"推薦", "介紹", "說", "教", "叫", "約", "揪", "開的", "家", "聚", "會", "生日", "也", "一起",
}

// othersDidIt [F1226-40] answer 是否在說 name 這件事是別人做的. 逐個子句看，每個人稱的每次出現都看.
func othersDidIt(answer, name string) bool {
	if !othersMatter[name] {
		return false
	}
	clauses := strings.FieldsFunc(answer, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(thirdPersonClauseBreaks, r) })
	return slices.ContainsFunc(clauses, func(clause string) bool {
		if name == intent.LogWorkout {
			clause = strings.ReplaceAll(clause, "做", "") // 運動的「我弟做的」就是他做的，不是他做給我的.
		}
		return notMe(clause) || slices.ContainsFunc(thirdPersonWords, func(w string) bool { return onlyOther(clause, w) })
	})
}

// notMe 「不是我吃的」「不是我的」「不是我」；「不是我煮的」「不是我一個人吃的」「不是我弟吃的」不算.
func notMe(clause string) bool {
	return slices.ContainsFunc(strings.Split(clause, "不是我")[1:], func(after string) bool {
		who, _, _ := strings.Cut(strings.ReplaceAll(after, "喝", "吃"), "吃")
		return !helped(after) && !strings.Contains(after, "一個人") && !hasThirdPersonWord("我"+who)
	})
}

// onlyOther clause 裡人稱 w 有沒有哪一次出現是在說那個人自己（「是我弟吃的」「是我弟啦」「我弟的午餐」）.
func onlyOther(clause, w string) bool {
	for s := clause; ; {
		end := lastThirdPersonWordEnd(s, w)
		if end < 0 {
			return false
		}
		s = s[:end-len(w)]
		if !strings.HasSuffix(strings.TrimRight(s, "我的男女"), "不是") && !togetherWithMe(s, w) && !helped(clause[end:]) {
			return true
		}
	}
}

// helped 只看到「吃、喝」為止（「他吃的不是他買的」還是他吃的）；吃剩的、吃了一半的是兩個人分.
func helped(after string) bool {
	if i := strings.IndexAny(after, "吃喝"); i >= 0 {
		rest := strings.TrimLeft(after[i+len("吃"):], "了掉")
		if strings.HasPrefix(rest, "剩") || strings.HasPrefix(rest, "一半") {
			return true
		}
		after = after[:i]
	}
	return slices.ContainsFunc(othersHelped, func(w string) bool { return strings.Contains(after, w) })
}

// togetherWithMe before（人稱前面的字）以「跟、和…」帶出這個人，中間只有「兩個」「大學」這類修飾或另一個人（「跟爸爸媽媽吃的」）.
// 隔著別的字就不是和他一起：「和牛被我弟吃了」「外帶那份被我弟吃了」「飯和那個我弟吃了」. 「我爸跟我媽吃的」由前面那個人擋下.
func togetherWithMe(before, w string) bool {
	i := strings.LastIndexAny(notWith.Replace(before), othersTogether)
	if i < 0 {
		return false
	}
	_, size := utf8.DecodeRuneInString(before[i:])
	between := before[i+size:]
	if strings.HasPrefix(w, "我") && strings.ContainsAny(between, "那這这") {
		return false
	}
	for _, p := range thirdPersonWords {
		between = strings.ReplaceAll(between, p, "")
	}
	return strings.Trim(between, togetherWho) == ""
}
