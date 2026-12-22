package weather

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 一週建議的分工：哪幾天下雨、哪天最適合出門由程式依降雨機率寫，AI 只寫建議句，句子裡不得出現日子與數字.
// 日子與數字都由程式印，AI 就沒有機會講錯天或講錯數字. 這裡的規則只用來驗證 AI 的輸出，不用來判斷使用者想問什麼.
// 誤擋一句的代價是換下一個模型，全部不合格才少那一句；放過一句的代價是使用者看到互相矛盾的回覆.

const (
	weekTextMaxRunes = 60
	lowPoPLead       = "降雨機率都不高"
	// weekPunctuation 句子裡除了漢字以外准許的字元；刻意不含半形與全形句點、@（網址、帳號）.
	weekPunctuation = " ，。、；：！？（）「」『』“”‘’～—…,!?:;()~-/／\u3000"
)

var (
	// weekLatinWords 准許的外文用詞.
	weekLatinWords = strings.NewReplacer("UV", "", "T恤", "", "T 恤", "", "POLO衫", "", "POLO 衫", "")
	// weekNeutral 含有日子字樣、但不是在講日子的常用詞；比對前先換掉.
	weekNeutral = strings.NewReplacer(
		"下一週中", "下一週", "上一週中", "上一週", "下一周中", "下一周", "上一周中", "上一周",
		"本週中午", "中午", "這週中午", "中午", "整週中午", "中午", "一週中", "", "本周中午", "中午", "這周中午", "中午", "整周中午", "中午", "一周中", "",
		"週間歇", "間歇", "周間歇", "間歇", "周邊", "附近", "週邊", "附近", "周圍", "附近", "週圍", "附近", "周遭", "附近", "週遭", "附近", "如今天氣", "天氣", "如今明顯", "明顯",
		"前半小時", "", "後半小時", "", "前半夜", "夜", "後半夜", "夜", "清明", "", "黎明", "清早", "透明", "",
		"避免", "避", "以免", "以", "難免", "難", "不可以不帶", "要帶", "為免", "為", "不可不帶", "要帶",
	)
	// weekDayWords 指到某一天或某幾天的字詞（星期、第幾天、上下週另外判）；不收「前天」（「目前天氣」會被誤擋）.
	weekDayWords = []string{
		"今天", "明天", "昨天", "今日", "明日", "昨日", "今晚", "明晚", "昨晚", "今早", "明早", "今夜", "明夜", "今明", "明後", "今起", "明起", "大後天",
		"隔天", "隔日", "翌日", "次日", "首日", "前幾天", "後幾天", "假日", "平日", "連假", "聖誕", "跨年", "元旦", "除夕", "春節", "過年", "冬至",
		"週末", "周末", "週初", "周初", "週中", "周中", "週間", "周間", "半週", "半周", "前半", "後半", "月底", "月初",
	}
	reWeekday   = regexp.MustCompile(`(?:週|周|星期|禮拜)([一二三四五六日天])`)
	reWeekShift = regexp.MustCompile(`[上下][個一]?(?:週|周|星期|禮拜)`)
	reDayCount  = regexp.MustCompile(`(?:第[一二三四五六七八九十]+|最後一|[二三四五六七八九十兩]個?)[天日]`)
	// reWordNumber 中文數字加單位（七成、十幾度、二十二號、十一點）與連續的中文數字（電話號碼）.
	reWordNumber = regexp.MustCompile(`[一二三四五六七八九十百兩廿卅幾零]多?(?:成|度|%|％|級|分之|號|月)|(?:[二三四五六七八九十廿卅幾]|[十廿卅]一)日|(?:[二三四五六七八九十兩]|十一)點|` +
		`(?:[零〇一二三四五六七八九十壹貳參叁肆伍陸柒捌玖]-?){4,}|[攝華]氏[零一二三四五六七八九十百兩廿卅]|過半`)
	// 有雨的時候不得說沒有雨、不用帶傘，也不得說整段都放晴；逐個子句比對（reClause）.
	reClause = regexp.MustCompile(`[，,、。；;：:！!？?]`)
	// reCondition 子句裡有這些詞就是在講條件或時段（若當天沒下雨、只要不下雨、趁沒下雨、等雨停、不管有沒有下雨），不是否認下雨.
	reCondition = regexp.MustCompile(`若|如果|要是|假如|只要|即使|即便|就算|除非|不管|無論|不論|有沒有|有無|下不下|趁|等(?:到|沒|不|雨|天)|^(?:沒有?|不)下?雨就`)
	reNoRain    = regexp.MustCompile(`(?:不太?(?:會|可能|容易)?|不[大易]會?|沒有?|無)(?:再|什麼|明顯|任何|遇到|下|降|有|風)*雨`)
	// reBlanket 有條件詞、但說的還是整段沒有雨（趁這週沒有雨、無論哪天都不會下雨）.
	reBlanket = regexp.MustCompile(`趁.*(?:整週|這週|本週|這幾天|天天)|(?:不管|無論|即使|就算).*[都也]不會下雨`)
	reNoGear  = regexp.MustCompile(`(?:不用|不必|不太?需要?|無需|無須|免|沒有?必要|用不到|用不著|可以?不帶)(?:特地|特別|額外|另外|隨身|準備|攜帶|任何|帶|撐|多|再|把)*(?:雨傘|傘|雨具)|` +
		`不帶(?:傘|雨具)(?:出門)?也(?:沒|可|行|無)|可以把(?:雨)?(?:傘|雨具)收|傘可以?收進包|(?:傘|雨具)(?:可以|可|就)*(?:(?:不用|不必|不需要?|免)(?:帶|準備|攜帶)|收起|收了|放家)`)
	// reRaincoat 穿雨衣所以不撐傘，不是叫人不用帶雨具.
	reRaincoat = regexp.MustCompile(`(?:穿雨衣|防水外套|防潑水外套)[^。；也]{0,4}(?:不用|免)撐傘|不用撐傘[，,]?改?穿雨衣`)
	// reNoWorry 叫人不用擔心下雨；整句有做法（reRainPlan）時是正常建議.
	reNoWorry  = regexp.MustCompile(`(?:不用|不必|不需要?|無需|無須)(?:再|太|特別)*擔心(?:會)?[下淋降]?雨`)
	reRainPlan = regexp.MustCompile(`室內|傘|雨衣|雨具|雨鞋|雨靴|防水`)
	reAllDry   = regexp.MustCompile(`(?:整週|這週|本週|這幾天|每天|天天|全程)(?:的天氣|天氣|都|很|會|是|持續)*放?晴`)
	// reLowPoP 說降雨機率低；程式自己就寫「降雨機率都不高」時，跟著講不算矛盾.
	reLowPoP = regexp.MustCompile(`降雨(?:機率|機會)(?:都|很|偏|較|會|極|非常)*(?:低|不高)`)
	// dryMomentTails 接在「沒有雨」後面時講的是時段、做法或雨具（無雨的早晨、沒下雨再出門、沒有雨具），不是否認下雨.
	dryMomentTails = []string{
		"的話", "時", "的時", "空檔", "的空檔", "的日子", "日適", "的早晨", "的早上", "的上午", "的中午", "的午後", "的下午", "的傍晚", "的晚上",
		"再", "後", "具", "傘", "衣的", "衣就", "鞋",
	}
	allDryTails = []string{"雨", "轉", "時", "午後", "天不", "天少", "朗的日子少"}
	lowPoPTails = []string{"的", "時", "那", "一點"}
	// blanketWords 接在「沒有雨」前面時是整段期間的斷言（整週都是無雨的日子），後面接時段詞也算否認.
	blanketWords = []string{"都", "都是", "皆", "皆是", "全是", "整週", "天天"}
	// stillAfter 這些詞後面的「後天」仍是後天（不過後天有雨）.
	stillAfter = []string{"不過", "雖然", "不然", "然而", "可以", "所以"}
	// wholeWeekTails 「這週」「整週」後面接這些詞時，「天」「日」「一」屬於後面的詞（這週天氣、本週日夜溫差、這週一直），不是星期幾.
	wholeWeekTails = []string{
		"天氣", "天天", "天空", "天色", "天晴", "天熱", "天冷", "天涼", "天乾", "天候", "日夜", "日間", "日照", "日光", "日曬", "日溫差",
		"一直", "一定", "一片", "一律", "一樣", "一件", "一整", "一路", "一起", "一般",
	}
)

// checkWeekText 一句建議：C3 形式（有漢字、不超過 60 字、只有漢字與常用標點）、C4 沒有數字、C5 沒有點名日子.
func checkWeekText(label, text string) error {
	plain := weekNeutral.Replace(strings.Join(strings.Fields(text), ""))
	switch {
	case !strings.ContainsFunc(text, isHan):
		return fmt.Errorf("C3: %s has no words", label)
	case utf8.RuneCountInString(strings.TrimSpace(text)) > weekTextMaxRunes:
		return fmt.Errorf("C3: %s is longer than %d characters", label, weekTextMaxRunes)
	case strings.ContainsFunc(text, unicode.IsNumber) || reWordNumber.MatchString(plain):
		return fmt.Errorf("C4: %s has a number", label)
	case namesDay(plain):
		return fmt.Errorf("C5: %s names a day", label)
	case strings.ContainsFunc(weekLatinWords.Replace(strings.TrimSpace(text)), func(r rune) bool {
		return !isHan(r) && !strings.ContainsRune(weekPunctuation, r)
	}):
		return fmt.Errorf("C3: %s has a character that is not allowed", label)
	}
	return nil
}

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

// namesDay 文字點名了某一天或某幾天（已換掉 weekNeutral 的詞）.
func namesDay(text string) bool {
	return slices.ContainsFunc(weekDayWords, func(w string) bool { return strings.Contains(text, w) }) ||
		reWeekShift.MatchString(text) || reDayCount.MatchString(text) || namesWeekday(text) || namesDayAfterTomorrow(text)
}

// namesWeekday 點名星期幾；「這週天氣」「本週日夜溫差」「這週一直有雨」不算.
func namesWeekday(text string) bool {
	for _, loc := range reWeekday.FindAllStringSubmatchIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:loc[0]])
		whole := strings.ContainsRune("這本整一個", before)
		rest := text[loc[2]:]
		sunday := strings.HasPrefix(rest, "天天氣") && !strings.HasPrefix(rest, "天天氣溫")
		if strings.HasPrefix(rest, "一次") || whole && !sunday && hasAnyPrefix(rest, wholeWeekTails) { // 每週一次
			continue
		}
		return true
	}
	return false
}

// namesDayAfterTomorrow 點名「後天」「後日」；「雨後天晴」「入夜後天氣」「降溫後天氣」「回家後日常」不算.
func namesDayAfterTomorrow(text string) bool {
	for rest := 0; ; {
		at := strings.Index(text[rest:], "後")
		if at < 0 {
			return false
		}
		before, after := text[:rest+at], text[rest+at+len("後"):]
		rest += at + len("後")
		if !hasAnyPrefix(after, []string{"天", "日"}) {
			continue
		}
		prev, _ := utf8.DecodeLastRuneInString(before)
		if !isHan(prev) || hasAnySuffix(before, stillAfter) {
			return true
		}
		// 前一字讓「後」屬於前面的詞（雨後天晴、午後日照）；或後面是「天氣」（「後天氣溫」除外）、「日常」.
		weather := strings.HasPrefix(after, "天氣") && !strings.HasPrefix(after, "天氣溫")
		if !strings.ContainsRune("雨午之晴過停晚夜晨早落班動飯汗以然隨往而稍", prev) && !weather && !strings.HasPrefix(after, "日常") {
			return true
		}
	}
}

func hasAnyPrefix(s string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}

func hasAnySuffix(s string, suffixes []string) bool {
	return slices.ContainsFunc(suffixes, func(p string) bool { return strings.HasSuffix(s, p) })
}

// deniesRain 文字說不會下雨或不用帶傘；條件句與只講某個時段的不算. lowPoPPrinted = 程式自己寫了「降雨機率都不高」.
func deniesRain(text string, lowPoPPrinted bool) bool {
	text = weekNeutral.Replace(strings.Join(strings.Fields(text), ""))
	text = reRaincoat.ReplaceAllString(text, "雨衣")
	if reNoWorry.MatchString(text) && !reRainPlan.MatchString(text) {
		return true
	}
	return slices.ContainsFunc(reClause.Split(text, -1), func(clause string) bool {
		if reNoGear.MatchString(clause) {
			return true
		}
		return (!reCondition.MatchString(clause) || reBlanket.MatchString(clause)) &&
			(claimsDry(reAllDry, clause, allDryTails) || !lowPoPPrinted && claimsDry(reLowPoP, clause, lowPoPTails) || claimsNoRain(clause))
	})
}

// claimsNoRain 子句說沒有雨；「無雨的早晨」「沒下雨再出門」不算，「整週都是無雨的日子」算.
func claimsNoRain(clause string) bool {
	for _, loc := range reNoRain.FindAllStringIndex(clause, -1) {
		if hasAnySuffix(clause[:loc[0]], blanketWords) || !hasAnyPrefix(clause[loc[1]:], dryMomentTails) {
			return true
		}
	}
	return false
}

// claimsDry 子句說整段都放晴或降雨機率低；後面接 tails 的不算（晴雨不定、降雨機率低的時段）.
func claimsDry(re *regexp.Regexp, clause string, tails []string) bool {
	for _, loc := range re.FindAllStringIndex(clause, -1) {
		if !hasAnyPrefix(clause[loc[1]:], tails) {
			return true
		}
	}
	return false
}

// mayRain 這一天不能說沒有雨：降雨機率達門檻，或每日行上的天氣現象含「雨」.
func mayRain(d *DayForecast) bool { return isRainy(d) || strings.Contains(d.Wx, "雨") }

// popCoverage 有些日子沒有降雨機率時接在結論後面的說明（一週預報的後幾天可能沒有），讓結論不會被讀成涵蓋每一天.
func popCoverage(days []DayForecast) string {
	var missing []DayForecast
	last := -1
	for i := range days {
		if days[i].PoP == nil {
			missing = append(missing, days[i])
		} else {
			last = i
		}
	}
	switch {
	case len(missing) == 0:
		return ""
	case len(missing) == len(days)-1-last: // 缺的全在最後面
		return "（降雨機率只到" + joinWeekdays(days[last:last+1], len(days)) + "）"
	}
	return "（" + joinWeekdays(missing, len(days)) + "沒有降雨機率）"
}

// isRainy 降雨機率達今天卡提醒帶傘的門檻.
func isRainy(d *DayForecast) bool { return d.PoP != nil && *d.PoP >= rainyPoP }

// weekRainLead 「下雨:」後面由程式寫的那句：哪幾天下雨. 全部的日子都沒有降雨機率時回空字串（沒有資料就不下結論）.
func weekRainLead(days []DayForecast) string {
	known := 0
	var rainy []DayForecast
	for i := range days {
		if days[i].PoP != nil {
			known++
		}
		if isRainy(&days[i]) {
			rainy = append(rainy, days[i])
		}
	}
	switch {
	case known == 0:
		return ""
	case len(rainy) == 0:
		return lowPoPLead + popCoverage(days) + "。"
	case len(rainy) == len(days) && len(days) > 1:
		return "每天都有雨。"
	}
	return joinWeekdays(rainy, len(days)) + popCoverage(days) + "。"
}

// weekBestLead 「最適合出門:」後面由程式寫的那句：雨天以外降雨機率最低的日子（同樣低的都列）.
func weekBestLead(days []DayForecast) string {
	known := 0
	var best []DayForecast
	for i := range days {
		d := &days[i]
		if d.PoP == nil {
			continue
		}
		known++
		if isRainy(d) {
			continue
		}
		if len(best) > 0 && *d.PoP < *best[0].PoP {
			best = best[:0]
		}
		if len(best) == 0 || *d.PoP == *best[0].PoP {
			best = append(best, *d)
		}
	}
	switch {
	case known == 0:
		return ""
	case len(best) == 0:
		return "沒有特別適合的日子" + popCoverage(days) + "。"
	case len(best) == len(days) && len(days) > 1:
		return "每天都可以。"
	}
	return joinWeekdays(best, len(days)) + popCoverage(days) + "。"
}

// joinWeekdays 「週二、週四」；要求的天數超過一週時星期會重複，改寫 M/D(X).
func joinWeekdays(days []DayForecast, requested int) string {
	names := make([]string, 0, len(days))
	for i := range days {
		if requested > 7 {
			names = append(names, weekMDW(days[i].Date))
		} else {
			names = append(names, "週"+days[i].Weekday)
		}
	}
	return strings.Join(names, "、")
}
