package fitness

import (
	"chatbot-go/internal/nutrition"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DayStatus [F1203-33] ParseDay 的判定結果.
type DayStatus int

// DayStatus 的取值.
const (
	DayNone        DayStatus = iota // 沒有任何日期字
	DayOK                           // 只有同一個日期（offset 為 0、-1 或 -2）
	DayFuture                       // 只有未來日（明天/後天...），不記錄
	DayConflict                     // 一句出現兩個不同日期
	DayUnsupported                  // 大前天等超出前天的日期 [F1214-15] ParseDayAt 改指「說得出日期但早於 14 天前」
	DayVague                        // [F1214-15] 沒說清楚是哪一天（上週、前幾天、單獨星期字），ParseDayAt 才會回；要反問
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

// dayMaskWords 含日期字但不是日期的常見複合詞（「目前日常」「提前日」含「前日」），比對前先遮蔽.
var dayMaskWords = []string{"目前", "提前", "7-11", "7-ELEVEN", "7-eleven"} // [F1214-42] 店名「7-11」不是亂打的日期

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

// ParseDay [F1203-33] 以現在的時鐘判斷一句話的日期；[F1214-20] 只是 ParseDayAt(text, time.Now()) 的薄包裝.
// 有時鐘可注入的呼叫端（webhook）一律用 ParseDayAt(text, h.dailyNow())，不在這裡看真實時間.
func ParseDay(text string) (offset int, status DayStatus) {
	return ParseDayAt(text, time.Now())
}

// DayWindow [F1214-15] 可補記的最遠天數（今天往前 14 天，含 -14）；ParseDayAt / ExplicitDaysAt / DayCandidatesAt 共用這一個常數.
const DayWindow = 14

// dayMark 已被認成日期的片段在掃描時換成這個占位字（不同於 dayMaskPlaceholder，DateOnlyAt 靠它判斷整句只有日期）.
const dayMark = "◆"

// daySaturdayCh [F1214-55] 「六」：週六日（六 + 日）的判斷用.
const daySaturdayCh = "六"

const (
	dayWeekWord  = `(?:週|周|星期|禮拜)`
	dayWeekdayCh = `([一二三四五六日天])`
	dayZhMonth   = `十[一二]?|[一二三四五六七八九]`
	dayZhDay     = `[二三]?十[一二三四五六七八九]?|[一二三四五六七八九]`
)

// yearWordPrefix [F1214-37][F1214-61] 月日前面可選的「去年 / 前年」（第 1 組）或四位數年份 + 「年」（第 2 組），後面可有「的」：月日 pass 一起吃掉，不再當今年的那天.
const yearWordPrefix = `(?:(?:(去年|前年)|((?:19|20)\d{2})\s*年)\s*的?\s*)?`

// nextPeriodHeadWords [F1214-15] 「下週」「下個星期」「下個月」；比舊的 nextPeriodWords 多認「個」.
const nextPeriodHeadWords = `下{1,2}(?:個月|個?(?:週|周|星期|禮拜))`

// nextPeriodHead 句首的「下週…」（含「下個星期三」）：整句是未來的事.
var nextPeriodHead = regexp.MustCompile(`^\s*(?:我們?)?` + nextPeriodHeadWords)

// nextPeriodTail 整句以「下週…」收尾；只在句子沒有任何今天/過去日期時才算未來（「今天跑步，比賽在下週三。」記今天）.
var nextPeriodTail = regexp.MustCompile(nextPeriodHeadWords + `(?:六日|[一二三四五六日天末])?[\s\p{P}]*$`) // [F1214-55] ⑦ 「下週六日」同「下週六」是未來

var (
	reYMDSlash   = regexp.MustCompile(`(\d{4})/(\d{1,2})/(\d{1,2})`)
	reYMDCn      = regexp.MustCompile(`(\d{4})\s*年\s*(\d{1,2})\s*月\s*(\d{1,2})\s*[日號号]?`)
	reMonthDayCn = regexp.MustCompile(yearWordPrefix + `(\d{1,2}|` + dayZhMonth + `)月(\d{1,2}|` + dayZhDay + `)[日號号]?`)
	// [F1214-42] 亂打的日期寫法（決策 fa042dd5）：不換算日期，只標記要反問.
	reBadISO = regexp.MustCompile(`(\d{4})[-.](\d{1,2})[-.](\d{1,2})`)
	reBadMDY = regexp.MustCompile(`(\d{1,2})[/／](\d{1,2})[/／](\d{4})`)
	// [F1214-60] 12-10-2026 / 12.10.2026 與 12/10/26：同樣亂打，反問並附提示.
	reBadMDYDash  = regexp.MustCompile(`(\d{1,2})[-.](\d{1,2})[-.](\d{4})`)
	reBadMDYShort = regexp.MustCompile(`(\d{1,2})[/／](\d{1,2})[/／](\d{2})`)
	reBadMD       = regexp.MustCompile(`(\d{1,2})[-.](\d{1,2})`)
	reSlashDate   = regexp.MustCompile(yearWordPrefix + `(\d{1,2})[/／](\d{1,2})`) // [F1214-35] 全形「／」當「/」
	// [F1214-32][F1214-35] N 整串讀（阿拉伯或中文，含百千零）；「天」「日」同義.
	// [F1214-51] 結尾可帶「多 / 半」與「以 / 之」：三天以前、三天多前.
	reDaysAgo = regexp.MustCompile(`(\d+|[零一二兩三四五六七八九十百千]+)\s*[天日]\s*(多|半)?\s*[以之]?前`)
	// [F1214-31] N 週前 / N 個月前 / N 年前：N 與 N天前 同一套讀法（readCount）；n ≥ 3 週、任何月與年都超過 14 天.
	reWeeksAgo    = regexp.MustCompile(`(\d+|[零一二兩三四五六七八九十百千]+)\s*個?` + dayWeekWord + `\s*(多|半)?\s*[以之]?前`) // [F1214-51]
	reMonthsAgo   = regexp.MustCompile(`(\d+|[零一二兩三四五六七八九十百千半]+)\s*個?\s*(多|半)?\s*月\s*(多|半)?\s*[以之]?前`)      // [F1214-51]
	reYearsAgo    = regexp.MustCompile(`半年前|(\d+|[零一二兩三四五六七八九十百千]+)\s*年\s*(多|半)?\s*[以之]?前|大?前年|去年`)         // [F1214-51]
	reResidualYr  = regexp.MustCompile(`(?:^|\D)(?:19|20)\d{2}\s*年`)
	rePrevPrevDay = regexp.MustCompile(`上上個?` + dayWeekWord + dayWeekdayCh)
	rePrevPrevEnd = regexp.MustCompile(`上上個?` + dayWeekWord + `末`)
	rePrevPrev    = regexp.MustCompile(`上上個?` + dayWeekWord)
	reLastDay     = regexp.MustCompile(`上個?` + dayWeekWord + dayWeekdayCh)
	reLastEnd     = regexp.MustCompile(`上個?` + dayWeekWord + `末`)
	reLast        = regexp.MustCompile(`上個?` + dayWeekWord)
	reThisDay     = regexp.MustCompile(`[這这本]個?` + dayWeekWord + dayWeekdayCh)
	reThisEnd     = regexp.MustCompile(`[這这本]個?[週周]末`)
	reLastMonth   = regexp.MustCompile(`上個?月`)
	// [F1214-43] 月份詞 + N 號：上個月 / 這個月 / 下個月；「上個月底」說不清楚.
	reMonthWordDay = regexp.MustCompile(`(上[個个]?月|[這这][個个]?月|本月|下[個个]?月)\s*的?\s*(\d{1,2}|` + dayZhDay + `)\s*[號号日]`)
	reLastMonthEnd = regexp.MustCompile(`上[個个]?月底`)
	// [F1214-52] 「上上個月N號」：兩個月前，一律太舊；放在 reMonthWordDay 前先吃掉，免得被當成「上個月N號」.
	rePrevPrevMonthDay = regexp.MustCompile(`上上[個个]?月\s*的?\s*(\d{1,2}|` + dayZhDay + `)\s*[號号日]`)
	// [F1214-44] 單獨的「N號 / N日」.
	reBareDayNumber = regexp.MustCompile(`(\d{1,2}|` + dayZhDay + `)\s*[號号日]`)
	// [F1214-53] 「日」同「天」（幾日前、前幾日、前些日子）；「前日」是前天，不收.
	reVagueWords = regexp.MustCompile(`前幾天|前几天|前些天|前陣子|前阵子|前兩天|前两天|這幾天|这几天|十幾天前|十几天前|幾天前|几天前|幾日前|几日前|十幾日前|十几日前|前幾日|前几日|前些日子|前些日`)
	// [F1214-35] 「前三天」「前3日」：說不清楚是哪一天，反問.
	reFrontDays = regexp.MustCompile(`前\s*(?:\d+|[一二兩三四五六七八九十]+)\s*[天日]`)
	// [F1214-36] 「之前」「以前」不是日期，免得「之前晚餐」被拆出「前晚」.
	reBeforeWord = regexp.MustCompile(`[之以]前`)
	// [F1214-54] 總則：各 pass 之後殘留的日期線索。RC1「數量 + 時間單位 + (以前 / 之前 / 前)」，數量字不含 0 / 零（0天前 照舊不當日期）；RC2「前幾 / 前些 + 時間單位」.
	reResidualClueCount = regexp.MustCompile(`(?:[1-9]|[一二兩三四五六七八九十百千幾几多半來来])\s*個?\s*(?:天|日|週|周|星期|禮拜|月|年)\s*(?:多|半)?\s*[以之]?前`)
	reResidualClueFront = regexp.MustCompile(`前\s*(?:幾|几|些)\s*個?\s*(?:天|日|週|周|星期|禮拜|月|年|陣子|阵子|日子)`)
	reBareDay           = regexp.MustCompile(dayWeekWord + dayWeekdayCh)
	reBareEnd           = regexp.MustCompile(`[週周]末`)
)

// slashUnits 「M/D」後面接這些字時是分數或比值（1/2 碗、10/3 組），不是日期.
const slashUnits = "公斤公里公尺公分公克克碗杯份個顆片塊匙瓶包盒條組下次秒分鐘小時圈趟"

// slashFractionUnits [F1214-34] 食物份量量詞：只在「真分數且分母個位數」（1/2根、3/4盤）時算份量，不算日期.
// 這些字都可能緊接在日期後成詞（12/10串燒、12/10盤點），所以不併進 slashUnits；打 把 對 道 口 段 節 球 張 本 支 客 升 只 尾 鍋 籃 等字 NEVER 收.
const slashFractionUnits = "根隻袋盤罐串粒碟磅勺杓捲卷坨盅壺桶箱"

// dayScan [F1214-15] 一次掃描的結果；ParseDayAt / ExplicitDaysAt / DayCandidatesAt / DateOnlyAt 共用，日期判斷只有這一個來源.
type dayScan struct {
	dates     []int  // 每個明確日期（含今天/昨天詞）的 offset，可小於 -14；順序 = 掃描順序
	future    bool   // 有未來日（明天/後天/這週三…）
	vague     bool   // 有沒說清楚的寫法
	weakOld   bool   // 「上個月」：只在沒有其他日期時才算太舊
	lastWeek  bool   // 上週（無星期）
	lastWkend bool   // 上週末
	prevWeek  bool   // 上上週（無星期）
	prevWkend bool   // 上上週末
	unclear   bool   // [F1214-54] 殘留認不出的日期線索（十來天前、前些週）：連同一個已認出的日期也要反問
	badFormat bool   // [F1214-42] 亂打的日期寫法（M-D、M.D、YYYY-MM-DD、M/D/YYYY）：不記、反問
	weekdays  []int  // 單獨星期字（週一 = 0 … 週日 = 6）
	bareWkend bool   // 單獨週末
	thisWkend bool   // 週六日當天問「這週末」
	residual  string // 日期片段換成 dayMark 後的文字
}

func civilDay(t time.Time) time.Time {
	n := t.In(nutrition.Taipei)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

func dayDiff(d, today time.Time) int { return int(d.Sub(today).Hours() / 24) }

// weekdayIdx 週一 = 0 … 週日 = 6（週一為一週之始，同 assistant/lookup.go）.
func weekdayIdx(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }

func weekdayFromCh(s string) int {
	switch s {
	case "一":
		return 0
	case "二":
		return 1
	case "三":
		return 2
	case "四":
		return 3
	case "五":
		return 4
	case "六":
		return 5
	default: // 日、天
		return 6
	}
}

// zhNumber 解析 1-99 的阿拉伯或中文數字（十、十二、二十一、兩）；認不得回 -1.
func zhNumber(s string) int {
	digit := map[rune]int{'一': 1, '二': 2, '兩': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	if n, ok := asciiNumber(s); ok {
		return n
	}
	rs := []rune(s)
	for i, r := range rs {
		if r == '十' {
			return zhTens(rs, i, digit)
		}
	}
	if len(rs) == 1 {
		if v, ok := digit[rs[0]]; ok {
			return v
		}
	}
	return -1
}

// countKind readCount 的讀法分類.
type countKind int

const (
	countValue   countKind = iota // 讀得出數量
	countZero                     // 整串是 0 / 零：照舊不當日期
	countUnknown                  // 認不得的中文數字（兩三、三四）：說不清楚
)

// countCap [F1214-32] 數量上限：超過或溢位一律當這個值（遠大於 DayWindow，一定「太舊」），避免溢位.
const countCap = 9999

// readCount [F1214-32] 「N天前 / N週前 / N個月前 / N年前」的 N 整串讀：阿拉伯數字 strconv.Atoi，中文先 zhNumber；
// 認不得而含「百 千 零」→ countCap（太舊）；其餘認不得 → countUnknown；整串是 0 / 零 → countZero.
func readCount(s string) (int, countKind) {
	if strings.Trim(s, "零") == "" {
		return 0, countZero
	}
	if s[0] >= '0' && s[0] <= '9' {
		n, err := strconv.Atoi(s)
		switch {
		case err != nil || n > countCap:
			return countCap, countValue
		case n == 0:
			return 0, countZero
		}
		return n, countValue
	}
	if n := zhNumber(s); n > 0 {
		return n, countValue
	}
	if strings.ContainsAny(s, "百千零") {
		return countCap, countValue
	}
	return 0, countUnknown
}

// asciiNumber 整串都是阿拉伯數字（且非空）時回傳它的值.
func asciiNumber(s string) (int, bool) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, s != ""
}

// zhTens 解析以第 i 個字（十）為中心的 10-99：十、十二、二十、二十一；認不得回 -1.
func zhTens(rs []rune, i int, digit map[rune]int) int {
	tens, ones := 1, 0
	if i > 0 {
		t, ok := digit[rs[0]]
		if !ok || i != 1 {
			return -1
		}
		tens = t
	}
	if i+1 < len(rs) {
		o, ok := digit[rs[i+1]]
		if !ok || i+2 != len(rs) {
			return -1
		}
		ones = o
	}
	return tens*10 + ones
}

func replaceDayPass(work string, re *regexp.Regexp, consume func(m []int) bool) string {
	ms := re.FindAllStringSubmatchIndex(work, -1)
	if len(ms) == 0 {
		return work
	}
	var b strings.Builder
	last := 0
	for _, m := range ms {
		b.WriteString(work[last:m[0]])
		if consume(m) {
			b.WriteString(dayMark)
		} else {
			b.WriteString(work[m[0]:m[1]])
		}
		last = m[1]
	}
	b.WriteString(work[last:])
	return b.String()
}

func runeBefore(s string, i int) rune {
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	if r == utf8.RuneError {
		return 0
	}
	return r
}

func runeAt(s string, i int) rune {
	if i >= len(s) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return r
}

// precededByWeekModifier 單獨星期字前面是「上下這本每」（含中間夾「個」）時不是單獨的星期字.
func precededByWeekModifier(s string, i int) bool {
	r := runeBefore(s, i)
	if r == '個' {
		r = runeBefore(s, i-len("個"))
	}
	return strings.ContainsRune("上下這这本每", r)
}

// frequencyFollows [F1214-33] 頻率說法（一週三次、一週三天、一月三次）不是日期.
// weekday 為真（單獨星期字）：前面（跳過「個」）是數量字，而且後面（可隔空白）是「次 天 趟 遍」—— 兩個都成立才算，
// 「週三天氣好」（前面沒有數量字）、「週三回診」（後面不是頻率字）照舊是單獨星期字.
// weekday 為假（月日 pass）：沒吃到「日 號 号」而且後面緊接「次 趟 遍 回」；吃到「日 / 號」的照舊是日期.
func frequencyFollows(work string, m []int, weekday bool) bool {
	if !weekday {
		if last := runeBefore(work, m[1]); strings.ContainsRune("日號号", last) {
			return false
		}
		return strings.ContainsRune("次趟遍回", runeAt(work, m[1]))
	}
	before := runeBefore(work, m[0])
	if before == '個' {
		before = runeBefore(work, m[0]-len("個"))
	}
	next, _ := utf8.DecodeRuneInString(strings.TrimLeftFunc(work[m[1]:], unicode.IsSpace))
	return strings.ContainsRune("一兩二三四五六七八九幾0123456789", before) && strings.ContainsRune("次天趟遍", next)
}

// fractionUnitFollows [F1214-34] 後面（可隔空白）第一個字是 slashFractionUnits 的字.
func fractionUnitFollows(work string, end int) bool {
	rest := strings.TrimLeftFunc(work[end:], unicode.IsSpace)
	r, _ := utf8.DecodeRuneInString(rest)
	if r == utf8.RuneError || !strings.ContainsRune(slashFractionUnits, r) {
		return false
	}
	for _, w := range slashFractionNotUnitWords { // [F1214-50] 「3/4盤點」的「盤」是詞的一部分，不是份量
		if !strings.HasPrefix(rest, w) {
			continue
		}
		if (w == "盤點" || w == "盤点") && strings.HasPrefix(rest[len(w):], "心") { // 「盤點心」是一盤點心，仍算份量
			continue
		}
		return false
	}
	return true
}

// slashFractionNotUnitWords [F1214-50] 量詞字開頭、但整個是別的詞的寫法：「3/4盤點」「1/2根據」不算份量，照 M/D 日期判.
// 列舉之外（「1/2根本」）照舊算份量.
var slashFractionNotUnitWords = []string{"盤點", "盤点", "根據", "根据"}

// slashUnitFollows M/D 後面（可隔空白）是單位字，或緊接數字或 /.
func slashUnitFollows(work string, end int) bool {
	next := runeAt(work, end)
	if (next >= '0' && next <= '9') || next == '/' || next == '／' { // [F1214-35]
		return true
	}
	rest := strings.TrimLeftFunc(work[end:], unicode.IsSpace)
	r, size := utf8.DecodeRuneInString(rest)
	if r == utf8.RuneError || !strings.ContainsRune(slashUnits, r) {
		return false
	}
	if r == '下' { // 「12/10 下午跑步」「12/10 下班後」不是單位
		after, _ := utf8.DecodeRuneInString(rest[size:])
		return !strings.ContainsRune("午班週周星禮個", after)
	}
	return true
}

// oldCount [F1214-31] 「N 個月前」「N 年前」的 N：0 / 零照舊不消耗；認不得 → 說不清楚；其餘一律超過 14 天（weakOld）.
// half 是這個單位的「半」字（月前認「半個月前」），出現就是 weakOld.
func (s *dayScan) oldCount(str, half string) bool {
	if half != "" && str == half {
		s.weakOld = true
		return true
	}
	switch _, kind := readCount(str); kind {
	case countZero:
		return false
	case countUnknown:
		s.vague = true
	default:
		s.weakOld = true
	}
	return true
}

func (s *dayScan) addOffset(off int) {
	if off > 0 {
		s.future = true
		return
	}
	s.dates = append(s.dates, off)
}

// addCivil 把日曆日換成 offset；日期不存在 → 沒說清楚.
func (s *dayScan) addCivil(today time.Time, y, mo, d int) {
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if int(t.Month()) != mo || t.Day() != d {
		s.vague = true
		return
	}
	s.addOffset(dayDiff(t, today))
}

// addMonthDayWithYearWord [F1214-37] 月日前面有「去年 / 前年」（m[2] ≥ 0）→ 用去年 / 前年那天（超過 14 天由 decide 回固定句）；沒有 → 照 addMonthDay.
func (s *dayScan) addMonthDayWithYearWord(today time.Time, work string, m []int, mo, d int) {
	if m[4] >= 0 { // [F1214-61] 數字年份（2025年12/10）：換算那一年那天
		y, _ := asciiNumber(work[m[4]:m[5]])
		s.addCivil(today, y, mo, d)
		return
	}
	if m[2] < 0 {
		s.addMonthDay(today, mo, d)
		return
	}
	back := 1
	if work[m[2]:m[3]] == "前年" {
		back = 2
	}
	s.addCivil(today, today.Year()-back, mo, d)
}

// addMonthDay 缺年份：取不晚於今天的最近一次.
func (s *dayScan) addMonthDay(today time.Time, mo, d int) {
	for y := today.Year(); y >= today.Year()-4; y-- {
		t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		if int(t.Month()) == mo && t.Day() == d && !t.After(today) {
			s.dates = append(s.dates, dayDiff(t, today))
			return
		}
	}
	s.vague = true
}

// scanDays 掃出一句話裡所有跟日期有關的寫法.
func scanDays(text string, now time.Time) dayScan {
	var s dayScan
	today := civilDay(now)
	work := maskDayCompounds(text)
	work = s.scanBigDayWords(work)
	work = s.scanCalendarDates(work, today)
	work = s.scanMonthWordDays(work, today)
	work = s.scanBareDayNumbers(work)
	work = s.scanRelativeDays(work, today)
	work = s.scanVaguePhrases(work)
	work = s.scanDayWords(work)
	work = s.scanVagueDays(work)
	if reResidualYr.MatchString(work) { // [F1214-31] 「2026年12月的某天」：只認「年」，說不清楚
		s.vague = true
	}
	s.residual = work
	return s
}

// scanBigDayWords 「大前天」「大後天」先處理，免得被「前天」「後天」吃掉.
func (s *dayScan) scanBigDayWords(work string) string {
	// 日期字：「大前天」「大後天」先處理，免得被「前天」「後天」吃掉.
	for _, w := range []string{"大前天", "大後天"} {
		if n := strings.Count(work, w); n > 0 {
			if w == "大前天" {
				s.dates = append(s.dates, -3)
			} else {
				s.future = true
			}
			work = strings.ReplaceAll(work, w, dayMark)
		}
	}
	return work
}

// scanCalendarDates 年月日、月日、M/D 這幾種明確日曆寫法，依序比對.
func (s *dayScan) scanCalendarDates(work string, today time.Time) string {
	for _, re := range []*regexp.Regexp{reYMDSlash, reYMDCn} {
		work = replaceDayPass(work, re, func(m []int) bool {
			s.addCivil(today, zhNumber(work[m[2]:m[3]]), zhNumber(work[m[4]:m[5]]), zhNumber(work[m[6]:m[7]]))
			return true
		})
	}
	work = s.scanBadFormatDates(work)
	work = s.scanMonthDayCn(work, today)
	return s.scanSlashDates(work, today)
}

// scanMonthDayCn 「12月10日」「十二月十日」.
func (s *dayScan) scanMonthDayCn(work string, today time.Time) string {
	return replaceDayPass(work, reMonthDayCn, func(m []int) bool {
		if c := runeAt(work, m[1]); c >= '0' && c <= '9' {
			return false
		}
		if frequencyFollows(work, m, false) {
			return false
		}
		mo, d := zhNumber(work[m[6]:m[7]]), zhNumber(work[m[8]:m[9]]) // [F1214-61] 年份前綴多一組，月日組號後移
		if mo < 0 || d < 0 {
			return false
		}
		s.addMonthDayWithYearWord(today, work, m, mo, d)
		return true
	})
}

// scanSlashDates 「12/10」「12／10」.
func (s *dayScan) scanSlashDates(work string, today time.Time) string {
	return replaceDayPass(work, reSlashDate, func(m []int) bool {
		if p := runeBefore(work, m[0]); (p >= '0' && p <= '9') || p == '.' || p == '/' || p == '／' {
			return false
		}
		if slashUnitFollows(work, m[1]) {
			return false
		}
		mo, d := zhNumber(work[m[6]:m[7]]), zhNumber(work[m[8]:m[9]]) // [F1214-61]
		if mo < d && d <= 9 && fractionUnitFollows(work, m[1]) {      // [F1214-34] 1/2根、3/4盤：份量不是日期
			return false
		}
		s.addMonthDayWithYearWord(today, work, m, mo, d)
		return true
	})
}

// badFormatEdge [F1214-42] 亂打寫法的前後一字：前一字是 prev 裡的字（或後一字是 next 裡的字）或數字時，它是更長字串的一部分，不算日期.
func badFormatEdge(work string, m []int, prev, next string) bool {
	p, n := runeBefore(work, m[0]), runeAt(work, m[1])
	return (p >= '0' && p <= '9') || strings.ContainsRune(prev, p) || (n >= '0' && n <= '9') || strings.ContainsRune(next, n)
}

// badFormatUnitFollows [F1214-42] 「M-D」後面是單位（slashUnitFollows，含「下午」「下班」特例）、ASCII 字母、% 或這些字時是比值 / 範圍，不是日期.
func badFormatUnitFollows(work string, end int) bool {
	if slashUnitFollows(work, end) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(strings.TrimLeftFunc(work[end:], unicode.IsSpace))
	return (r < utf8.RuneSelf && unicode.IsLetter(r)) || strings.ContainsRune("%％點時人天次組步圈趟秒分公克斤卡贏輸勝敗週周月年輪", r)
}

// scanBadFormatDates [F1214-42] YYYY-MM-DD / YYYY.MM.DD、M/D/YYYY、M-D / M.D 三種亂打寫法：消耗成 dayMark、設 vague 與 badFormat，NEVER 換算日期.
func (s *dayScan) scanBadFormatDates(work string) string {
	for _, p := range []struct {
		re        *regexp.Regexp
		mo, d     int // 月、日的 submatch 組號
		md        bool
		prev, nxt string
	}{
		{reBadISO, 2, 3, false, "", ""},
		{reBadMDY, 1, 2, false, "", ""},
		{reBadMDYDash, 1, 2, false, "", ""},  // [F1214-60]
		{reBadMDYShort, 1, 2, false, "", ""}, // [F1214-60] 後一字是數字時 badFormatEdge 不算
		{reBadMD, 1, 2, true, ".-/／:：", ".-/／:："},
	} {
		work = replaceDayPass(work, p.re, func(m []int) bool {
			mo, okMo := asciiNumber(work[m[2*p.mo]:m[2*p.mo+1]])
			d, okD := asciiNumber(work[m[2*p.d]:m[2*p.d+1]])
			if !okMo || !okD || mo < 1 || mo > 12 || d < 1 || d > 31 || badFormatEdge(work, m, p.prev, p.nxt) {
				return false
			}
			if p.md && badFormatUnitFollows(work, m[1]) {
				return false
			}
			s.vague, s.badFormat = true, true
			return true
		})
	}
	return work
}

// scanMonthWordDays [F1214-43] 「上個月30號」「這個月10號」「下個月10號」：有月份詞就換算那天（上個月 1 月往前跨年）；
// 下個月是未來（不記）；那個月沒有這天、「上個月底」→ 說不清楚.
func (s *dayScan) scanMonthWordDays(work string, today time.Time) string {
	work = replaceDayPass(work, rePrevPrevMonthDay, func([]int) bool { s.weakOld = true; return true }) // [F1214-52]
	work = replaceDayPass(work, reMonthWordDay, func(m []int) bool {
		d := zhNumber(work[m[4]:m[5]])
		first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
		switch word := work[m[2]:m[3]]; {
		case strings.HasPrefix(word, "下"):
			s.future = true
		case strings.HasPrefix(word, "上"):
			first = first.AddDate(0, -1, 0)
			s.addCivil(today, first.Year(), int(first.Month()), d)
		default:
			s.addCivil(today, first.Year(), int(first.Month()), d)
		}
		return true
	})
	return replaceDayPass(work, reLastMonthEnd, func([]int) bool { s.vague = true; return true })
}

// scanBareDayNumbers [F1214-44] 單獨「10號」「十日」：不猜是哪個月，反問並提示日期寫法（設 badFormat）.
// 前一字是數字、「月」、「第」（序號）或「前」（「前3日」交給 reFrontDays）、後面是「前 後 后 內 内」（「3日前」交給 reDaysAgo）、號碼不在 1-31（「38號鞋」）都不算.
func (s *dayScan) scanBareDayNumbers(work string) string {
	return replaceDayPass(work, reBareDayNumber, func(m []int) bool {
		if p := runeBefore(work, m[0]); (p >= '0' && p <= '9') || p == '月' || p == '前' || p == '第' { // 「第5號」是序號
			return false
		}
		if strings.ContainsRune("前後后內内", runeAt(work, m[1])) {
			return false
		}
		if roadSuffixFollows(work[m[1]:]) { // [F1214-49] 「10號公路」「5號出口」是路名，不是日期
			return false
		}
		if bareNumberNotDay(work, m) {
			return false
		}
		if d := zhNumber(work[m[2]:m[3]]); d < 1 || d > 31 {
			return false
		}
		s.vague, s.badFormat = true, true
		return true
	})
}

// reMealCount [F1214-55] 「日」後面的「數字 + 餐 / 次 / 趟 / 回 / 遍」：一日三餐、一日兩次.
var reMealCount = regexp.MustCompile(`^\s*(?:\d+|[零一二兩三四五六七八九十]+)(?:餐|次|趟|回|遍)`)

// bareNumberNotDay [F1214-55] 單獨 N號 / N日 其實不是日期：①「號」後接「餐」（1號餐）；②「日」後接數字 + 餐 / 次 / 趟 / 回 / 遍（一日三餐）；
// ③前面是「連續 / 每」；④「六日」且前面是「週 / 周 / 星期 / 禮拜」（週六日，由星期 pass 處理）.
// 其他「週 + 數字 + 日」（這週三日）NEVER 放行，照舊反問.
func bareNumberNotDay(work string, m []int) bool {
	unit, rest := work[m[1]-len("日"):m[1]], work[m[1]:]
	if (unit == "號" || unit == "号") && strings.HasPrefix(strings.TrimLeftFunc(rest, unicode.IsSpace), "餐") {
		return true
	}
	if unit == "日" && reMealCount.MatchString(rest) {
		return true
	}
	if strings.ContainsRune("續续每", runeBefore(work, m[0])) {
		return true
	}
	pre := work[:m[0]]
	if work[m[2]:m[3]] != daySaturdayCh {
		return false
	}
	for _, w := range []string{"週", "周", "星期", "禮拜"} {
		if strings.HasSuffix(pre, w) {
			return true
		}
	}
	return false
}

// bareDayNumberNotDaySuffixes [F1214-49] 單獨 N號 後面（可隔空白）接這些字 = 路名 / 路線 / 出口號碼，不當日期、不反問.
// 列舉之外的寫法（「3號門」）照舊；「線 / 线」後面緊接「上」（線上 = 網路上）不算後綴.
var bareDayNumberNotDaySuffixes = []string{"公路", "線", "线", "出口"}

// roadSuffixFollows [F1214-49] rest（N號 之後的字串）是否以 bareDayNumberNotDaySuffixes 任一開頭.
func roadSuffixFollows(rest string) bool {
	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	for _, suf := range bareDayNumberNotDaySuffixes {
		if !strings.HasPrefix(rest, suf) {
			continue
		}
		if (suf == "線" || suf == "线") && strings.HasPrefix(rest[len(suf):], "上") {
			continue
		}
		return true
	}
	return false
}

// saturdaySundayFollows [F1214-55] 命中的星期字（第 1 組）是「六」而且命中段後面緊接「日」：「週六日」= 週六加週日.
func saturdaySundayFollows(work string, m []int) bool {
	return work[m[2]:m[3]] == daySaturdayCh && strings.HasPrefix(work[m[1]:], "日")
}

// timesFollows [F1214-57] end 之後（可隔空白）第一個字是「次 趟 遍」：前面命中的星期字其實是次數.
// 不重用 frequencyFollows：它要求前面是數量字，「這週三次」前面是「這」.「天」「回」不算（這週三天氣好、上週三回台北）.
func timesFollows(work string, end int) bool {
	r, _ := utf8.DecodeRuneInString(strings.TrimLeftFunc(work[end:], unicode.IsSpace))
	return strings.ContainsRune("次趟遍", r)
}

// decimalPointBefore [F1214-56] i 之前一字是小數點（. 點 点）：命中的 N 只是小數的小數部分.
func decimalPointBefore(work string, i int) bool {
	return strings.ContainsRune(".點点", runeBefore(work, i))
}

// scanRelativeDays 「N 天前」「N 週前」「上週三」「這週三」「這週末」等相對今天的寫法.
func (s *dayScan) scanRelativeDays(work string, today time.Time) string {
	todayIdx := weekdayIdx(today)
	work = replaceDayPass(work, reDaysAgo, func(m []int) bool {
		if decimalPointBefore(work, m[0]) { // [F1214-56] 「3.5天前」「三點五天前」不讀成 5 天前：說不清楚
			s.vague = true
			return true
		}
		n, kind := readCount(work[m[2]:m[3]])
		switch kind {
		case countZero:
			return false
		case countUnknown: // [F1214-36] 兩三、三四、七八：說不清楚，消耗掉免得剩下「前晚」被當前天.
			s.vague = true
			return true
		}
		if m[4] >= 0 { // [F1214-51] 「三天多前」「三天半前」：差半天以上，說不清楚是哪一天
			s.vague = true
			return true
		}
		s.dates = append(s.dates, -n)
		return true
	})
	work = replaceDayPass(work, reWeeksAgo, func(m []int) bool {
		if p := runeBefore(work, m[0]); p >= '0' && p <= '9' {
			return false
		}
		if decimalPointBefore(work, m[0]) { // [F1214-56] 「1.5週前」
			s.vague = true
			return true
		}
		n, kind := readCount(work[m[2]:m[3]])
		switch {
		case kind == countZero:
			return false
		case kind == countUnknown, m[4] >= 0: // [F1214-51] 「兩週半前」帶多 / 半：說不清楚
			s.vague = true
		case n <= 2:
			s.dates = append(s.dates, -7*n)
		default: // 三週前起超過 14 天
			s.weakOld = true
		}
		return true
	})
	work = replaceDayPass(work, reMonthsAgo, func(m []int) bool {
		return s.oldCount(work[m[2]:m[3]], "半")
	})
	work = replaceDayPass(work, reYearsAgo, func(m []int) bool {
		if m[2] < 0 { // 半年前、前年、去年
			s.weakOld = true
			return true
		}
		return s.oldCount(work[m[2]:m[3]], "")
	})
	return s.scanWeekPhrases(work, todayIdx)
}

// scanWeekPhrases 「上週三」「上上週」「這週三」「這週末」等相對本週的星期寫法.
func (s *dayScan) scanWeekPhrases(work string, todayIdx int) string {
	weekDay := func(weeksBack int) func(m []int) bool {
		return func(m []int) bool {
			if timesFollows(work, m[1]) { // [F1214-57] 「上週三次」是頻率
				return false
			}
			if saturdaySundayFollows(work, m) { // [F1214-55] ⑤ 「上週六日」是整個週末，不是週六一天
				s.vague = true
				if weeksBack == 1 {
					s.lastWkend = true
				} else {
					s.prevWkend = true
				}
				return true
			}
			monday := -todayIdx - 7*weeksBack
			s.dates = append(s.dates, monday+weekdayFromCh(work[m[2]:m[3]]))
			return true
		}
	}
	work = replaceDayPass(work, rePrevPrevDay, weekDay(2))
	work = replaceDayPass(work, rePrevPrevEnd, func([]int) bool { s.vague, s.prevWkend = true, true; return true })
	work = replaceDayPass(work, rePrevPrev, func([]int) bool { s.vague, s.prevWeek = true, true; return true })
	work = replaceDayPass(work, reLastDay, weekDay(1))
	work = replaceDayPass(work, reLastEnd, func([]int) bool { s.vague, s.lastWkend = true, true; return true })
	work = replaceDayPass(work, reLast, func([]int) bool { s.vague, s.lastWeek = true, true; return true })
	work = replaceDayPass(work, reThisDay, func(m []int) bool {
		if timesFollows(work, m[1]) { // [F1214-57] 「這週三次」是頻率，不是這週三
			return false
		}
		if saturdaySundayFollows(work, m) { // [F1214-55] ⑤ 「這週六日」照「這週末」處理
			s.thisWeekend(todayIdx)
			return true
		}
		s.addOffset(weekdayFromCh(work[m[2]:m[3]]) - todayIdx)
		return true
	})
	return replaceDayPass(work, reThisEnd, func([]int) bool { s.thisWeekend(todayIdx); return true })
}

// thisWeekend 「這週末」：週一到週五說是未來（不記），週六日當天說說不清楚（要反問）.
func (s *dayScan) thisWeekend(todayIdx int) {
	if todayIdx <= 4 { // 本週六日都還沒到
		s.future = true
		return
	}
	s.vague, s.thisWkend = true, true
}

// scanVaguePhrases [F1214-36] 說不清楚的片語（幾天前、前三天…）先於 scanDayWords 消耗掉：
// 「幾天前晚上」的「前晚」不得被拆出來當前天；「之前 / 以前」遮成占位字（不是日期、不設 vague）.
func (s *dayScan) scanVaguePhrases(work string) string {
	for _, re := range []*regexp.Regexp{reVagueWords, reFrontDays} {
		work = replaceDayPass(work, re, func([]int) bool { s.vague = true; return true })
	}
	if reResidualClueCount.MatchString(work) || reResidualClueFront.MatchString(work) { // [F1214-54] 認不出的線索 → 反問，不默默記今天
		s.vague, s.unclear = true, true
	}
	return reBeforeWord.ReplaceAllString(work, dayMaskPlaceholder)
}

// scanDayWords [F1214-15] 日期字（今天/昨天/前天/前晚…）放在所有明確寫法之後比對：
// 「三天前晚餐」的「前晚」才不會搶在 N 天前之前被當成前天.
func (s *dayScan) scanDayWords(work string) string {
	for _, g := range dayWordGroups {
		for _, w := range g.words {
			if !strings.Contains(work, w) {
				continue
			}
			if g.future {
				s.future = true
			} else {
				s.dates = append(s.dates, g.offset)
			}
			work = strings.ReplaceAll(work, w, dayMark)
		}
	}
	return work
}

// scanVagueDays 上個月、前幾天、單獨星期字這些說不清楚哪一天的寫法.
func (s *dayScan) scanVagueDays(work string) string {
	work = replaceDayPass(work, reLastMonth, func([]int) bool { s.weakOld = true; return false })
	work = replaceDayPass(work, reBareDay, func(m []int) bool {
		if precededByWeekModifier(work, m[0]) || frequencyFollows(work, m, true) {
			return false
		}
		if saturdaySundayFollows(work, m) { // [F1214-55] ⑥ 單獨「週六日」照「週末」處理，週六、週日都要選得到
			s.vague, s.bareWkend = true, true
			return true
		}
		s.vague = true
		s.weekdays = append(s.weekdays, weekdayFromCh(work[m[2]:m[3]]))
		return true
	})
	work = replaceDayPass(work, reBareEnd, func(m []int) bool {
		if precededByWeekModifier(work, m[0]) {
			return false
		}
		s.vague, s.bareWkend = true, true
		return true
	})
	return work
}

func distinctInts(in []int) []int {
	var out []int
	seen := map[int]bool{}
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// decide 把掃描結果收斂成 (offset, status)；優先序：多個日期 > 單一日期 > 未來 > 太舊(上個月) > 沒說清楚 > 無.
func (s *dayScan) decide(text string) (int, DayStatus) {
	dates := distinctInts(s.dates)
	switch {
	case len(dates) > 1, len(dates) == 1 && s.future:
		return 0, DayConflict
	case len(dates) == 1 && s.unclear: // [F1214-54] 一個認出的日期 + 一段認不出的線索：反問
		return 0, DayVague
	case len(dates) == 1:
		if dates[0] < -DayWindow {
			return 0, DayUnsupported
		}
		return dates[0], DayOK
	case s.future, nextPeriodTail.MatchString(text):
		return 0, DayFuture
	case s.weakOld:
		return 0, DayUnsupported
	case s.vague:
		return 0, DayVague
	default:
		return 0, DayNone
	}
}

// ParseDayAt [F1214-15] 以 now 當今天決定一句話的日期（台北日界）.
//   - 說得出哪一天且在今天往前 14 天內（含 -14）→ (offset, DayOK)；更早 → DayUnsupported。
//   - 沒說清楚（上週、前幾天、單獨星期字、月日不存在）→ DayVague；一句兩個不同日期 → DayConflict。
//   - 未來日、句首「下週…」→ DayFuture；句尾的「下週…」只在沒有任何今天/過去日期時才算.
func ParseDayAt(text string, now time.Time) (offset int, status DayStatus) {
	if nextPeriodHead.MatchString(text) {
		return 0, DayFuture
	}
	s := scanDays(text, now)
	return s.decide(text)
}

// BadDateFormat [F1214-42] 句子裡有亂打的日期寫法（12-10、12.10、2026-12-10、12/10/2026）：askDayClarify 靠它加提示句.
// 判斷唯一來源是 scanDays.
func BadDateFormat(text string, now time.Time) bool { return scanDays(text, now).badFormat }

// ExplicitDaysAt [F1214-16] 句中所有明確日期的 distinct offset（只留 -14..0），由舊到新.
func ExplicitDaysAt(text string, now time.Time) []int {
	var out []int
	for _, o := range distinctInts(scanDays(text, now).dates) {
		if o >= -DayWindow && o <= 0 {
			out = append(out, o)
		}
	}
	sortInts(out)
	return out
}

func sortInts(in []int) {
	insertionSort(in, func(a, b int) bool { return a < b })
}

// insertionSort 穩定插入排序；before(a, b) 為真表示 a 應排在 b 前面.
func insertionSort(in []int, before func(a, b int) bool) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && before(in[j], in[j-1]); j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

// DateOnlyAt [F1214-16] 整句（去頭尾空白與「，。！」）恰為一個明確日期寫法或今天/昨天/前天才 ok.
func DateOnlyAt(text string, now time.Time) (offset int, ok bool) {
	t := strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("，。！", r) })
	if t == "" {
		return 0, false
	}
	s := scanDays(t, now)
	if len(s.dates) != 1 || s.future || s.vague || s.weakOld || s.residual != dayMark {
		return 0, false
	}
	return s.dates[0], true
}

// DayCandidatesAt [F1214-16] DayVague 句子的反問卡候選 offset（最多 12 個）；不是 DayVague → nil.
func DayCandidatesAt(text string, now time.Time) []int {
	if nextPeriodHead.MatchString(text) {
		return nil
	}
	s := scanDays(text, now)
	if _, st := s.decide(text); st != DayVague {
		return nil
	}
	todayIdx := weekdayIdx(civilDay(now))
	week := s.weekCandidates(todayIdx)
	other := s.otherCandidates(todayIdx)
	var out []int
	switch {
	case len(other) > 0:
		out = distinctInts(append(other, week...))
		sortIntsDesc(out)
	case len(week) > 0:
		out = distinctInts(week)
		sortInts(out)
	case s.hasWeekHint():
		return nil
	default:
		if s.badFormat { // [F1214-42] 亂打的日期可能就是今天：按鈕從今天排
			out = append(out, 0)
		}
		for o := -1; o >= -12; o-- {
			out = append(out, o)
		}
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// weekCandidates 上週 / 上週末 / 上上週 / 上上週末 對應的候選 offset（只留 -DayWindow..-1）.
func (s *dayScan) weekCandidates(todayIdx int) []int {
	var week []int
	addWeek := func(back, from int) { // 區間一律到週日（6）
		monday := -todayIdx - 7*back
		for d := from; d <= 6; d++ {
			if o := monday + d; o >= -DayWindow && o <= -1 {
				week = append(week, o)
			}
		}
	}
	if s.lastWeek {
		addWeek(1, 0)
	}
	if s.lastWkend {
		addWeek(1, 5)
	}
	if s.prevWeek {
		addWeek(2, 0)
	}
	if s.prevWkend {
		addWeek(2, 5)
	}
	return week
}

// otherCandidates 單獨星期字與（本週）週末在 14 天窗口內的候選 offset，由近到遠.
func (s *dayScan) otherCandidates(todayIdx int) []int {
	var other []int
	for o := 0; o >= -DayWindow; o-- {
		idx := ((todayIdx+o)%7 + 7) % 7
		for _, w := range s.weekdays {
			if idx == w {
				other = append(other, o)
			}
		}
		if (s.bareWkend || s.thisWkend && o >= -todayIdx) && idx >= 5 {
			other = append(other, o)
		}
	}
	return other
}

// hasWeekHint 句子裡有任何週別 / 星期 / 週末的線索（有線索但算不出候選就不出卡）.
func (s *dayScan) hasWeekHint() bool {
	return s.lastWeek || s.lastWkend || s.prevWeek || s.prevWkend || len(s.weekdays) > 0 || s.bareWkend || s.thisWkend
}

func sortIntsDesc(in []int) {
	insertionSort(in, func(a, b int) bool { return a > b })
}
