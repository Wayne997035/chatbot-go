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
		"假如今天", "今天", "比如今天", "今天", "例如今天", "今天", "不如今天", "今天", "正如今天", "今天", "譬如今天", "今天",
		"一下週圍爐", "一下週", "一下周圍爐", "一下周", "一下週遭", "一下附近", "一下周遭", "一下附近", "一下週圍", "一下附近", "一下周圍", "一下附近",
		"下週遭", "下週", "下週圍", "下週", "下周遭", "下周", "下周圍", "下周",
		"上週遭遇", "上週", "上週遭到", "上週", "上週遭受", "上週", "上周遭遇", "上周", "上周遭到", "上周", "上周遭受", "上周",
		"上一週遭", "上一週", "上一周遭", "上一周", "下一週遭", "下一週", "下一周遭", "下一周", "上週圍爐", "上週", "上周圍爐", "上周",
		"下一週中", "下一週", "上一週中", "上一週", "下一周中", "下一周", "上一周中", "上一周",
		"本週中午", "中午", "這週中午", "中午", "整週中午", "中午", "一週中", "", "本周中午", "中午", "這周中午", "中午", "整周中午", "中午", "一周中", "",
		"週間歇", "間歇", "周間歇", "間歇", "周邊", "附近", "週邊", "附近", "周圍", "附近", "週圍", "附近", "周遭", "附近", "週遭", "附近", "如今天氣", "天氣", "如今明顯", "明顯",
		"前半小時", "", "後半小時", "", "前半夜", "夜", "後半夜", "夜", "清明", "", "黎明", "清早", "透明", "",
	)
	// rainNeutral 有「不、沒、無、免、未、毋」但不是在否定雨或傘的詞；比對前先拿掉。「可以免帶傘」的「免」是真的否定，留著.
	rainNeutral = strings.NewReplacer(
		"可以免", "免", "所以免", "免", "因為免", "免",
		"避免", "", "以免", "", "難免", "", "為免", "", "免得", "", "免不了", "", "免費", "", "不要忘", "", "不忘", "",
		"不可以不帶", "帶", "不能不帶", "帶", "不可不帶", "帶", "不管", "", "不論", "", "無論", "",
		"未來", "", "未雨綢繆", "", "不時", "", "不斷", "", "不穩", "", "不定", "",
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
	// 可能有雨時寧可多擋：同一子句裡否定詞碰到雨或傘、傘後面說不用帶或收起來、或提到放晴，整句不收.
	// 條件句與挑時段的句子也會被擋，代價只是換模型重寫或少一句；程式寫的「下雨:」那行照印.
	// 頓號不切：「不需要準備外套、雨具」要整段看.
	reClause     = regexp.MustCompile(`[，,。；;：:！!？?]`)
	reRainDenied = regexp.MustCompile(`(?:[不沒無免未毋]|何[必須需]|哪[需用]|別特別|省去).*[雨傘]|[雨傘].*多餘|(?:^|[^特])別(?:擔心|帶|撐).*[雨傘]|晴|` +
		`(?:傘|雨具).*(?:收|留在)|(?:傘|雨具|雨衣).*(?:[不免沒無毋].*[帶備攜撐需穿打]|不會用|放家|放在家|留在?家|收[起著好]|免了|省|不[到著上]|不太到|[不非]必要|不太必要|不[用必](?:了|、|$))|` +
		`雨.{0,4}(?:不會下|不會來|不太可能|可能性不|不明顯)|(?:整週|這週|本週|這幾天|每天|天天).{0,4}(?:陽光普照|好天氣|天氣.{0,5}(?:穩定|很好|良好|不錯))`)
	// reLowPoP [F1223-31] 說降雨機率低；程式自己就寫「降雨機率都不高」時，跟著講不算矛盾.
	reLowPoP = regexp.MustCompile(`雨的?(?:機率|機會|可能).*(?:低|不(?:是|會|怎麼|至於)?[很太算特別]{0,3}[高大]|沒(?:那麼|很)[高大]|不多|小|零|微|渺茫|沒有|[很極較]少|少(?:、|$))`)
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

// deniesRain 文字可能在說不會下雨、不用帶傘或放晴. lowPoPPrinted = 程式自己寫了「降雨機率都不高」.
func deniesRain(text string, lowPoPPrinted bool) bool {
	return slices.ContainsFunc(reClause.Split(rainNeutral.Replace(strings.Join(strings.Fields(text), "")), -1), func(clause string) bool {
		return reRainDenied.MatchString(clause) || !lowPoPPrinted && reLowPoP.MatchString(clause)
	})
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
