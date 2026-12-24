package fitness

import (
	"chatbot-go/internal/nutrition"
	"regexp"
	"slices"
	"sort"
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

// ParseDay [F1203-33] 以現在的時鐘判斷一句話的日期；[F1214-20] 只是 ParseDayAt(text, time.Now()) 的薄包裝.
// 有時鐘可注入的呼叫端（webhook）一律用 ParseDayAt(text, h.dailyNow())，不在這裡看真實時間.
func ParseDay(text string) (offset int, status DayStatus) {
	return ParseDayAt(text, time.Now())
}

// DayWindow [F1214-15] 可補記的最遠天數（今天往前 14 天，含 -14）；ParseDayAt / ExplicitDaysAt / DayCandidatesAt 共用這一個常數.
const DayWindow = 14

// [F1215-01] 日期判讀（決策 87d0b240 / 59231199 / 10c4920c）：只有「標準寫法」會被換算成日期；
// 句子裡其他指向過去或方向不明的日期說法（日期線索）一律反問；閒聊數字（份量、組數、頻率、餐號、幾天幾夜）不算線索；
// 一句有兩個以上不同日期不記。運動、飲食、重訓、改紀錄的日期都從這一個檔來，webhook NEVER 自抄比對規則.

// dayFragKind 掃描認定的日期片段種類（位元旗標）.
type dayFragKind int

const (
	fragStd    dayFragKind = 1 << iota // 標準寫法：會換算成日期
	fragFuture                         // 未來標記（明天 / 後天 / 這週X）
	fragClue                           // 日期線索：要反問
	fragTail                           // 句尾的「下週…」：沒有其他日期時才算未來
)

// replaceableFrags [F1215-11] ReplaceDateWords 要換掉或刪掉的片段；閒聊排除片段與句中未來附註不在其中，原樣保留.
const replaceableFrags = fragStd | fragFuture | fragClue | fragTail

// dayFrag 一個被掃描器認定的日期片段；start / end 是原句的 rune 位置（半開區間）.
type dayFrag struct {
	start, end int
	kind       dayFragKind
	offset     int // 只有 fragStd 有意義
	fracMo     int // [F1215-42] 分不出日期還是份量的真分數片段（1/2 碗飯）：分子 / 分母；其餘片段為 0
	fracD      int
}

// 掃描時被認定的片段換成這些占位字（各自不會被任何規則比對）：標準寫法、線索、排除 / 未來附註、遮蔽詞.
const (
	fillStd  = '◆'
	fillClue = '◇'
	fillExcl = '▫'
	fillMask = '□'
)

const (
	// daySpace [F1215-17] 數字與單位字之間的空白算換字、照收（至多 1 個半形或全形空白）；「天」與「前」之間不用它.
	daySpace = `[ \x{3000}]?`
	// dayWeekWord [F1215-01] 週 = 周 = 星期 = 禮拜 = 礼拜.
	dayWeekWord = `(?:週|周|星期|禮拜|礼拜)`
	// dayWeekdaySuffix 星期字尾：六日 / 六、日 / 六天 是週末對，其餘單字是星期幾（末 = 週末）.
	dayWeekdaySuffix = `(六[、]?[日天]|[一二三四五六日天末])` // [F1215-15] 六 + (、)日 = 週末對
	dayZhMonth       = `十[一二]?|[一二三四五六七八九]`
	dayZhDay         = `[二三]?十[一二三四五六七八九]?|[一二三四五六七八九]`
	// dayZhNum 阿拉伯或中文數字字（不含 百 千 與 幾 半）的字集，後面自己接量詞.
	dayZhNum = `[0-9零一二兩两三四五六七八九十]`
	// dayFreqUnit / dayFreqGap E3 頻率的單位字，與量詞前面可隔 0 至 2 個的「非空白 非標點 非數字 非 前後以之多半來」字.
	dayFreqUnit = `(?:[天日]|週|周|星期|禮拜|礼拜|月)`
	dayFreqGap  = `[^\s\p{P}0-9零一二兩两三四五六七八九十前後后以之多半來来]`
	// dayMonthDayHead M月D（月與日數字之間、數字與月之間可有一個空白），後面接尾字.
	dayMonthDayHead = `(\d{1,2}|` + dayZhMonth + `)` + daySpace + `月` + daySpace + `(\d{1,2}|` + dayZhDay + `)` + daySpace
	// dayNumber [F1215-05] C1 的數字：阿拉伯、中文數字字，加 幾 几 半（否則「幾天前」「半年前」不命中）.
	dayNumber = `[0-9零一二兩两三四五六七八九十百千幾几半]+`
	// dayCountTail 數字後可帶 多 / 來 / 来，再可帶 個 / 个.
	dayCountTail = `[多來来]?[個个]?[多來来]?`
	// dayUnit [F1215-05] C1 的單位字（天日號週月年）.
	dayUnit = `(?:天|日|號|号|週|周|星期|禮拜|礼拜|月|年)`
	// dayTimeWord C2「前 / 以前 / 上」後面接的時間字（不含「下」：下 = 未來）；不含 午 班，所以「上午」「下班」「上班」不命中.
	dayTimeWord = `(?:天|日|週|周|星期|禮拜|礼拜|月|年|晚|夜|陣子|阵子)`
	dayC2Number = `[0-9零一二兩两三四五六七八九十百千幾几半些]*`
	// nextPeriodHeadWords 「下週」「下個星期」「下個月」.
	nextPeriodHeadWords = `下{1,2}(?:[個个]月|[個个]?` + dayWeekWord + `)`
	// planLeadIn [F1225-60] 「下週」前面可以先講的發語 / 意圖詞（可疊用、可隔空白）；清單外的字開頭不算句首.
	planLeadIn = `(?:(?:那|然後|然后|所以|我們?|我们|預計|预计|打算|準備|准备|想|要)\s*)*`
	// nextPeriodRest [F1215-33] 下週之後可接的星期字，或「下個月10號」的「10號」.
	nextPeriodRest = `(?:六日|[一二三四五六日天末])?(?:的?` + daySpace + `(?:\d{1,2}|` + dayZhDay + `)` + daySpace + `[號号日])?`
)

// nextPeriodHead 句首的「下週…」（含「下個星期三」、「預計下週」）：整句是未來的事，例外見 planHead.
var nextPeriodHead = regexp.MustCompile(`^\s*` + planLeadIn + nextPeriodHeadWords)

// nextPeriodEat [F1225-61] 「下週…」（含星期字）後面緊接（可隔空白）吃喝.
var nextPeriodEat = regexp.MustCompile(nextPeriodHeadWords + nextPeriodRest + `[\s\x{3000}]*(?:要|想)?[吃喝]`)

// NextPeriodThenEat [F1225-61] 句中有「下週吃…」「下週六想喝…」：記餐端搭配「前段沒有餐點」判成計畫.
func NextPeriodThenEat(text string) bool { return nextPeriodEat.MatchString(text) }

// plainDayWord [F1224-32] 直接說哪一天的日詞；N天前、M/D、上週X 不算.
var plainDayWord = regexp.MustCompile(`^(?:今[天日]|昨[天日晚夜]|大?前[天日]|前晚)$`)

// thisMorning [F1224-52] 今早、今晨不是日期片段（本來就記今天），但在句首「下週…」之後代表今天做完的；今晚多半還沒到，不算.
var thisMorning = regexp.MustCompile(`今[早晨]`)

// nextPeriodOnly [F1224-51] 日詞前面只有「下週（的）」.
var nextPeriodOnly = regexp.MustCompile(`^\s*` + planLeadIn + nextPeriodHeadWords + nextPeriodRest + `\s*的?\s*$`)

// nextPeriodTail 整句以「下週…」收尾（第 1 組是下週片段）；只在句子沒有任何日期時才算未來（「今天跑步，比賽在下週三。」記今天）.
// [F1215-33] 句尾「下個月10號」同算（與 reFutureNote 同一段字形）.
var nextPeriodTail = regexp.MustCompile(`(` + nextPeriodHeadWords + nextPeriodRest + `)[\s\p{P}]*$`)

var (
	// [F1225-62] 「這週 / 本週 / 這個月」；後面接星期字的週別寫法由 scanWeekPhrases 先吃掉.
	reThisPeriod = regexp.MustCompile(`[這这本][個个]?` + dayWeekWord + `|[這这][個个]?月|本月`)
	// [F1225-62] 「第 3 次」是在數次數，不是在說哪一天.
	reNthTime = regexp.MustCompile(`第[\s\x{3000}]*(?:\d+|[零一二兩两三四五六七八九十百]+)[\s\x{3000}]*[次趟回]`)
	// [F1215-33] 「下個月10號」整段是附註（10號不另當線索）.
	reFutureNote = regexp.MustCompile(nextPeriodHeadWords + nextPeriodRest)
	// 閒聊排除（決策 59231199 ②）：E3 頻率、E4 餐號、E5 幾天幾夜；E1 份量 / E2 組數住在 slashUnitFollows 與 scanBadFormats.
	// [F1215-07] E5 三天兩夜.
	reChatNights = regexp.MustCompile(dayZhNum + `+[天日]` + dayZhNum + `+夜`)
	// [F1215-07] E4 2號餐.
	reChatMealNo = regexp.MustCompile(dayZhNum + `+[號号]餐`)
	// [F1215-07] E3 頻率：前有數量字的 天 / 日 / 週 / 星期 / 禮拜 / 月，隔 0 至 2 個字（不得是空白、標點、數字、前後以之多半來），再接數字 + 次 趟 遍 回.
	// [F1215-25] 數量字不收 幾 几（「前幾天跑了3趟」的「幾天」是日期線索，不是頻率）.
	reChatFreq = regexp.MustCompile(`([0-9一二兩两三四五六七八九十][個个]?` + dayFreqUnit + `)` + dayFreqGap + `{0,2}` +
		daySpace + `(?:\d+|` + dayZhNum + `+)(?:次|趟|遍|回)`)
	// [F1215-07] E3 一日三餐.
	reChatMeals = regexp.MustCompile(`([0-9一二兩两三四五六七八九十]日)` + daySpace + dayZhNum + `+餐`)
	// [F1215-26] E3 每週N次（每週一次、每週3趟）：頻率，不是星期字.
	reChatEvery = regexp.MustCompile(`每` + dayWeekWord + daySpace + dayZhNum + `+` + daySpace + `(?:次|趟|遍|回)`)
	// 亂打的日期寫法 C4（決策 fa042dd5，只這四型）：不換算日期，只標記要反問.
	// [F1215-19] 已知限制錨點：兩位年（12-10-26）、D/M/YYYY（31/12/2026）、配速 5/30 NEVER 補進來（決策 10c4920c；
	// 補了會撞 10/10/10下、3組 8/10/12下），TestParseDayKnownLimitations 釘住現況，要改必須走新決策.
	// [F1215-43] 斜線兩位年「12/10/26」與範圍「12/9/10」同形，照 slashRangeTail 反問（決策 9a830f41），仍不換算成那一年.
	reBadISO      = regexp.MustCompile(`(\d{4})[-.](\d{1,2})[-.](\d{1,2})`)
	reBadYMDSlash = regexp.MustCompile(`(\d{4})[/／](\d{1,2})[/／](\d{1,2})`)
	reBadMDY      = regexp.MustCompile(`(\d{1,2})[/／](\d{1,2})[/／](\d{4})`)
	reBadMDYDash  = regexp.MustCompile(`(\d{1,2})[-.](\d{1,2})[-.](\d{4})`)
	reBadMD       = regexp.MustCompile(`(\d{1,2})[-.](\d{1,2})`)
	// 標準寫法.
	// [F1215-01] S4 大前天（先於 S3，免得被吃成前天）；[F1215-30] 大前日同.
	reBigBefore = regexp.MustCompile(`大前[天日]`)
	// [F1215-01] S11 大後天.
	reBigAfter = regexp.MustCompile(`大[後后]天`)
	// [F1215-03] S5 N天前：N 阿拉伯或中文整串讀；N 與天之間可有一個空白，天與前之間不得有空白.
	reDaysAgo = regexp.MustCompile(`(\d+|[零一二兩两三四五六七八九十百千]+)` + daySpace + `[天日]前`)
	// [F1215-02] S9 M月D日：尾字（日 號 号）必須有，「12月10」不是標準寫法.
	reMonthDay = regexp.MustCompile(dayMonthDayHead + `[日號号]`)
	// [F1215-02] S8 M/D.
	reSlashDate = regexp.MustCompile(`(\d{1,2})[/／](\d{1,2})`)
	// S10：上個月N號；「上上個月N號」前面多一個上，交給線索.
	reMonthWordDay = regexp.MustCompile(`上[個个]?月` + daySpace + `的?` + daySpace + `(\d{1,2}|` + dayZhDay + `)` + daySpace + `[號号日]`)
	reWeekPhrase   = regexp.MustCompile(`(?:(上上|上|[這这本])[個个]?)?` + dayWeekWord + dayWeekdaySuffix + `?`)
	// [F1215-01] S11 明天 後天.
	reFutureWord   = regexp.MustCompile(`明天|明日|[後后]天`)
	reTomorrowPart = regexp.MustCompile(`明(?:早|晚|午|上午|中午|下午)`)
	// [F1215-01] S1 今天.
	reToday = regexp.MustCompile(`今天|今日`)
	// [F1215-01] S2 昨天.
	reYesterday = regexp.MustCompile(`昨天|昨日|昨晚|昨夜`)
	// [F1215-01] S3 前天.
	reDayBefore = regexp.MustCompile(`前天|前日|前晚`)
	// [F1215-05] C1：數字 + 單位 + 前（一起吃掉，「幾天前晚上」的「前晚」才不會被拆成前天）.
	// [F1215-27] 數字、量詞、單位之間各可有一個空白（3 週前、三 個月前），與 S5 的 daySpace 同一規則.
	reClueAgo = regexp.MustCompile(dayNumber + daySpace + dayCountTail + daySpace + dayUnit + `[多半]?前`)
	// [F1215-05] C1：數字 + 單位.
	reClueNumber = regexp.MustCompile(dayNumber + daySpace + dayCountTail + daySpace + dayUnit)
	// [F1215-28] C3 阿拉伯數字星期（週5、星期3、這週3）：線索，候選照星期排；後面是數字或次 趟 遍 回 號 個 時是別的意思.
	reWeekDigit = regexp.MustCompile(dayWeekWord + `([1-7])`)
	// [F1215-33] 數字 + 單位 + 後（三天後、一週後、2 個月後）：未來說法，依位置當未來標記或附註，不是線索.
	reDaysLater = regexp.MustCompile(dayNumber + daySpace + dayCountTail + daySpace + `(?:天|日|週|周|星期|禮拜|礼拜|月|年)` + `[以之]?[後后]`)
	// [F1215-30] 大大前天、前前天、大大後天：疊字說法認不準哪一天 → 線索.
	reOddDayWords = regexp.MustCompile(`大大前[天日]|前前[天日]|大大[後后]天`)
	// [F1215-05] C2：前 / 以前 / 上 + 時間字.
	reClueFront = regexp.MustCompile(`(?:以前|前|上)上?` + dayC2Number + `[個个]?` + dayTimeWord)
	// [F1215-13] C5 年份字.
	reClueYear = regexp.MustCompile(`今年|明年|去年|前年|(?:19|20)\d{2}` + daySpace + `年`) // [F1215-27] 2025 年
	// [F1215-16] C6 無數字過去說法.
	reClueNoNumber = regexp.MustCompile(`日前|不久前|前段時間|一陣子前`)
	// reAfterYiqian 「以前」後面接這些（C2 的時間字）才保留，其餘的「以前」遮成占位字.
	// [F1215-29] 只有「以前 + 上 / 數字 + 時間字」（以前三天、以前上週）才保留；以前日常、以前晚餐、以前天天的「前日 / 前晚 / 前天」不是日期.
	reAfterYiqian = regexp.MustCompile(`^(?:上[個个]?|[0-9零一二兩两三四五六七八九十百千幾几半些]+[個个]?)` + dayTimeWord)
)

// slashUnitWords [F1215-23] 「M/D」後面接這些多字單位時是份量或比值（1/2 小時、60/2 公斤），不是日期；整詞比對.
var slashUnitWords = []string{"公斤", "公里", "公尺", "公分", "公克", "分鐘", "小時"}

// slashUnitChars [F1215-23] 單字單位（1/2 碗、10/3 組）：後面緊接漢字時是別的詞的開頭（12/10公園、12/13 下雨、12/10包場），
// 只有真分數（分子 < 分母、分母個位數：1/2 碗飯）才照算份量；比對逐字但看下一字，NEVER 改回整串 ContainsRune.
const slashUnitChars = "克碗杯份個顆片塊匙瓶包盒條組下次秒圈趟"

// slashFractionUnits [F1214-34] 食物份量量詞：只在「真分數且分母個位數」（1/2根、3/4盤）時算份量，不算日期.
// 這些字都可能緊接在日期後成詞（12/10串燒、12/10盤點），所以不併進 slashUnits；打 把 對 道 口 段 節 球 張 本 支 客 升 只 尾 鍋 籃 等字 NEVER 收.
const slashFractionUnits = "根隻袋盤罐串粒碟磅勺杓捲卷坨盅壺桶箱"

// slashFractionNotUnitWords [F1214-50] 量詞字開頭、但整個是別的詞的寫法：「3/4盤點」「1/2根據」不算份量，照 M/D 日期判.
// 列舉之外（「1/2根本」）照舊算份量.
var slashFractionNotUnitWords = []string{"盤點", "盤点", "根據", "根据"}

// dayScan 一次掃描的結果；ParseDayAt / ExplicitDaysAt / DayCandidatesAt / DateOnlyAt / ReplaceDateWords 共用，日期判斷只有這一個來源.
// work 與原句同 rune 數：認定的片段換成占位字，所以 frags 的 start / end 永遠指到原句.
type dayScan struct {
	today     time.Time
	todayIdx  int
	orig      []rune
	work      []rune
	frags     []dayFrag
	tail      bool // 句尾有「下週…」
	tailStart int  // 句尾下週片段在原句的 rune 位置
	badFormat bool // C4 亂打的日期寫法：問句加提示
	// 反問卡候選用的週別線索.
	lastWeek, lastWkend, prevWeek, prevWkend bool
	weekdays                                 []int // 單獨星期字（週一 = 0 … 週日 = 6）
	bareWkend                                bool  // 單獨週末
	thisWkend                                bool  // 週六日當天問「這週末」
	mentioned                                []int // [F1215-37] 句中提到的日子（列舉、範圍兩端）：按鈕排最前
	fracQty                                  bool  // [F1215-42] 有分不出日期還是份量的真分數（1/2 碗飯）：按鈕要有「今天」
	unclearDay                               int   // 第一個讀法不明的「前天」的 rune 位置；沒有 = -1
	weekNotes                                []int // [F1215-46] 句中「下週X / 下個月10號」附註的起點（排除片段，ParseDayAt 不當日期）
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

// at 第 i 個 rune；超出範圍回 0.
func (s *dayScan) at(i int) rune {
	if i < 0 || i >= len(s.work) {
		return 0
	}
	return s.work[i]
}

func isASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }

// isNumRune 阿拉伯數字或中文數字字（含 零 百 千）.
func isNumRune(r rune) bool {
	return isASCIIDigit(r) || strings.ContainsRune("零一二兩两三四五六七八九十百千", r)
}

func (s *dayScan) add(kind dayFragKind, start, end, offset int) {
	s.frags = append(s.frags, dayFrag{start: start, end: end, kind: kind, offset: offset})
}

// find 在 work 上跑 re；consume 回傳 (被吃到的結尾, 占位字)，結尾 < 0 = 沒吃（不改 work）.
// 比對在字串上做，m 已換成 rune 位置；work 邊吃邊換成占位字，後面的規則看不到被吃掉的字.
func (s *dayScan) find(re *regexp.Regexp, consume func(m []int) (end int, fill rune)) {
	str := string(s.work)
	ms := re.FindAllStringSubmatchIndex(str, -1)
	if len(ms) == 0 {
		return
	}
	b2r := make([]int, len(str)+1)
	ri := 0
	for bi := range str {
		b2r[bi] = ri
		ri++
	}
	b2r[len(str)] = ri
	for _, bm := range ms {
		m := make([]int, len(bm))
		for i, v := range bm {
			m[i] = -1
			if v >= 0 {
				m[i] = b2r[v]
			}
		}
		end, fill := consume(m)
		if end < 0 {
			continue
		}
		for i := m[0]; i < end; i++ {
			s.work[i] = fill
		}
	}
}

// sub 第 g 組的文字；沒有這組回空字串.
func (s *dayScan) sub(m []int, g int) string {
	if m[2*g] < 0 {
		return ""
	}
	return string(s.work[m[2*g]:m[2*g+1]])
}

// scanDays 依固定順序掃出一句話裡所有的日期片段（標準寫法、未來標記、線索、句尾下週類）.
func scanDays(text string, now time.Time) *dayScan {
	today := civilDay(now)
	s := &dayScan{today: today, todayIdx: weekdayIdx(today), orig: []rune(text), tailStart: -1, unclearDay: -1}
	s.work = maskDayCompounds(s.orig)
	if loc := nextPeriodTail.FindStringSubmatchIndex(text); loc != nil {
		s.tail, s.tailStart = true, utf8.RuneCountInString(text[:loc[2]])
	}
	s.scanExclusions()
	s.scanBadFormats()
	s.scanDayWordsBig()
	s.scanDaysAgo()
	s.scanMonthDays()
	s.scanFutureNotes()
	s.scanWords(reDaysLater, fragFuture, 0) // [F1215-33] 三天後、一週後
	s.scanWeekPhrases()
	s.scanWeekDigits()
	s.scanWords(reFutureWord, fragFuture, 0)
	s.scanTomorrowPart()
	s.scanClueAgo()
	s.scanWords(reToday, fragStd, 0)
	s.scanWords(reYesterday, fragStd, -1)
	s.scanDayBefore()
	s.applyRangeRule()
	s.scanClues()
	s.scanThisPeriod()
	sort.SliceStable(s.frags, func(i, j int) bool { return s.frags[i].start < s.frags[j].start })
	return s
}

// maskDayCompounds 含日期字但不是日期的詞（「目前日常」「提前日」含「前日」；之前、以前不是「前」開頭的時間詞）換成占位字，
// 一個字換一個占位字，原句位置不變；占位字不屬於任何日期詞，左右字也黏不成新的日期詞（「昨目前天」不是昨天）.
func maskDayCompounds(rs []rune) []rune {
	out := slices.Clone(rs)
	for i := 0; i+1 < len(out); i++ {
		switch string(out[i : i+2]) {
		case "目前", "提前", "之前":
			if itemThenDayBefore(out, i) {
				continue
			}
			out[i], out[i+1] = fillMask, fillMask
			i++
		case "以前": // 「以前三天」「以前上週」是線索，其餘（以前常跑步）不是
			if !reAfterYiqian.MatchString(string(out[i+2:])) {
				out[i], out[i+1] = fillMask, fillMask
				i++
			}
		case "前天": // [F1215-31] 「出門前天氣很冷」的「前天」是「前」+「天氣」；[F1224-50] 「下週前天天跑步」是「前」+「天天」
			if readDayBefore(out[:i], out[i+2:]) == dayBeforeNone {
				out[i], out[i+1] = fillMask, fillMask
				i++
			}
		}
	}
	return out
}

// dayBeforeReading 句中「前天」兩個字的讀法.
type dayBeforeReading int

const (
	dayBeforeDay     dayBeforeReading = iota // 就是前天
	dayBeforeNone                            // 不是日期：天氣、天候，或「…前」加「天天做某事」
	dayBeforeUnclear                         // 「前天」加「天…」與「…前」加「天天…」都說得通
)

// afterDayBefore 「氣、候」開頭但和天氣無關、可以直接接在「前天」後面的詞.
var afterDayBefore = regexp.MustCompile(`^(?:[氣气][溫温喘炸]|候[補补])`)

// readDayBefore [F1224-50] 由前後的字判斷「前天」的讀法. 兩種都說得通時不猜，由呼叫端反問是哪一天：
// 「因為前天天很好」是前天，「出國前天天伸展」是每天，只看字面分不出來.
func readDayBefore(before, rest []rune) dayBeforeReading {
	var prev rune
	if len(before) > 0 {
		prev = before[len(before)-1]
	}
	event := followsEvent(before)
	switch {
	case len(rest) > 1 && afterDayBefore.MatchString(string(rest[:2])): // 前天氣溫很低、前天氣喘發作、前天氣炸雞胸、前天候補上課
		if event {
			return dayBeforeUnclear
		}
		return dayBeforeDay
	case len(rest) > 0 && strings.ContainsRune("氣气候", rest[0]):
		return dayBeforeNone
	case len(rest) < 2 || rest[0] != '天':
		return dayBeforeDay
	case prev == '大' || strings.ContainsRune("氣气", rest[1]): // 大前天天…、前天天氣很好
		return dayBeforeDay
	case everyDayAction.MatchString(string(rest)):
		return dayBeforeNone
	case event:
		return dayBeforeUnclear
	}
	return dayBeforeDay
}

// followsEvent 「前」的前一字像是一件事的結尾（比賽前、10K前、(半馬)前）：漢字但不是人稱、介詞、連詞，或英文、數字、右括號.
// 英文、數字和「前」之間隔著空白也算（下週 10K 前天天…）；漢字隔著空白是另起一段，不算.
func followsEvent(before []rune) bool {
	i := len(before) - 1
	for i >= 0 && unicode.IsSpace(before[i]) {
		i--
	}
	if i < 0 {
		return false
	}
	prev := before[i]
	if unicode.Is(unicode.Han, prev) {
		if i < len(before)-1 {
			return false
		}
		return !strings.ContainsRune("我你妳他她們们在從从是跟和與与及或", prev)
	}
	return unicode.IsLetter(prev) || unicode.IsDigit(prev) || strings.ContainsRune(")）」", prev)
}

// scanDayBefore 前天 / 前日 / 前晚 → 標準日期；讀法不明的「前天天…」是線索，一律反問（反問卡把前天與今天排最前面）.
func (s *dayScan) scanDayBefore() {
	s.find(reDayBefore, func(m []int) (int, rune) {
		if string(s.orig[m[0]:m[1]]) == "前天" && readDayBefore(s.orig[:m[0]], s.orig[m[1]:]) == dayBeforeUnclear {
			return s.unclear(m[0], m[1], -2)
		}
		s.add(fragStd, m[0], m[1], -2)
		return m[1], fillStd
	})
}

// unclear 讀法不明的日期字：記下第一個的位置，反問卡把它可能的那天與今天排最前面.
func (s *dayScan) unclear(start, end, offset int) (next int, fill rune) {
	if s.unclearDay < 0 {
		s.unclearDay = start
	}
	s.mentioned = append(s.mentioned, offset, 0)
	return s.clue(start, end)
}

// everyDayAction [F1224-50] 接在「前天」後面、要讀成「天天做某件事」的寫法；「天打雷」「天慢慢黑」講的是天色，不算.
var everyDayAction = regexp.MustCompile(`^天[都也要會会得去有在]*(?:跑|走|游|練|练|做|運動|运动|騎|骑|健身|健走|深蹲|重訓|重训|重量|爬|慢跑|快走|跳|拉筋|吃|喝|戒|` +
	`(?:熱|热)(?:身(?:[^體体]|$)|瑜)|打(?:球|拳|籃|篮|羽|桌|網|网))`)

// itemThenDayBefore [F1224-31] 「項目前天深蹲」是「項目」+「前天」，不是「目前」：前一字能和「目」組成詞、後面接完整的「前天」才算；
// 「目前天天」「目前天氣」「目前天數」照舊當「目前」.
func itemThenDayBefore(rs []rune, i int) bool {
	if rs[i] != '目' || i == 0 || !strings.ContainsRune("項项節节科題题曲", rs[i-1]) {
		return false
	}
	if i+2 >= len(rs) || rs[i+2] != '天' {
		return false
	}
	return i+3 >= len(rs) || !strings.ContainsRune("天氣气數数候黑亮", rs[i+3])
}

// scanExclusions 閒聊排除（決策 59231199 ②；只有 5 條，每條都含非日期單位字）：排除片段內的數字不當日期、也不當線索.
// E1 份量與 E2 組數是 M/D 的邊界（slashUnitFollows），M-D 的份量在 scanBadFormats；這裡處理要先吃掉的 E3 頻率、E4 餐號、E5 幾天幾夜.
func (s *dayScan) scanExclusions() {
	s.find(reChatEvery, func(m []int) (int, rune) { return m[1], fillExcl }) // [F1215-26] E3 每週三次
	s.find(reChatNights, func(m []int) (int, rune) {                         // [F1215-07] E5 三天兩夜
		if s.exclLeftBound(m[0]) {
			return -1, 0
		}
		return m[1], fillExcl
	})
	s.find(reChatMealNo, func(m []int) (int, rune) { // [F1215-07] E4 2號餐
		if s.exclLeftBound(m[0]) || strings.ContainsRune("廳厅會会桌具點点盒券", s.at(m[1])) { // [F1215-25] 15號餐廳不是餐號
			return -1, 0
		}
		return m[1], fillExcl
	})
	s.find(reChatFreq, func(m []int) (int, rune) { // [F1215-07] E3 一天跑三次（只吃「一天」，次數字本來就不是線索）
		if s.exclLeftBound(m[0]) {
			return -1, 0
		}
		return m[3], fillExcl
	})
	s.find(reChatMeals, func(m []int) (int, rune) { // [F1215-07] E3 一日三餐
		if s.exclLeftBound(m[0]) {
			return -1, 0
		}
		return m[3], fillExcl
	})
}

// exclLeftBound [F1215-25] 排除片段的起點緊接在別的日期字後面，它是日期或線索的一部分，不是閒聊：
// 前一字是數字（12月10日跑步3次 的「0日」）、月 年 號 号（12月跑步3次）、這 这 本 上（這兩天跑了3次），
// 或「前」而再前一字不是「以」（前兩天跑了3次；「我以前三天跑一次」照舊是頻率）.
func (s *dayScan) exclLeftBound(start int) bool {
	p := s.at(start - 1)
	switch {
	case isNumRune(p), strings.ContainsRune("月年號号這这本上", p):
		return true
	case p == '前':
		return s.at(start-2) != '以'
	}
	return false
}

// badFormatEdge [F1214-42] 亂打寫法的前後一字：前一字是 prev 裡的字（或後一字是 next 裡的字）或數字時，它是更長字串的一部分，不算日期.
func (s *dayScan) badFormatEdge(m []int, prev, next string) bool {
	p, n := s.at(m[0]-1), s.at(m[1])
	return isASCIIDigit(p) || strings.ContainsRune(prev, p) || isASCIIDigit(n) || strings.ContainsRune(next, n)
}

// badFormatUnitFollows [F1214-42] 「M-D」後面是單位（slashUnitFollows，含「下午」「下班」特例）、ASCII 字母、% 或這些字時是比值 / 範圍，不是日期.
// [F1215-38] 後面是「週 / 周 + 星期字」（12-10週三）是日期加星期，不是「1-2週」的範圍.
func (s *dayScan) badFormatUnitFollows(end int, frac bool) bool {
	if s.slashUnitFollows(end, frac) {
		return true
	}
	i := end
	for i < len(s.work) && unicode.IsSpace(s.work[i]) {
		i++
	}
	r := s.at(i)
	if (r == '週' || r == '周') && strings.ContainsRune("一二三四五六日天末", s.at(i+1)) {
		return false
	}
	return (r < utf8.RuneSelf && unicode.IsLetter(r)) || strings.ContainsRune("%％點時人天次組步圈趟秒分公克斤卡贏輸勝敗週周月年輪", r)
}

// scanBadFormats [F1215-19] C4 亂打的日期寫法（只這四型）：YYYY-MM-DD / YYYY.MM.DD / YYYY/MM/DD、M/D/YYYY、M-D-YYYY、M-D / M.D.
// 不換算日期，成為線索並標記 badFormat；兩位年（12-10-26）與 D/M/YYYY 不收（決策 10c4920c：不補，TestParseDayKnownLimitations 釘住）；
// 斜線兩位年 12/10/26 由 S8 的 slashRangeTail 反問（[F1215-43]，決策 9a830f41）.
// M-D 後面接單位（3-5人、1-2週、5-10km）是份量 / 範圍（E1），數字換成排除占位字、不當日期也不當線索.
func (s *dayScan) scanBadFormats() {
	for _, p := range []struct {
		re        *regexp.Regexp
		mo, d     int // 月、日的 submatch 組號
		md        bool
		prev, nxt string
	}{
		{reBadISO, 2, 3, false, "", ""},
		{reBadYMDSlash, 2, 3, false, "", ""},
		{reBadMDY, 1, 2, false, "", ""},
		{reBadMDYDash, 1, 2, false, "", ""},
		{reBadMD, 1, 2, true, ".-/／:：", ".-/／:："},
	} {
		s.find(p.re, func(m []int) (int, rune) {
			mo, okMo := asciiNumber(s.sub(m, p.mo))
			d, okD := asciiNumber(s.sub(m, p.d))
			if !okMo || !okD || mo < 1 || mo > 12 || d < 1 || d > 31 || s.badFormatEdge(m, p.prev, p.nxt) {
				return -1, 0
			}
			if p.md && s.badFormatUnitFollows(m[1], properFraction(mo, d)) {
				// 「3.5天前」「3-5天」：「5天」留給 N天前 / 線索判斷；「1.5週前」的小數也是（只有 1-2週 這種範圍才算份量）.
				if next := s.at(m[1]); strings.ContainsRune("天日", next) || (s.at(m[3]) == '.' && strings.ContainsRune("週周月年", next)) {
					return -1, 0
				}
				return m[1], fillExcl
			}
			s.badFormat = true
			s.add(fragClue, m[0], m[1], 0)
			return m[1], fillClue
		})
	}
}

// scanDayWordsBig 「大前天」「大後天」先處理，免得被「前天」「後天」吃掉.
func (s *dayScan) scanDayWordsBig() {
	s.find(reOddDayWords, func(m []int) (int, rune) { return s.clue(m[0], m[1]) }) // [F1215-30] 大大前天、前前天
	s.find(reBigBefore, func(m []int) (int, rune) {                                // [F1215-01] S4
		// 「考台大前天天到公園跑步」是「台大」+「前」+「天天」，「因為大前天天很好」是大前天：分不出來就反問.
		if s.at(m[1]) == '天' && !strings.ContainsRune("氣气", s.at(m[1]+1)) && followsEvent(s.orig[:m[0]]) {
			return s.unclear(m[0], m[1], -3)
		}
		s.add(fragStd, m[0], m[1], -3)
		return m[1], fillStd
	})
	s.scanWords(reBigAfter, fragFuture, 0)
}

// scanTomorrowPart 明早、明晚、明下午 → 未來. 前一字是漢字時多半是「小明早上」「光明早午餐」「說明晚餐」這種詞尾，
// 只有人稱與常見虛字後面才算；其餘維持不當日期（寧可少認，不把名字切開）.
func (s *dayScan) scanTomorrowPart() {
	s.find(reTomorrowPart, func(m []int) (int, rune) {
		if prev := s.at(m[0] - 1); unicode.Is(unicode.Han, prev) && !strings.ContainsRune(beforeTomorrow, prev) {
			return -1, 0
		}
		s.add(fragFuture, m[0], m[1], 0)
		return m[1], fillStd
	})
}

// beforeTomorrow 直接接「明早」也不會是名字的字：人稱、所以、然後、預計、改、決定、打算、想、要、還是、分鐘、再、準備、計畫.
const beforeTomorrow = "我你妳他她們们那就等在到但約约以後后計计改定算想要是鐘钟再備备畫划"

// MentionsTomorrowPart 句中有算未來的「明早、明晚、明下午」；記餐端用來當計畫句，與「明天」同一種看法.
func MentionsTomorrowPart(text string, now time.Time) bool {
	s := scanDays(text, now)
	return slices.ContainsFunc(s.frags, func(f dayFrag) bool {
		return f.kind == fragFuture && reTomorrowPart.MatchString(string(s.orig[f.start:f.end]))
	})
}

// scanWords 日期字（今天、昨天、前天、明天…）：每個命中換成 kind 片段.
func (s *dayScan) scanWords(re *regexp.Regexp, kind dayFragKind, offset int) {
	s.find(re, func(m []int) (int, rune) {
		s.add(kind, m[0], m[1], offset)
		return m[1], fillStd
	})
}

// decimalBefore [F1215-18] i 之前一字是小數點：「.」，或「點 / 点」且它前面一字是數字（3點5、三點五）；「地點3天前」的「點」是詞的一部分，不是小數點.
func (s *dayScan) decimalBefore(i int) bool {
	switch p := s.at(i - 1); {
	case p == '.':
		return true
	case (p == '點' || p == '点') && isNumRune(s.at(i-2)): // [F1215-18]
		return true
	}
	return false
}

// scanDaysAgo [F1215-03] S5「N天前」「N日前」：N 阿拉伯或中文整串讀；1-14 記、15 起太舊（由 decide 回固定句）；
// 0 / 零 / 兩三 這類讀不出一個數的、前一字是小數點的、「天」與「前」之間有空白或以 / 之 / 多 / 半的，都不是標準寫法，交給線索.
func (s *dayScan) scanDaysAgo() {
	s.find(reDaysAgo, func(m []int) (int, rune) {
		if s.decimalBefore(m[0]) {
			return -1, 0
		}
		n, kind := readCount(s.sub(m, 1))
		if kind != countValue {
			return -1, 0
		}
		s.add(fragStd, m[0], m[1], -n)
		return m[1], fillStd
	})
}

// civilOffset 月日（缺年份）換成 offset：取不晚於今天的最近一次（往前找 5 年）；日期不存在回 false.
func (s *dayScan) civilOffset(mo, d int) (int, bool) {
	for y := s.today.Year(); y >= s.today.Year()-4; y-- {
		t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		if int(t.Month()) == mo && t.Day() == d && !t.After(s.today) {
			return dayDiff(t, s.today), true
		}
	}
	return 0, false
}

// addCalendar S8 / S9 的月日：換得出就是標準寫法，日期不存在（2/30、13/5、十二月三十二日）是 M/D 形狀但不標準 → 線索.
func (s *dayScan) addCalendar(start, end, mo, d int) (consumedEnd int, fill rune) {
	if off, ok := s.civilOffset(mo, d); ok {
		s.add(fragStd, start, end, off)
		return end, fillStd
	}
	s.add(fragClue, start, end, 0)
	return end, fillClue
}

// scanMonthDays S10 上個月N號、S9 M月D日、S8 M/D（缺年份取不晚於今天的最近一次）.
func (s *dayScan) scanMonthDays() {
	s.find(reMonthWordDay, func(m []int) (int, rune) { // [F1215-02] S10
		if s.at(m[0]-1) == '上' { // 上上個月N號是兩個月前，交給線索
			return -1, 0
		}
		first := time.Date(s.today.Year(), s.today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		d := zhNumber(s.sub(m, 1))
		t := time.Date(first.Year(), first.Month(), d, 0, 0, 0, 0, time.UTC)
		if d < 1 || t.Month() != first.Month() { // 那個月沒有這天（上個月31號遇 11 月）：不標準
			s.add(fragClue, m[0], m[1], 0)
			return m[1], fillClue
		}
		s.add(fragStd, m[0], m[1], dayDiff(t, s.today))
		return m[1], fillStd
	})
	s.find(reMonthDay, func(m []int) (int, rune) {
		if isASCIIDigit(s.at(m[1])) && !s.clockFollows(m[1]) { // [F1215-40] 12月10日7點：日期後面接時刻，照記
			return -1, 0
		}
		return s.addCalendar(m[0], m[1], zhNumber(s.sub(m, 1)), zhNumber(s.sub(m, 2)))
	})
	s.find(reSlashDate, s.slashDate)
}

// slashDate S8 M/D 一筆比對的判讀（scanMonthDays 的 reSlashDate 回呼）.
func (s *dayScan) slashDate(m []int) (consumedEnd int, fill rune) {
	if p := s.at(m[0] - 1); isASCIIDigit(p) || p == '.' || p == '/' || p == '／' {
		return -1, 0
	}
	mo, d := zhNumber(s.sub(m, 1)), zhNumber(s.sub(m, 2))
	if end, days, ok := s.slashRangeTail(m[1], d); ok { // [F1215-43][F1215-49] 12/9／10、12/9/10/11：斜線接日是範圍 → 反問，每一段都是提到的日子
		s.mentionCalendar(mo, d)
		for _, dd := range days {
			s.mentionCalendar(mo, dd)
		}
		return s.clue(m[0], end)
	}
	if properFraction(mo, d) && s.fracWordAmbiguous(m[1]) { // [F1215-42] 1/5下雨、2/9杯麵：窗口內分不出日期還是份量 → 反問
		if !s.mentionCalendar(mo, d) { // 窗口外或未來（1/5 在 1/3 說）：份量
			return -1, 0
		}
		s.fracQty = true
		s.frags = append(s.frags, dayFrag{start: m[0], end: m[1], kind: fragClue, fracMo: mo, fracD: d})
		return m[1], fillClue
	}
	if s.slashUnitFollows(m[1], properFraction(mo, d)) { // [F1215-07] E1 份量 / E2 組數 / 比值（5/30/10）：不是日期
		return -1, 0
	}
	if properFraction(mo, d) && s.fractionUnitFollows(m[1]) { // [F1214-34] 1/2根、3/4盤：份量不是日期
		return -1, 0
	}
	return s.addCalendar(m[0], m[1], mo, d)
}

// clockFollows [F1215-40] pos 起是 1-2 位數字接 點 点 時 时 : ：（7點、19:30）：時刻，不是日期的一部分.
func (s *dayScan) clockFollows(pos int) bool {
	i := pos
	for i < len(s.work) && i < pos+2 && isASCIIDigit(s.work[i]) {
		i++
	}
	return i > pos && strings.ContainsRune("點点時时:：", s.at(i))
}

// fractionUnitFollows [F1214-34] 後面（可隔空白）第一個字是 slashFractionUnits 的字.
func (s *dayScan) fractionUnitFollows(end int) bool {
	i := end
	for i < len(s.work) && unicode.IsSpace(s.work[i]) {
		i++
	}
	if i >= len(s.work) || !strings.ContainsRune(slashFractionUnits, s.work[i]) {
		return false
	}
	rest := string(s.work[i:min(i+2, len(s.work))])
	for _, w := range slashFractionNotUnitWords { // [F1214-50] 「3/4盤點」的「盤」是詞的一部分，不是份量
		if rest != w {
			continue
		}
		if (w == "盤點" || w == "盤点") && s.at(i+2) == '心' { // 「盤點心」是一盤點心，仍算份量
			continue
		}
		return false
	}
	return true
}

// slashUnitFollows M/D 後面（可隔空白）是單位，或緊接數字或 /（5/30/10 是比值，不是日期）.
// frac = 真分數（分子 < 分母且分母個位數）：單字單位後面接漢字時，只有真分數才算份量 [F1215-23].
func (s *dayScan) slashUnitFollows(end int, frac bool) bool {
	if next := s.at(end); isASCIIDigit(next) || next == '/' || next == '／' {
		return true
	}
	i := end
	for i < len(s.work) && unicode.IsSpace(s.work[i]) {
		i++
	}
	if i >= len(s.work) {
		return false
	}
	rest := string(s.work[i:])
	for _, w := range slashUnitWords {
		if strings.HasPrefix(rest, w) {
			return true
		}
	}
	if !strings.ContainsRune(slashUnitChars, s.work[i]) {
		return false
	}
	next := s.at(i + 1)
	if s.work[i] == '下' && strings.ContainsRune("午班課週周星禮個", next) { // 「12/10 下午跑步」「12/10 下班後」不是單位
		return false
	}
	return frac || !unicode.Is(unicode.Han, next) // [F1215-23] 12/10公園、12/13 下雨、12/10包場：單位字是詞的開頭
}

// properFraction [F1215-23] 分子 < 分母且分母個位數（1/2、3/4）：份量寫法；12/10 這種不是.
func properFraction(mo, d int) bool { return mo < d && d <= 9 }

// fracWordAmbiguous [F1215-42] 真分數 M/D 後面（可隔空白）是單字單位字、再緊接漢字（1/5下雨、2/9杯麵、1/2碗飯）：
// 字形分不出是日期還是份量（決策 0e1f1a54）. 只看 slashUnitChars；食物量詞 slashFractionUnits（1/2根香蕉、3/4盤炒飯）
// 照 [F1214-34] 一律是份量. 單位字後面不是漢字（1/2碗）、整詞單位（1/2 小時）、「下午 / 下班」都不算.
func (s *dayScan) fracWordAmbiguous(end int) bool {
	i := end
	for i < len(s.work) && unicode.IsSpace(s.work[i]) {
		i++
	}
	if i >= len(s.work) || !strings.ContainsRune(slashUnitChars, s.work[i]) || !unicode.Is(unicode.Han, s.at(i+1)) {
		return false
	}
	return s.work[i] != '下' || !strings.ContainsRune("午班課週周星禮個", s.at(i+1))
}

// mentionCalendar [F1215-42] mo/d 換得出、而且落在可補記的窗口內（含 -DayWindow）→ 記成句中提到的日子（按鈕排最前）.
func (s *dayScan) mentionCalendar(mo, d int) bool {
	off, ok := s.civilOffset(mo, d)
	if !ok || tooOldOffset(off) {
		return false
	}
	s.mentioned = append(s.mentioned, off)
	return true
}

// slashRangeTail [F1215-43][F1215-49] M/D 後面緊接一段以上「/ 或 ／ + 1-2 位數」、每段都比 D 大（12/9／10、12/9/10/11、兩位年 12/9/99）：
// 後半截省略月份的範圍或兩位年（決策 0e1f1a54 ②、9a830f41）；回傳結尾與各段的數. 任一段不合就整串不算：3 位數以上（12/9/2026）、
// 比 D 小（比值：配速 5/30/10/5）；最後一段後面接 . - 或份量 / 組數單位（3組 8/10/12/14下、8/10/12公斤）也不算.
func (s *dayScan) slashRangeTail(pos, d int) (end int, days []int, ok bool) {
	end = pos
	for r := s.at(end); r == '/' || r == '／'; r = s.at(end) {
		e := end + 1
		for e < len(s.work) && e < end+3 && isASCIIDigit(s.work[e]) {
			e++
		}
		n, okN := asciiNumber(string(s.work[end+1 : e]))
		if e == end+1 || isASCIIDigit(s.at(e)) || !okN || n <= d {
			return 0, nil, false
		}
		days, end = append(days, n), e
	}
	if len(days) == 0 || strings.ContainsRune(".-－", s.at(end)) || s.slashUnitFollows(end, false) {
		return 0, nil, false
	}
	return end, days, true
}

// scanFutureNotes 「下週…」「下個月」：句尾的記成 fragTail（沒有其他日期時才算未來）；句中的是未來附註，
// 吃掉但不當日期也不當線索（「預計下週六日跑步」不會被「六日」誤判）.
func (s *dayScan) scanFutureNotes() {
	s.find(reFutureNote, func(m []int) (int, rune) {
		if m[0] == s.tailStart {
			s.add(fragTail, m[0], m[1], 0)
		} else {
			s.weekNotes = append(s.weekNotes, m[0])
		}
		return m[1], fillExcl
	})
}

// scanWeekPhrases 週別寫法：上週X / 這週X（標準）、上上週X / 上週 / 上週末 / 上週六日 / 單獨週X / 週末（線索，並留下候選用的週別）.
func (s *dayScan) scanWeekPhrases() {
	s.find(reWeekPhrase, func(m []int) (int, rune) {
		prefix, suffix := s.sub(m, 1), s.sub(m, 2)
		suffixStart := m[1]
		if m[4] >= 0 {
			suffixStart = m[4]
		}
		weekend := suffix == "末" || len([]rune(suffix)) > 1 // 末 或 六日 / 六、日 / 六天
		switch prefix {
		case "上上":
			s.prevWeek, s.prevWkend = s.prevWeek || !weekend, s.prevWkend || weekend
			return s.clue(m[0], m[1])
		case "上":
			return s.lastWeekPhrase(m, suffix, suffixStart, weekend)
		case "":
			if suffix == "" { // 單獨的「週」不是日期（一週前由 C1 吃）
				return -1, 0
			}
			if weekend {
				s.bareWkend = true
			} else {
				s.weekdays = append(s.weekdays, weekdayFromCh(suffix))
				if end := s.weekdayListEnd(m[1]); end > m[1] { // [F1215-21] 週一、三：列舉的每一天都是候選
					s.weekdays = append(s.weekdays, s.listWeekdays(m[1], end)...)
					for _, wd := range append([]int{weekdayFromCh(suffix)}, s.listWeekdays(m[1], end)...) { // [F1215-37] 最近一次排最前
						off := wd - s.todayIdx
						if off > 0 {
							off -= 7
						}
						s.mentioned = append(s.mentioned, off)
					}
					return s.clue(m[0], end)
				}
			}
			return s.clue(m[0], m[1])
		}
		return s.thisWeekPhrase(m, suffix, suffixStart, weekend)
	})
}

// scanWeekDigits [F1215-28] 「週5」「星期3」「這週3」：阿拉伯數字寫星期 → 線索（不換算），候選照那個星期排.
// 後面緊接數字或 次 趟 遍 回 號 号 個 个 時是次數或編號，不算.
func (s *dayScan) scanWeekDigits() {
	s.find(reWeekDigit, func(m []int) (int, rune) {
		if next := s.at(m[1]); isNumRune(next) || strings.ContainsRune("次趟遍回號号個个", next) {
			return -1, 0
		}
		d := int(s.sub(m, 1)[0] - '0')
		s.weekdays = append(s.weekdays, (d+6)%7) // 1 = 週一 = 0 … 7 = 週日 = 6
		return s.clue(m[0], m[1])
	})
}

// weekdayListStop [F1215-21] 列舉星期字的後一字若是這些字，那個「星期字」其實是別的詞（四點、五公里、三組、六月、一小時…），不算列舉.
// [F1215-36] 「下」不在停字表：「三、四下午」的「下」接 午 班 課 週… 時是時段，照算列舉；只有「三、四下」這種次數寫法才停.
const weekdayListStop = "起點点分公組個个次趟號号月年天日小"

// weekdayListSeps [F1215-36][F1215-48] 列舉與範圍的分隔字：「、」與 跟 和 及 或 與（上週三跟四）、範圍字（上週三到五、三~五）、
// 斜線與逗號（上週三/四、上週三，四）；也可直接相連（上週三四）或只隔一個空白（上週三 四），見 weekdayListStep（決策 987d1248 ①）.
const weekdayListSeps = "、跟和及或與与，," + rangeSeparators + "/／"

// weekdayListStep [F1215-21][F1215-36][F1215-48] pos 起是不是「（一個空白）（分隔字）（一個空白）+ 列舉星期字」（一二三四五六日單字；
// 不含「天」，「、天氣」不是列舉），且該字的下一個字不是數字、也不是停字；是 → 回這一步的長度，不是 → 0.
func (s *dayScan) weekdayListStep(pos int) int {
	i := s.skipOneSpace(pos)
	if strings.ContainsRune(weekdayListSeps, s.at(i)) {
		i = s.skipOneSpace(i + 1)
	}
	if !strings.ContainsRune("一二三四五六日", s.at(i)) {
		return 0
	}
	next := s.at(i + 1)
	// 下一個字是數字就不是星期字（三四十分鐘）；但它自己又是直接相連的列舉星期字（上週三四五）就照算列舉.
	if isNumRune(next) && !s.weekdayRunOK(i+1) || strings.ContainsRune(weekdayListStop, next) {
		return 0
	}
	if next == '下' && !strings.ContainsRune("午班課週周星禮個", s.at(i+2)) { // 「三、四下」是次數
		return 0
	}
	return i + 1 - pos
}

// maxWeekdayRun [F1215-51][F1215-55] 直接相連的列舉星期字最多往後看幾個：一週只有 7 天，再長的連寫是亂打 ——
// 列舉星期字後面再直接相連 ≤ 8 個時與逐步判斷相同，≥ 9 個算列舉反問（串尾接停字或接數字都一樣）.
const maxWeekdayRun = 7

// weekdayRunOK [F1215-51] p 起直接相連的星期字（上週三四五 的「四五」）能不能整串算列舉：往後走到串尾，
// 串尾的下一字不是停字、也不是「下」開頭的次數才算（三四十分鐘、三五點 不算）. 不遞迴、最多看 maxWeekdayRun 個字 ——
// 超長連寫（上週三 + 幾千個三）每一步都只看固定長度，不會變平方時間；超過上限一律算列舉（反問，決策 987d1248 ②）.
func (s *dayScan) weekdayRunOK(p int) bool {
	for range maxWeekdayRun {
		if !strings.ContainsRune("一二三四五六日", s.at(p)) {
			return false
		}
		next := s.at(p + 1)
		if !isNumRune(next) {
			return !strings.ContainsRune(weekdayListStop, next) &&
				(next != '下' || strings.ContainsRune("午班課週周星禮個", s.at(p+2)))
		}
		p++
	}
	return strings.ContainsRune("一二三四五六日", s.at(p)) // [F1215-56] 走滿上限還在星期字上 = 串比上限長；停在數字上就跟下一圈一樣不算
}

// skipOneSpace [F1215-48] pos 是半形或全形空白就跳過那一個.
func (s *dayScan) skipOneSpace(pos int) int {
	if r := s.at(pos); r == ' ' || r == '\u3000' {
		return pos + 1
	}
	return pos
}

// weekdayListEnd [F1215-21] 從 pos 起連續列舉的結尾位置；沒有列舉回 pos.
func (s *dayScan) weekdayListEnd(pos int) int {
	end := pos
	for step := s.weekdayListStep(end); step > 0; step = s.weekdayListStep(end) {
		end += step
	}
	return end
}

// listWeekdays [F1215-21] [from,to) 內列舉的星期字（週一 = 0 … 週日 = 6）.
func (s *dayScan) listWeekdays(from, to int) []int {
	var out []int
	for i := from; i < to; {
		step := s.weekdayListStep(i)
		if step == 0 {
			break
		}
		out = append(out, weekdayFromCh(string(s.work[i+step-1]))) // 每一步的最後一個字就是星期字
		i += step
	}
	return out
}

// clue 把 [start,end) 登記成線索片段.
func (s *dayScan) clue(start, end int) (consumedEnd int, fill rune) {
	s.add(fragClue, start, end, 0)
	return end, fillClue
}

// lastWeekPhrase 「上週…」：上週三（標準，週一為一週之始）；上週 / 上週末 / 上週六日 是線索；
// 「上週三次」是頻率、「上週五日」的「五日」是數字接日，都只把「上週」當線索，後面的字交給其他規則.
func (s *dayScan) lastWeekPhrase(m []int, suffix string, suffixStart int, weekend bool) (consumedEnd int, fill rune) {
	switch {
	case suffix == "":
		s.lastWeek = true
		return s.clue(m[0], m[1])
	case weekend: // [F1215-15] 上週末 / 上週六、日 / 上週六日：週末對，不是單一天
		s.lastWkend = true
		return s.clue(m[0], m[1])
	case s.at(m[1]) == '次' && isNumberWeekday(suffix), s.numberThenDay(m, suffix):
		s.lastWeek = true
		return s.clue(m[0], suffixStart)
	case s.weekdayListEnd(m[1]) > m[1]: // [F1215-21] 上週三、四：列舉不是單一天，整段當線索
		s.lastWeek = true
		end := s.weekdayListEnd(m[1])
		for _, wd := range append([]int{weekdayFromCh(suffix)}, s.listWeekdays(m[1], end)...) { // [F1215-37] 提到的那幾天排按鈕最前
			s.mentioned = append(s.mentioned, -s.todayIdx-7+wd)
		}
		return s.clue(m[0], end)
	}
	s.add(fragStd, m[0], m[1], -s.todayIdx-7+weekdayFromCh(suffix)) // [F1215-01] S6
	return m[1], fillStd
}

// isNumberWeekday 星期字尾是一二三四五六（同時是數字字）；日 天 末 不是.
func isNumberWeekday(suffix string) bool {
	rs := []rune(suffix)
	return len(rs) == 1 && strings.ContainsRune("一二三四五六", rs[0])
}

// numberThenDay 星期字是一二三四五六而後面緊接「日」（這週三日、上週五日）：那是「三日」「五日」數字接日，交給 C1.
func (s *dayScan) numberThenDay(m []int, suffix string) bool {
	return isNumberWeekday(suffix) && s.at(m[1]) == '日'
}

// thisWeekPhrase 「這週…」「本週…」：這週X（標準；offset > 0 是未來）；這週末（週一到五是未來、週六日當天方向不明）；
// 「這週三次」是頻率（排除，這週不是日期）；單獨「這週」不是日期.
func (s *dayScan) thisWeekPhrase(m []int, suffix string, suffixStart int, weekend bool) (consumedEnd int, fill rune) {
	switch {
	case suffix == "":
		return -1, 0
	case weekend:
		if s.todayIdx <= 4 { // 本週六日都還沒到
			s.add(fragFuture, m[0], m[1], 0)
			return m[1], fillStd
		}
		s.thisWkend = true
		return s.clue(m[0], m[1])
	case strings.ContainsRune("次趟遍回", s.at(m[1])) && isNumberWeekday(suffix): // [F1215-07] E3 這週三次
		return suffixStart, fillExcl
	case s.numberThenDay(m, suffix):
		return -1, 0
	}
	off := weekdayFromCh(suffix) - s.todayIdx
	if end := s.weekdayListEnd(m[1]); end > m[1] { // [F1215-21] 這週一、二：列舉不是單一天
		days := append([]int{weekdayFromCh(suffix)}, s.listWeekdays(m[1], end)...)
		past := false
		for _, wd := range days {
			if wd-s.todayIdx <= 0 {
				past = true
				s.mentioned = append(s.mentioned, wd-s.todayIdx)
			}
		}
		if !past { // 這週五、六（今天週一）：整段都還沒到 = 未來標記（決策 75e03ffc ①）
			s.add(fragFuture, m[0], end, 0)
			return end, fillStd
		}
		// [F1215-34] 這週五、一：有一天是今天或過去 → 整段反問（換字序結果相同）
		s.weekdays = append(s.weekdays, days...)
		return s.clue(m[0], end)
	}
	if off > 0 { // [F1215-01] S7
		s.add(fragFuture, m[0], m[1], 0)
	} else {
		s.add(fragStd, m[0], m[1], off)
	}
	return m[1], fillStd
}

// scanClueAgo [F1215-05] C1 帶「前」的線索（幾天前、兩週前、半年多前、三天以前）：整段一起吃，免得後面的「前晚」被拆出來當前天.
func (s *dayScan) scanClueAgo() {
	s.find(reClueAgo, func(m []int) (int, rune) { return s.clue(m[0], m[1]) })
}

// rangeSeparators [F1215-14] C7①：標準寫法前面緊貼這些字是範圍（三到四天前、3~4天前）.
// [F1215-35] 加全形 ～ 與 - － —（3-4天前、3～4天前）.
const rangeSeparators = "到~〜至～-－—"

// rangeNumberSeparators [F1215-35] 只在前一字是數字時才算範圍的分隔字（3或4天前、3,4天前、3/4天前）；
// 前一字是另一個日期的結尾時不算（昨天和今天 = 兩個日期，照 T4 請分開傳）.
const rangeNumberSeparators = "或和跟及與与,，/／"

// applyRangeRule [F1215-14] C7① 範圍：標準寫法前面緊貼 到 ~ 〜 至（且分隔字前一字是數字或另一個日期片段的結尾 [F1215-22]），
// 或緊貼「、」且「、」前一字是數字 → 該片段不算標準，連同分隔字一起成為線索.
func (s *dayScan) applyRangeRule() {
	for i := range s.frags {
		f := &s.frags[i]
		if f.kind != fragStd || f.start == 0 {
			continue
		}
		switch p := s.orig[f.start-1]; {
		// [F1215-22] 分隔字前一字是數字或另一個日期片段的結尾才算範圍；「改到12/5」「跑到三天前」的「到」前面是動詞.
		// f.start >= 2 守句首（分隔字前面沒有字 = 不是範圍，也不越界）.
		case strings.ContainsRune(rangeSeparators, p) && f.start >= 2 && (isNumRune(s.orig[f.start-2]) || s.fragEndsAt(f.start-1)):
		// [F1215-14] 三、四天前：「、」前一字是數字；「12/1、12/2」的「、」前是另一個日期的結尾，是列舉不是範圍.
		case p == '、' && f.start >= 2 && isNumRune(s.orig[f.start-2]) && !s.fragEndsAt(f.start-1):
		case strings.ContainsRune(rangeNumberSeparators, p) && f.start >= 2 && isNumRune(s.orig[f.start-2]): // [F1215-35]
		default:
			continue
		}
		s.mentioned = append(s.mentioned, f.offset) // [F1215-37]
		f.kind, f.start = fragClue, f.start-1
	}
	s.applyRangeTail()
}

// applyRangeTail [F1215-35] 月日標準寫法後面緊接 分隔字 + 數字（12/9~10、12/9-10、12/9、10、12/9到10）：後半截省略月份的範圍 → 線索，
// 兩端都記成提到的日子.
func (s *dayScan) applyRangeTail() {
	for i := range s.frags {
		f := &s.frags[i]
		if f.kind != fragStd || !strings.ContainsAny(string(s.orig[f.start:f.end]), "/／月") {
			continue
		}
		p := f.end
		if p+1 >= len(s.orig) || !strings.ContainsRune(rangeSeparators+"、", s.orig[p]) || !isNumRune(s.orig[p+1]) {
			continue
		}
		end := p + 1
		for end < len(s.orig) && isASCIIDigit(s.orig[end]) {
			end++
		}
		if end < len(s.orig) && strings.ContainsRune("/／月.-－", s.orig[end]) { // 12/1、12/2 是兩個完整日期（列舉），不是範圍
			continue
		}
		s.mentioned = append(s.mentioned, f.offset)
		if d, ok := asciiNumber(string(s.orig[p+1 : end])); ok {
			if off2, ok2 := s.civilOffset(s.monthOfOffset(f.offset), d); ok2 {
				s.mentioned = append(s.mentioned, off2)
			}
		}
		f.kind, f.end = fragClue, end
	}
}

// monthOfOffset offset 那天的月份.
func (s *dayScan) monthOfOffset(off int) int { return int(s.today.AddDate(0, 0, off).Month()) }

// fragEndsAt 有沒有片段剛好在 pos（rune 位置，不含）結束.
func (s *dayScan) fragEndsAt(pos int) bool {
	for _, g := range s.frags {
		if g.end == pos {
			return true
		}
	}
	return false
}

// scanClues 日期線索（決策 87d0b240；只算過去或方向不明的字，未來字不是線索）：年份字 C5、無數字過去說法 C6、
// 「前 / 以前 / 上」接時間字 C2、數字接天日號週月年 C1；單獨星期字 C3 與週別在 scanWeekPhrases，C4 在 scanBadFormats，C7 在 applyRangeRule 與 lastWeekPhrase.
func (s *dayScan) scanClues() {
	for _, re := range []*regexp.Regexp{reClueYear, reClueNoNumber, reClueFront, reClueNumber} {
		s.find(re, func(m []int) (int, rune) { return s.clue(m[0], m[1]) })
	}
}

// scanThisPeriod [F1225-62] 「這週 / 本週 / 這個月」沒說哪一天 → 線索（反問），今天排按鈕第一顆.
// 句中已有標準日期、未來標記、句尾下週類或「第 N 次」時不加，結果照原本規則.
func (s *dayScan) scanThisPeriod() {
	if len(s.stdOffsets()) > 0 || s.hasFuture() || s.tail || reNthTime.MatchString(string(s.orig)) {
		return
	}
	s.find(reThisPeriod, func(m []int) (int, rune) {
		if !s.periodUnnamed(m[1]) {
			return -1, 0
		}
		s.mentioned = append([]int{0}, s.mentioned...)
		s.fracQty = false // 今天已經排第一顆，不用再為份量分數補「今天」
		return s.clue(m[0], m[1])
	})
}

// periodUnnamed 「這週 / 這個月」後一個字（看原文，work 上的字可能已被占位字蓋過）沒有把它變成別的詞：
// 週期、週邊不是時間；週後面接星期字（這週三、這週末）照週別規則.
func (s *dayScan) periodUnnamed(end int) bool {
	if end >= len(s.orig) {
		return true
	}
	if strings.ContainsRune("期邊边", s.orig[end]) {
		return false
	}
	return s.orig[end-1] == '月' || !strings.ContainsRune("一二三四五六日天末", s.orig[end])
}

// stdOffsets 標準寫法片段的 offset（含太舊的），掃描順序.
func (s *dayScan) stdOffsets() []int {
	var out []int
	for _, f := range s.frags {
		if f.kind == fragStd {
			out = append(out, f.offset)
		}
	}
	return out
}

func (s *dayScan) hasKind(kind dayFragKind) bool {
	for _, f := range s.frags {
		if f.kind == kind {
			return true
		}
	}
	return false
}

// hasFuture [F1215-32] 句子帶未來標記（明天跑步、跑步 明天、這週五跑步）；句中附註（isNote）不算.
func (s *dayScan) hasFuture() bool {
	for _, f := range s.frags {
		if f.kind == fragFuture && !s.isNote(f) {
			return true
		}
	}
	return false
}

// isNote [F1215-47] 句中的未來附註：不在句尾，而且前面已經有今天或過去的標準日期（錨點）——
// user 定案 10c4920c A1 的附註前提是「標準日期旁邊」：「今天跑步30分鐘 明天休息」記今天（75e03ffc ②）；
// 沒有錨點（「跑步30分鐘 明天早上」「那明天跑步」「跑步 30 分鐘，明天繼續」）照舊是整句的日期 = 未來.
func (s *dayScan) isNote(f dayFrag) bool {
	return f.kind == fragFuture && !s.atTail(f.end) && s.anchoredBefore(f.start)
}

// anchoredBefore [F1215-47] pos 前面有標準日期（標準寫法一律是今天或過去：月日取不晚於今天，未來說法是 fragFuture）.
func (s *dayScan) anchoredBefore(pos int) bool {
	for _, g := range s.frags {
		if g.kind == fragStd && g.end <= pos {
			return true
		}
	}
	return false
}

// SplitAtFuture [F1215-46] 第一個不在句尾、前面還有字的未來字把句子切開：回傳它前面那段（去掉尾端空白與標點）、有沒有切點、
// 切點前面有沒有今天或過去的標準日期（anchored = 它是句中附註）. 沒有切點 → 原句、false、false.
func SplitAtFuture(text string, now time.Time) (before string, found, anchored bool) {
	s := scanDays(text, now)
	for _, f := range s.frags { // frags 依起點排序：第一個命中的就是最前面的
		if f.kind != fragFuture || s.atTail(f.end) {
			continue
		}
		before = s.trimmedBefore(f.start)
		if before == "" { // 句首的未來字是整句的日期
			break
		}
		return before, true, s.anchoredBefore(f.start)
	}
	return text, false, false
}

// SplitAtWeekNote [F1215-46] 第一個句中「下週X / 下個月10號」附註（前面有字、不在句尾）之前那段；沒有回原句與 false.
// 這種附註照 F1211-10 / ea8ee93a ② 不影響日期、後面的內容可能才是做完的事（前幾天 下週要比賽 跑步 30分鐘），所以只給呼叫端在
// 「前面那段自己就記得起來」時拿來切掉後段（昨天跑步30分鐘 下週三跑5公里）.
func SplitAtWeekNote(text string, now time.Time) (string, bool) {
	s := scanDays(text, now)
	for _, pos := range s.weekNotes {
		if before := s.trimmedBefore(pos); before != "" {
			return before, true
		}
	}
	return text, false
}

// trimmedBefore [F1215-46] pos 之前的原句，去掉尾端空白與標點.
func (s *dayScan) trimmedBefore(pos int) string {
	return strings.TrimRightFunc(string(s.orig[:pos]), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
}

// DonePart [F1215-46] 只記做完的那段（決策 2a70fb42 ②）：句中附註（isNote）之前那段與 true；附註之後是還沒做的事，不拿去記.
// 沒有句中附註 → 原句與 false.
func DonePart(text string, now time.Time) (string, bool) {
	if before, found, anchored := SplitAtFuture(text, now); found && anchored {
		return before, true
	}
	return text, false
}

// atTail [F1215-32] pos 之後只有空白或標點：句尾.
func (s *dayScan) atTail(pos int) bool {
	for _, r := range s.orig[pos:] {
		if !unicode.IsSpace(r) && !unicode.IsPunct(r) {
			return false
		}
	}
	return true
}
func (s *dayScan) hasClue() bool { return s.hasKind(fragClue) }

func tooOldOffset(off int) bool { return off < -DayWindow } // [F1215-04] 14 天窗口：-14 含在內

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

// decide 把掃描結果收斂成 (offset, status)；優先序（句首下週類在 ParseDayAt 最先判）：
// 兩個以上不同日期 / 日期 + 未來標記 > 太舊 > 線索反問 > 只有未來 > 一個日期 > 無.
func (s *dayScan) decide() (int, DayStatus) {
	dates := distinctInts(s.stdOffsets()) // [F1215-08] 不同日期 = 不同 offset；同一天寫兩種算 1 個
	switch {
	case len(dates) > 1, len(dates) == 1 && s.hasFuture():
		return 0, DayConflict
	case len(dates) == 1 && tooOldOffset(dates[0]): // [F1215-09] 講死了一天（太舊）就不再問
		return 0, DayUnsupported
	case s.unclearDay >= 0 && s.hasKind(fragFuture), s.planWithAmount(): // 做過的和之後的在同一句：記下去會把之後的事也記成做完，請使用者分開傳
		return 0, DayConflict
	case s.hasClue(): // [F1215-06] 標準日期旁邊還有過去 / 方向不明的線索也反問（不默默丟掉第二個日期）
		return 0, DayVague
	case len(dates) == 0 && (s.hasFuture() || s.tail):
		return 0, DayFuture
	case len(dates) == 1:
		return dates[0], DayOK
	default:
		return 0, DayNone
	}
}

// zhNumber 解析 1-99 的阿拉伯或中文數字（十、十二、二十一、兩）；認不得回 -1.
func zhNumber(s string) int {
	digit := map[rune]int{'一': 1, '二': 2, '兩': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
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

// notWord 空白或標點.
func notWord(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) }

// recordStart 句首是「下週…」時，後面第一個講到今天 / 昨天 / 前天的位置（讀法不明的「前天」要和前面隔著空白或標點）；沒有 → 句長.
func (s *dayScan) recordStart() int {
	start := len(s.orig)
	text := string(s.orig)
	if loc := thisMorning.FindStringIndex(text); loc != nil {
		start = utf8.RuneCountInString(text[:loc[0]])
	}
	for _, f := range s.frags {
		if f.kind == fragStd && f.start < start && plainDayWord.MatchString(string(s.orig[f.start:f.end])) {
			start = f.start
		}
	}
	if s.unclearDay >= 0 && slices.ContainsFunc(s.orig[:s.unclearDay], notWord) {
		start = min(start, s.unclearDay)
	}
	return start
}

// planHead [F1224-32] 句首是「下週…」而且整句是計畫. 例外：後面有今天 / 昨天 / 前天這類日詞，而且從第一個日詞到句尾有紀錄訊號
// （「下週的比賽 我今天跑步30分鐘」）→ 「下週」只是附註，照那天判.
func (s *dayScan) planHead(text string) bool {
	if !nextPeriodHead.MatchString(text) {
		return false
	}
	start := s.recordStart()
	// [F1224-51] 「下週的今天」說的是下週，不是今天.
	return nextPeriodOnly.MatchString(string(s.orig[:start])) || !HasRecordSignal(string(s.orig[start:]))
}

// planWithAmount 句首「下週…」那段自己就有量（下週比賽10公里 我昨天跑步30分鐘）：整句記會把下週的量也記成做完.
func (s *dayScan) planWithAmount() bool {
	if !nextPeriodHead.MatchString(string(s.orig)) {
		return false
	}
	head := string(s.orig[:s.recordStart()])
	return HasRecordSignal(head) || strengthWeightRe.MatchString(normalize(head)) // 只寫重量的也算（下週挑戰硬舉100公斤 昨天深蹲5組）
}

// ParseDayAt [F1214-15] 以 now 當今天決定一句話的日期（台北日界）.
//   - 標準寫法說得出哪一天且在今天往前 14 天內（含 -14）→ (offset, DayOK)；更早 → DayUnsupported。
//   - 句子裡有標準寫法以外、過去或方向不明的日期線索（含標準日期旁邊的線索）→ DayVague（反問）；一句兩個不同日期 → DayConflict。
//   - 未來日、句首「下週…」→ DayFuture（後面寫了今天 / 昨天 / 前天又有量的除外，見 planHead）；句尾的「下週…」只在沒有任何日期時才算；句中的「下週…」是附註，不影響.
func ParseDayAt(text string, now time.Time) (offset int, status DayStatus) {
	s := scanDays(text, now)
	if s.planHead(text) {
		return 0, DayFuture
	}
	return s.decide()
}

// BadDateFormat [F1214-42] 句子裡有亂打的日期寫法（C4：12-10、12.10、2026-12-10、12/10/2026）：askDayClarify 靠它加提示句.
// 判斷唯一來源是 scanDays.
func BadDateFormat(text string, now time.Time) bool { return scanDays(text, now).badFormat }

// ExplicitDaysAt [F1214-16] 句中所有標準寫法的 distinct offset（只留 -14..0），由舊到新；線索片段不貢獻日期.
func ExplicitDaysAt(text string, now time.Time) []int {
	var offsets []int
	for _, f := range scanDays(text, now).frags {
		if f.kind != fragStd { // [F1215-12] 線索（三天以前、上上週三）不是指名日
			continue
		}
		if f.offset >= -DayWindow && f.offset <= 0 {
			offsets = append(offsets, f.offset)
		}
	}
	out := distinctInts(offsets)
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

// DateOnlyAt [F1214-16] 整句（去頭尾空白與「，。！」）恰為一個標準寫法才 ok（「三天前」ok、「三天以前」是線索不 ok）.
func DateOnlyAt(text string, now time.Time) (offset int, ok bool) {
	t := strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("，。！", r) })
	if t == "" {
		return 0, false
	}
	s := scanDays(t, now)
	if len(s.frags) != 1 || s.frags[0].kind != fragStd || s.frags[0].start != 0 || s.frags[0].end != len(s.orig) {
		return 0, false
	}
	return s.frags[0].offset, true
}

// ReplaceDateWords [F1215-10] 反問卡按了日期之後，把原句接回成乾淨的一句：原句第一個日期片段換成 date（前後各補一個半形空白），
// 其餘日期片段（標準寫法、未來標記、線索、句尾下週類）全部刪掉再收斂空白；閒聊排除片段與句中未來附註原樣保留.
// 接回句因此只有一個標準日期、沒有線索，ParseDayAt 必回 (該日, DayOK)，不會再出第二張卡.
// 與 scanDays 共用片段位置（同一個來源），NEVER 在別處另抄比對規則；原句沒有任何日期片段時退回「原句 + 空白 + date」.
func ReplaceDateWords(text string, now time.Time, date string) string {
	s := scanDays(text, now)
	if off, ok := DateOnlyAt(date, now); ok {
		if q, changed := s.fracAsQuantity(off); changed { // [F1215-42] 按的不是那個分數的日子 = 它是份量：改寫成「2分之1」保留，再接回
			return ReplaceDateWords(q, now, date)
		}
	}
	var b strings.Builder
	last, first := 0, true
	for _, f := range s.frags {
		if f.kind&replaceableFrags == 0 || f.start < last {
			continue
		}
		b.WriteString(string(s.orig[last:f.start]))
		if first {
			b.WriteString(" " + date + " ")
		} else {
			b.WriteString(" ")
		}
		first, last = false, f.end
	}
	if first {
		return text + " " + date
	}
	b.WriteString(string(s.orig[last:]))
	out := collapseSpaces(b.String())
	// [F1215-24] 接回後自驗：按鈕日期 date 本身換得出 off，接回句卻不是 (off, DayOK)（被別的規則吃掉或又冒出線索）→
	// 改成「date，」開頭、刪掉所有日期片段的句子；[F1215-50] 刪完殘字又黏成新線索（「31前幾天週三」刪完剩「31 週」）→
	// 對接回句再刪一次片段，最多兩次；仍不成立就回原接法（不比原本更差）.
	if off, ok := DateOnlyAt(date, now); ok {
		if got, st := ParseDayAt(out, now); got != off || st != DayOK {
			alt := collapseSpaces(date + "，" + stripFrags(s))
			for range 2 {
				if got2, st2 := ParseDayAt(alt, now); got2 == off && st2 == DayOK {
					return alt
				}
				alt = collapseSpaces(date + "，" + stripFrags(scanDays(alt, now)))
			}
		}
	}
	return out
}

// stripFrags [F1215-24] 原句刪掉所有可替換的日期片段（ReplaceDateWords 的備援接法用）.
// fracAsQuantity [F1215-42] 分不出日期還是份量的真分數片段，按下的日子 off 不是它自己的日子 → 使用者說它是份量：
// 原句把「1/2」改寫成「2分之1」（份量不丟、也不會再被當日期）；沒有要改寫的片段回 false（呼叫端照原句接回，不遞迴）.
func (s *dayScan) fracAsQuantity(off int) (string, bool) {
	var b strings.Builder
	last, changed := 0, false
	for _, f := range s.frags {
		if f.fracMo == 0 {
			continue
		}
		if own, ok := s.civilOffset(f.fracMo, f.fracD); ok && own == off {
			continue
		}
		b.WriteString(string(s.orig[last:f.start]))
		b.WriteString(strconv.Itoa(f.fracD))
		b.WriteString("分之")
		b.WriteString(strconv.Itoa(f.fracMo))
		last, changed = f.end, true
	}
	if !changed {
		return "", false
	}
	b.WriteString(string(s.orig[last:]))
	return b.String(), true
}

func stripFrags(s *dayScan) string {
	var b strings.Builder
	last := 0
	for _, f := range s.frags {
		if f.kind&replaceableFrags == 0 || f.start < last {
			continue
		}
		b.WriteString(string(s.orig[last:f.start]))
		b.WriteString(" ")
		last = f.end
	}
	b.WriteString(string(s.orig[last:]))
	return b.String()
}

// collapseSpaces 連續空白（含全形）收斂成一個半形空白，去頭尾.
func collapseSpaces(in string) string {
	var b strings.Builder
	pendingSpace := false
	for _, r := range in {
		if unicode.IsSpace(r) {
			pendingSpace = b.Len() > 0
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// DayCandidatesAt [F1214-16] DayVague 句子的反問卡候選 offset（最多 12 個）；不是 DayVague → nil.
func DayCandidatesAt(text string, now time.Time) []int {
	s := scanDays(text, now)
	if s.planHead(text) {
		return nil
	}
	if _, st := s.decide(); st != DayVague {
		return nil
	}
	week := s.weekCandidates()
	other := s.otherCandidates()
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
	out = s.mentionedFirst(out) // [F1215-37]
	if s.fracQty {              // [F1215-42] 1/2 碗飯：那個分數多半是份量、日子是今天 → 「今天」排在句中日子後面
		out = insertAfterHead(out, 0, len(distinctInts(s.mentioned))) // [F1225-64] 同一天提兩次只算一顆
	}
	out = s.statedFirst(out) // [F1215-20]
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// mentionedFirst [F1215-37] 句中提到的日子（列舉的每一天、範圍兩端；決策 987d1248）在 14 天窗口內的，依句中順序排在按鈕最前面，其餘照舊.
// insertAfterHead [F1215-42] 把 v 放在 out 第 head 顆之後（已在就搬過去），head 超過長度就放最後.
func insertAfterHead(out []int, v, head int) []int {
	rest := make([]int, 0, len(out)+1)
	for _, o := range out {
		if o != v {
			rest = append(rest, o)
		}
	}
	head = min(head, len(rest))
	return append(append(append([]int{}, rest[:head]...), v), rest[head:]...)
}

func (s *dayScan) mentionedFirst(out []int) []int {
	var head []int
	seen := map[int]bool{}
	for _, o := range s.mentioned {
		if o >= -DayWindow && o <= 0 && !seen[o] {
			seen[o] = true
			head = append(head, o)
		}
	}
	if len(head) == 0 {
		return out
	}
	for _, o := range out {
		if !seen[o] {
			head = append(head, o)
		}
	}
	return head
}

// statedFirst [F1215-20] 「標準日期 + 線索」反問時，句中那個日期（在 14 天窗口內）排在按鈕第一顆；已在候選裡就移到第一顆，
// 不在就補在最前面，總數超過 12 時拿掉最後（最舊）一顆（SE-R3-03：不然使用者想選自己寫的那天卻沒有按鈕）.
func (s *dayScan) statedFirst(out []int) []int {
	dates := distinctInts(s.stdOffsets())
	if len(dates) != 1 || dates[0] < -DayWindow || dates[0] > 0 {
		return out
	}
	rest := make([]int, 0, len(out)+1)
	for _, o := range out {
		if o != dates[0] {
			rest = append(rest, o)
		}
	}
	return append([]int{dates[0]}, rest...)
}

// weekCandidates 上週 / 上週末 / 上上週 / 上上週末 對應的候選 offset（只留 -DayWindow..-1）.
func (s *dayScan) weekCandidates() []int {
	var week []int
	addWeek := func(back, from int) { // 區間一律到週日（6）
		monday := -s.todayIdx - 7*back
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
func (s *dayScan) otherCandidates() []int {
	var other []int
	for o := 0; o >= -DayWindow; o-- {
		idx := ((s.todayIdx+o)%7 + 7) % 7
		for _, w := range s.weekdays {
			if idx == w {
				other = append(other, o)
			}
		}
		if (s.bareWkend || s.thisWkend && o >= -s.todayIdx) && idx >= 5 {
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
