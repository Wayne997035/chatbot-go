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
// 日子與數字都由程式印，AI 就沒有機會講錯天或講錯數字. 這裡的字表只用來驗證 AI 的輸出，不用來判斷使用者想問什麼.

const weekTextMaxRunes = 60

var (
	// weekDayWords 指到某一天或某幾天的字詞（星期另外判）；不收「前天」（「目前天氣」會被誤擋）.
	weekDayWords = []string{
		"今天", "明天", "昨天", "今日", "明日", "昨日", "大後天", "今晚", "明晚", "昨晚", "今早", "明早", "今夜", "明夜", "今明", "明後", "今起", "明起",
		"隔天", "隔日", "翌日", "首日", "最後一天", "前兩天", "後兩天", "前幾天", "後幾天", "過兩天", "兩天後", "假日", "平日",
		"週末", "周末", "週初", "周初", "週中", "周中", "週間", "周間", "上半週", "下半週", "上半周", "下半周", "前半", "後半",
		"下週", "下周", "下星期", "下禮拜", "上週", "上周", "上星期", "上禮拜", "月底", "月初",
	}
	reWeekday = regexp.MustCompile(`(?:週|周|星期|禮拜)([一二三四五六日天])`)
	reNthDay  = regexp.MustCompile(`第[一二三四五六七八九十]+天`)
	// reWordNumber 中文數字加單位（七成、十八度）.
	reWordNumber = regexp.MustCompile(`[〇零一二三四五六七八九十百兩]+(?:成|度|%|％|級|分之)`)
	reDomain     = regexp.MustCompile(`[A-Za-z0-9-]\.[A-Za-z]{2,}`)
	// rainDenials rain_text 不得在有雨天時說沒有雨.
	rainDenials = []string{"不會下雨", "不下雨", "沒有雨", "沒有降雨", "無雨", "無降雨"}
	// dryMomentTails 接在否定詞後面時講的是時段或雨具（趁無雨時段、不下雨的日子、沒有雨具），不是否認下雨.
	dryMomentTails = []string{"的話", "時", "的時", "空檔", "的空檔", "的日子", "具", "傘"}
	// ifWords 接在否定詞前面時是條件句（若不下雨可安排散步），不是否認下雨.
	ifWords = []string{"若是", "如果是", "就算", "即使", "若", "如果", "要是", "假如"}
	// blanketWords 接在否定詞前面時是整段期間的斷言（整週都是無雨的日子），後面接時段詞也算否認.
	blanketWords = []string{"都", "都是", "皆", "皆是", "全是", "整週", "天天"}
	// stillAfter 這些詞後面的「後天」仍是後天（不過後天有雨）.
	stillAfter = []string{"不過", "雖然", "不然", "然而", "可以", "所以"}
	// noonWeeks 「本週中午」不是週中.
	noonWeeks = strings.NewReplacer("本週中午", "中午", "這週中午", "中午", "整週中午", "中午", "一週中", "", "本周中午", "中午", "這周中午", "中午", "整周中午", "中午", "一周中", "")
	// wholeWeekTails 「這週」「整週」後面接這些詞時，「天」「日」屬於後面的詞（這週天氣、本週日夜溫差），不是星期日.
	wholeWeekTails = []string{
		"天氣", "天天", "天空", "天色", "天晴", "天熱", "天冷", "天涼", "天乾", "天候", "日夜", "日間", "日照", "日光", "日曬", "日溫差",
	}
)

// checkWeekText 一句建議：C3 形式（去頭尾空白後非空、不超過 60 字、無控制或隱形字元、反引號、網址）、C4 沒有數字、C5 沒有點名日子.
func checkWeekText(label, text string) error {
	trimmed := strings.TrimSpace(text)
	switch {
	case trimmed == "":
		return fmt.Errorf("C3: %s is empty", label)
	case utf8.RuneCountInString(trimmed) > weekTextMaxRunes:
		return fmt.Errorf("C3: %s is longer than %d characters", label, weekTextMaxRunes)
	case strings.Contains(text, "`") || strings.ContainsFunc(text, isHiddenRune):
		return fmt.Errorf("C3: %s has a control character or backtick", label)
	case strings.Contains(strings.ToLower(text), "http") || reDomain.MatchString(text):
		return fmt.Errorf("C3: %s has a link", label)
	case strings.ContainsFunc(text, unicode.IsDigit) || reWordNumber.MatchString(text):
		return fmt.Errorf("C4: %s has a number", label)
	case namesDay(text):
		return fmt.Errorf("C5: %s names a day", label)
	}
	return nil
}

func isHiddenRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf)
}

// namesDay 文字點名了某一天：weekDayWords 任一、星期幾，或「後天」「後日」.
func namesDay(text string) bool {
	for _, w := range weekDayWords {
		if strings.Contains(noonWeeks.Replace(text), w) {
			return true
		}
	}
	return reNthDay.MatchString(text) || namesWeekday(text) || namesDayAfterTomorrow(text)
}

// namesWeekday 點名星期幾；「這週天氣」「本週日夜溫差」的「天」「日」屬於後面的詞，不算.
func namesWeekday(text string) bool {
	for _, loc := range reWeekday.FindAllStringSubmatchIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:loc[0]])
		whole := strings.ContainsRune("這本整一個", before)
		rest := text[loc[2]:]
		sunday := strings.HasPrefix(rest, "天天氣") && !strings.HasPrefix(rest, "天天氣溫")
		if whole && !sunday && hasAnyPrefix(rest, wholeWeekTails) {
			continue
		}
		return true
	}
	return false
}

// namesDayAfterTomorrow 點名「後天」「後日」；「雨後天晴」「入夜後天氣」不算.
func namesDayAfterTomorrow(text string) bool {
	rs := []rune(text)
	for i := 0; i+1 < len(rs); i++ {
		if rs[i] != '後' || rs[i+1] != '天' && rs[i+1] != '日' {
			continue
		}
		// 前一字讓「後」屬於前面的詞（雨後天晴、入夜後天氣、下班後天氣），就不是「後天」「後日」.
		if i == 0 || !strings.ContainsRune("雨午之晴過停晚夜晨落班動飯以然隨往而稍", rs[i-1]) ||
			slices.ContainsFunc(stillAfter, func(p string) bool { return strings.HasSuffix(string(rs[:i]), p) }) {
			return true
		}
	}
	return false
}

func hasAnyPrefix(s string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}

// deniesRain 文字說不會下雨；「趁無雨時段」「若不下雨」這種只講某個時段或條件的不算.
func deniesRain(text string) bool {
	for _, w := range rainDenials {
		for rest := text; ; {
			before, after, found := strings.Cut(rest, w)
			if !found {
				break
			}
			conditional := slices.ContainsFunc(ifWords, func(p string) bool { return strings.HasSuffix(before, p) })
			blanket := slices.ContainsFunc(blanketWords, func(p string) bool { return strings.HasSuffix(before, p) })
			if !conditional && (blanket || !hasAnyPrefix(after, dryMomentTails)) {
				return true
			}
			rest = after
		}
	}
	return false
}

// mayRain 這一天不能說沒有雨：降雨機率達門檻，或沒有降雨機率而天氣現象含「雨」.
func mayRain(d *DayForecast) bool {
	return isRainy(d) || d.PoP == nil && strings.Contains(d.Wx, "雨")
}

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
		return "降雨機率都不高" + popCoverage(days) + "。"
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
