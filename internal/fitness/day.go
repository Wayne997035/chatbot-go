package fitness

import (
	"regexp"
	"strings"
)

// DayStatus [F1203-33] ParseDay 的判定結果.
type DayStatus int

// DayStatus 的取值.
const (
	DayNone        DayStatus = iota // 沒有任何日期字
	DayOK                           // 只有同一個日期（offset 為 0、-1 或 -2）
	DayFuture                       // 只有未來日（明天/後天...），不記錄
	DayConflict                     // 一句出現兩個不同日期
	DayUnsupported                  // 大前天等超出前天的日期
)

// dayWordGroup 一組日期同義詞與它代表的日期偏移；future 為真時偏移不使用（未來日一律不寫入）.
type dayWordGroup struct {
	offset int
	future bool
	words  []string
}

// dayWordGroups [F1203-33] 日期字表（比對 normalize 前的原文子字串）.
// 「大前天」「大後天」各含「前天」「後天」，ParseDay 先把大前天/大後天處理掉再比對.
var dayWordGroups = []dayWordGroup{
	{offset: 0, words: []string{"今天", "今日"}},
	{offset: -1, words: []string{"昨天", "昨日", "昨晚", "昨夜"}},
	{offset: -2, words: []string{"前天", "前日", "前晚"}},
	{future: true, words: []string{"明天", "明日", "後天", "大後天"}},
}

// nextPeriodWords 「下週」「下下週」「下個月」這類字.
const nextPeriodWords = `下{1,2}(?:週|周|星期|禮拜|個月)`

// nextPeriod [F1211-10] 在句首（「下週三跑步」）或整句以它收尾（「跑步 30分鐘 下週三」）才是這次運動的日期；後面還有話的是附註（「跑步 30分鐘 下週要比賽」），照舊記今天.
var nextPeriod = regexp.MustCompile(`^\s*(?:我們?)?` + nextPeriodWords + `|` + nextPeriodWords + `[一二三四五六日天末]?[\s\p{P}]*$`)

// dayMaskWords 含日期字但不是日期的常見複合詞（「目前日常」「提前日」含「前日」），比對前先遮蔽.
var dayMaskWords = []string{"目前", "提前"}

// dayMaskPlaceholder 遮蔽用的占位字，不屬於任何日期詞.
const dayMaskPlaceholder = "□"

// dayMasker 把 dayMaskWords 一次換成占位字.
var dayMasker = newDayMasker()

func newDayMasker() *strings.Replacer {
	pairs := make([]string, 0, len(dayMaskWords)*2)
	for _, w := range dayMaskWords {
		pairs = append(pairs, w, dayMaskPlaceholder)
	}
	return strings.NewReplacer(pairs...)
}

// maskDayCompounds 把 dayMaskWords 換成占位字而不是空字串：避免左右字黏成新的日期詞（「昨目前天」→「昨天」）.
func maskDayCompounds(text string) string { return dayMasker.Replace(text) }

// ParseDay [F1203-33] 決定性偵測運動句的日期（不叫 AI、不看 normalize）.
//   - 含「大前天」→ DayUnsupported（只補記今天、昨天、前天）。
//   - 沒有日期字 → (0, DayNone)；只有同一個日期（可重複）→ (offset, DayOK)。
//   - 只有未來字（明天/明日/後天/大後天，可重複或混用）、或句首 / 句尾是「下週」這類字 → (0, DayFuture)。
//   - 出現兩種以上不同日期（含未來字與過去字同現）→ (0, DayConflict)。
//   - 比對前先遮蔽「目前」「提前」這類含日期字的複合詞（SE48-03）.
func ParseDay(text string) (offset int, status DayStatus) {
	if nextPeriod.MatchString(text) {
		return 0, DayFuture
	}
	text = maskDayCompounds(text)
	if strings.Contains(text, "大前天") {
		return 0, DayUnsupported
	}
	found := 0
	var last dayWordGroup
	for _, g := range dayWordGroups {
		for _, w := range g.words {
			if strings.Contains(text, w) {
				found++
				last = g
				break
			}
		}
	}
	switch {
	case found == 0:
		return 0, DayNone
	case found > 1:
		return 0, DayConflict
	case last.future:
		return 0, DayFuture
	default:
		return last.offset, DayOK
	}
}
