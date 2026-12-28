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
	optionRefRe = regexp.MustCompile(`第\s*\d+\s*[個项項天張]?|選\s*\d(?:$|\D)|前\s*\d\s*[個項]|` +
		`\d{1,4}\s*[/／]\s*\d{1,2}|\d{1,2}\s*月\s*\d{1,2}\s*[日號号]?|\d{1,2}\s*[日號号]|\d{1,2}\s*天前`)
	// valueRe 數值：兩位數以上、小數、「點5」、帶單位的一位數、半. 「1下」「1次」多半是「一下」「一次」，不算.
	valueRe = regexp.MustCompile(`\d+\.\d+|\d{2,}|[點点]\d|\d\s*(?:個\s*)?(?:分(?:鐘|钟|[^開开別别鐘钟]|$)|` +
		`小時|鐘頭|公里|km|k|公斤|kg|組|秒|歲|公分|大卡|卡|圈|趟)|[2-9]\s*[下次]|半`)
	// saidValueRe 數字連同單位；和原句一模一樣才算重講一次.
	saidValueRe = regexp.MustCompile(`\d+(?:\.\d+)?(?:個小時|小時|分鐘|分|秒|公里|公斤|kg|km|組|下|歲|公分|大卡)?`)
	// amountRe 運動量連同單位，與只在講大約多少、什麼時段的字.
	amountRe = regexp.MustCompile(`第\d+[個项項天張]?|(?:\d+(?:\.\d+)?個?半?|半個?)(?:小時|鐘頭|分鐘|分|秒|公里|公尺|公斤|kg|km|k|mins?|組|下|次|圈|趟|步|大卡|卡)?|` +
		`大約|約|將近|接近|左右|剛剛|剛才|總共|而已|今天|今早|凌晨|早上|上午|中午|下午|傍晚|晚上|自己|每組|[快有多機每各剛完欸共]`)
	// pickWordsRe 只是在選、沒有講別的內容的字.
	pickWordsRe = regexp.MustCompile(`沒錯|没错|直接|起來|(?i:thank ?you|thanks|thx|ok|yes)|沒問題|没问题|謝謝|谢谢|謝啦|感謝|麻煩|拜託|應該|大概|可能|可以|就行|當然|我是說|才是|` +
		`選項|全部|[一1]起|兩個|2個|後者|前者|才對|感恩|那筆|那[一1]?餐|最[早晚後]|[上下]面|中間|那次|[那這][一1][天個]|(?:記|幫我|麻煩|選)[一1]下|分開|分别|分別|` +
		`記下來|記錄|紀錄|運動|身體資料|更新|第\d+[個项項天張]?|[1-9]號|選[1-9]|` +
		`[就是只那這個天的吧啦喔哦耶呀啊嗯好請幫我你給記成選要對都跑做練動吃了，。、！!～~,.\s]`)
	// doingRe 「要跑」「會吃」是還沒做，「跑了兩個」在講量，都不是在選.
	doingRe = regexp.MustCompile(`[要會会][跑走做練练動动吃喝去]|[跑走做練练動动吃喝]了?(?:兩|2)個`)
	// notReachedRe 沒達到、或叫我們別記的說法；「差不多」本來就含「不」.
	notReachedRe = regexp.MustCompile(`[不沒没未勿]|差[一1]?[點点]|別記|别记`)
	agreeRe      = regexp.MustCompile(`[沒没](?:錯|错|問題|问题)|不客氣|不好意思`)
	// symbolRe 表情符號與標點，不帶內容.
	symbolRe = regexp.MustCompile(`[\p{So}\p{Sk}\x{FE0F}\x{200D}^…:：;；「」()（）]`)
	// refuseRe 表示不要的符號；askRe 在問. 都不能當成單純的選擇.
	refuseRe = regexp.MustCompile(`[❌❎✖✗✘✕🚫🙅👎⛔🛑✋🆖]`)
	askRe    = regexp.MustCompile(`[?？❓❔]`)
	// declineRe 叫我們不要記的說法；「不加辣」「不要香菜」「分別記」不是.
	declineRe = regexp.MustCompile(`(?:^|[^分])[別别](?:[幫帮]我)?[記记]|(?:勿|不要|不用|先不)(?:[幫帮]我)?[記记]|取消|` +
		`(?:^|[，,。\s])(?:先不要|不要|不用)[了喔啦]?(?:$|[，,。\s])`)
	// pickNumberRe 整句本來就只是在報選項編號（2、記運動 2、1跟2）；「跑了2」不是.
	pickNumberRe = regexp.MustCompile(`^(?:記成?|運動|一餐|更新|身體資料|我?選|我?要|第|就|請|幫我|是|[，,。])*` +
		`([1-9])(?:(?:跟|和|、|,|，)([1-9]))?(?:個|项|項|號|吧|的|都要|都記|謝謝|[，,。])*$`)
	leadNumRe = regexp.MustCompile(`\d+(?:\.\d+)?|半`)
)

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
	said := symbolRe.ReplaceAllString(squeeze(answer), "")
	if refuseRe.MatchString(answer) || askRe.MatchString(answer) || doingRe.MatchString(said) {
		return false
	}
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

// OnlyAddsAmount 原句沒有運動量時，回答除了在選、日子、運動名稱與運動量，沒有講別的內容. 認不出的字同 OnlyPicks 一律算有.
func OnlyAddsAmount(answer string, options []string, now time.Time) bool {
	rest := strings.Join(strings.Fields(normalize(answer)), "")
	for _, a := range aliasIndex {
		rest = strings.ReplaceAll(rest, a.text, "")
	}
	for _, w := range strengthLexicon {
		rest = strings.ReplaceAll(rest, w, "")
	}
	return OnlyPicks("", amountRe.ReplaceAllString(rest, ""), options, now, nil)
}

// isOption n 是卡上有的選項編號.
func isOption(n string, options int) bool { return int(n[0]-'0') <= options }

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

// Refuses 補充表示不要記（❌、別記、取消），或反過來在問（記第一個？）.
func Refuses(answer string) bool {
	return refuseRe.MatchString(answer) || askRe.MatchString(answer) || declineRe.MatchString(normalize(answer))
}

// Negates 補充裡有否定、拒絕或在問（不是 40 分鐘、沒跑到、40 分鐘？）；「沒錯」「沒問題」不算.
func Negates(answer string) bool {
	return Refuses(answer) || notReachedRe.MatchString(agreeRe.ReplaceAllString(normalize(answer), ""))
}

// MentionsFuture 句中任何位置有還沒到的日子（明天、明早、下週…）.
func MentionsFuture(text string, now time.Time) bool {
	s := scanDays(text, now)
	return len(s.weekNotes) > 0 || slices.ContainsFunc(s.frags, func(f dayFrag) bool { return f.kind == fragFuture })
}
