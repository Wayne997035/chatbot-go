package fitness

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// 反問卡後的打字回答帶了自己的數值、日期或運動時，能不能和原句併成一筆.

var (
	// optionRefRe 講選項或日期的數字，不是數值：第2個、選2、2號選項、前2個、12/8、12月8日、8號、3天前.
	optionRefRe = regexp.MustCompile(`第\s*\d+\s*[個项項天張]?|選\s*\d(?:$|\D)|前\s*\d\s*[個項]|\d{1,4}\s*[/／]\s*\d{1,2}|\d{1,2}\s*月\s*\d{1,2}\s*[日號号]?|\d{1,2}\s*[日號号]|\d{1,2}\s*天前`)
	// valueRe 數值：兩位數以上、小數、「點5」、帶單位的一位數、半. 「1下」「1次」多半是「一下」「一次」，不算.
	valueRe = regexp.MustCompile(`\d+\.\d+|\d{2,}|[點点]\d|\d\s*(?:個\s*)?(?:分|小時|鐘頭|公里|km|k|公斤|kg|組|秒|歲|公分|大卡|卡|圈|趟)|[2-9]\s*[下次]|半`)
	// saidValueRe 數字連同單位；和原句一模一樣才算重講一次.
	saidValueRe = regexp.MustCompile(`\d+(?:\.\d+)?(?:個小時|小時|分鐘|分|秒|公里|公斤|kg|km|組|下|歲|公分|大卡)?`)
	// pickWordsRe 只是在選、沒有講別的內容的字.
	pickWordsRe = regexp.MustCompile(`沒錯|没错|沒問題|没问题|謝謝|谢谢|謝啦|感謝|麻煩|拜託|應該|大概|可能|可以|就行|選項|全部|[一1]起|兩個|2個|後者|前者|那次|[一1]天|記下來|記錄|紀錄|運動|身體資料|更新|(?i:ok)|第\d+[個項項天張]?|[1-9]號|選[1-9]|[就是只那這個天的吧啦喔哦耶呀啊嗯好請幫我你給記成選要對才都跑做練動吃了，。、！!～~,.\s]`)
	// pickNumberRe 整句本來就只是在報選項編號（2、記運動 2、1跟2）；「跑了2」不是.
	pickNumberRe = regexp.MustCompile(`^(?:記成?|運動|一餐|更新|身體資料|我?選|我?要|第|就|請|幫我|是|[，,。])*([1-9])(?:(?:跟|和|、|,|，)([1-9]))?(?:個|项|項|號|吧|的|都要|都記|謝謝|[，,。])*$`)
	leadNumRe    = regexp.MustCompile(`\d+(?:\.\d+)?|半`)
)

// ValuesDiffer 回答裡有原句沒寫過的數值；原句一個數值都沒有時不算（回答就是在補它）.
func ValuesDiffer(original, answer string) bool {
	had := valuesOf(original)
	return len(had) > 0 && slices.ContainsFunc(valuesOf(answer), func(n string) bool { return !slices.Contains(had, n) })
}

// valuesOf 句中每個數值的數字部分.
func valuesOf(text string) []string {
	var out []string
	for _, m := range valueRe.FindAllString(optionRefRe.ReplaceAllString(normalize(text), " "), -1) {
		out = append(out, strings.TrimSuffix(leadNumRe.FindString(m), ".0"))
	}
	return out
}

// OnlyPicks 回答除了選項、選到的日子（picked，可空）與原句寫過的數值，沒有講別的內容.
// 認不出的字一律算「有別的內容」：寧可請使用者重傳，也不寫可能錯的.
func OnlyPicks(original, answer string, options []string, now time.Time, picked *int) bool {
	if off, status := ParseDayAt(answer, now); status == DayOK && (picked == nil || off == *picked) {
		answer = ReplaceDateWords(answer, now, "")
	} else if status != DayNone {
		return false
	}
	for _, o := range options {
		answer = strings.ReplaceAll(answer, o, "")
	}
	squeeze := func(t string) string { return strings.Join(strings.Fields(normalize(t)), "") }
	said := squeeze(answer)
	if m := pickNumberRe.FindStringSubmatch(said); m != nil {
		return isOption(m[1], len(options)) && (m[2] == "" || isOption(m[2], len(options)))
	}
	had := saidValueRe.FindAllString(squeeze(original), -1)
	rest := saidValueRe.ReplaceAllStringFunc(pickWordsRe.ReplaceAllString(said, ""), func(v string) string {
		if slices.Contains(had, v) {
			return ""
		}
		return v
	})
	return pickWordsRe.ReplaceAllString(rest, "") == ""
}

// isOption n 是卡上有的選項編號.
func isOption(n string, options int) bool { return int(n[0]-'0') <= options }

// SaysNumber 回答除了選項編號以外還有任何數字，含「一百七」這類中文寫法.
func SaysNumber(answer string, options []string) bool {
	for _, o := range options {
		answer = strings.ReplaceAll(answer, o, "")
	}
	said := strings.Join(strings.Fields(normalize(answer)), "")
	if m := pickNumberRe.FindStringSubmatch(said); m != nil {
		return !isOption(m[1], len(options))
	}
	return HasNumeral(pickWordsRe.ReplaceAllString(optionRefRe.ReplaceAllString(said, ""), ""))
}

// HasValue 句中有沒有運動量或其他數值（全馬、半馬也算）.
func HasValue(text string) bool { return len(valuesOf(text)) > 0 || Parse(text).HasAmount() }

// ActivityDiffers 回答裡有任何一種運動和原句的不同；其中一句沒講運動時不算.
func ActivityDiffers(original, answer string) bool {
	had := FindActivity(normalize(original))
	if had == nil {
		return false
	}
	rest := normalize(answer)
	for _, a := range aliasIndex { // 長的別名先比，比過就拿掉，短的才不會又命中同一段
		if !strings.Contains(rest, a.text) {
			continue
		}
		if a.activity.Name != had.Name {
			return true
		}
		rest = strings.ReplaceAll(rest, a.text, " ")
	}
	return false
}

// MentionsFuture 句中任何位置有還沒到的日子（明天、明早、下週…）.
func MentionsFuture(text string, now time.Time) bool {
	s := scanDays(text, now)
	return len(s.weekNotes) > 0 || slices.ContainsFunc(s.frags, func(f dayFrag) bool { return f.kind == fragFuture })
}
