package fitness

import (
	"chatbot-go/internal/nutrition"
	"reflect"
	"strings"
	"testing"
	"time"
)

// dayAtMon 規格 AC 表的固定今天：2026-12-14（週一）12:00 台北.
var dayAtMon = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)

// dayAtSun 週日時鐘 2026-12-13（驗週一為一週之始）.
var dayAtSun = time.Date(2026, 12, 13, 12, 0, 0, 0, nutrition.Taipei)

type dayAtCase struct {
	name       string
	text       string
	now        time.Time
	wantOffset int
	wantStatus DayStatus
	skipOffset bool // 規格寫 (_,Status) 的列只比 status
}

func runDayAtCases(t *testing.T, cases []dayAtCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			now := tt.now
			if now.IsZero() {
				now = dayAtMon
			}
			off, st := ParseDayAt(tt.text, now)
			if st != tt.wantStatus || (!tt.skipOffset && off != tt.wantOffset) {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (%d, %d)", tt.text, off, st, tt.wantOffset, tt.wantStatus)
			}
		})
	}
}

// [F1214-15] AC-1：上週X（週一為一週之始）.
func TestParseDayAtLastWeekday(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上週三", text: "上週三跑步 30分鐘", wantOffset: -5, wantStatus: DayOK},
		{name: "上個星期五", text: "上個星期五跑步 30分鐘", wantOffset: -3, wantStatus: DayOK},
		{name: "上禮拜日", text: "上禮拜日跑步 30分鐘", wantOffset: -1, wantStatus: DayOK},
		{name: "上周天", text: "上周天跑步", wantOffset: -1, wantStatus: DayOK},
		{name: "Sunday clock 上週三 is 11 days back", text: "上週三跑步 30分鐘", now: dayAtSun, wantOffset: -11, wantStatus: DayOK},
	})
}

// [F1214-15] AC-2：大前天與明確月日.
func TestParseDayAtExplicitDates(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "大前天", text: "大前天跑步 30分鐘", wantOffset: -3, wantStatus: DayOK},
		{name: "12/10", text: "12/10 跑步 30分鐘", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10日", text: "12月10日跑步30分鐘", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10號", text: "12月10號 跑步", wantOffset: -4, wantStatus: DayOK},
		// [F1215-05] 87d0b240：YYYY/MM/DD 是亂打日期寫法（C4）、「2026年」是數字接年（C1），都反問，不再默默換算.
		{name: "2026/12/10", text: "2026/12/10 跑步", wantStatus: DayVague},
		{name: "2026年12月10日", text: "2026年12月10日跑步", wantStatus: DayVague},
	})
}

// [F1214-15] AC-2b：N 天前、N 週前、中文數字月日、這週X.
func TestParseDayAtDaysAgoAndChineseDates(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "三天前", text: "三天前跑步 30分鐘", wantOffset: -3, wantStatus: DayOK},
		{name: "3 天前", text: "3 天前 游泳 1 公里", wantOffset: -3, wantStatus: DayOK},
		{name: "十天前", text: "十天前跑步", wantOffset: -10, wantStatus: DayOK},
		{name: "兩天前", text: "兩天前跑步", wantOffset: -2, wantStatus: DayOK},
		{name: "十五天前 too old", text: "十五天前跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "十二月十日", text: "十二月十日跑步 30分鐘", wantOffset: -4, wantStatus: DayOK},
		{name: "12月十號", text: "12月十號 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "十二月十 缺尾字", text: "十二月十 跑步", wantStatus: DayVague}, // [F1215-02] 59231199：月日尾字必須有；「十二月」是數字接月（87d0b240）
		{name: "一週前", text: "一週前跑步", wantStatus: DayVague},        // [F1215-05] 87d0b240：標準寫法只有 N天前，N週前一律反問
		{name: "兩個禮拜前", text: "兩個禮拜前跑步", wantStatus: DayVague},    // [F1215-05] 同上
		{name: "這週一 is today", text: "這週一跑步", wantOffset: 0, wantStatus: DayOK},
		{name: "這週三 is future", text: "這週三跑步", wantOffset: 0, wantStatus: DayFuture},
		{name: "前兩天 is vague not N days ago", text: "前兩天跑步", wantOffset: 0, wantStatus: DayVague},
		{name: "幾天前 is vague", text: "幾天前跑步", wantOffset: 0, wantStatus: DayVague},
		{name: "十幾天前 is vague", text: "十幾天前跑步", wantOffset: 0, wantStatus: DayVague},
		{name: "十二月三十二日 does not exist", text: "十二月三十二日跑步", wantOffset: 0, wantStatus: DayVague},
		// 「天前」緊接「晚」時，「前晚」不得搶在 N 天前之前被當成前天（[F1214-15] 明確日期先於日期字）.
		{name: "三天前晚餐", text: "三天前晚餐吃了火鍋", wantOffset: -3, wantStatus: DayOK},
		{name: "三天前晚上", text: "三天前晚上跑步 30分鐘", wantOffset: -3, wantStatus: DayOK},
		{name: "五天前晚餐", text: "五天前晚餐吃了火鍋", wantOffset: -5, wantStatus: DayOK},
		{name: "前晚 still is the day before yesterday", text: "前晚吃了火鍋", wantOffset: -2, wantStatus: DayOK},
		{name: "昨晚 still is yesterday", text: "昨晚跑步 30分鐘", wantOffset: -1, wantStatus: DayOK},
	})
}

// [F1214-15] AC-3：14 天邊界（含 -14）.
func TestParseDayAtWindowBoundary(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "11/30 is -14", text: "11/30 跑步 30分鐘", wantOffset: -14, wantStatus: DayOK},
		{name: "11/29 is -15", text: "11/29 跑步 30分鐘", wantStatus: DayUnsupported, skipOffset: true},
		{name: "12/14 is today", text: "12/14 跑步", wantOffset: 0, wantStatus: DayOK},
		{name: "上上週三 is a clue, not standard", text: "上上週三跑步", wantStatus: DayVague}, // [F1215-05] 59231199 ①：上上週X 不進標準寫法，一律反問
	})
}

// [F1214-15] AC-4：缺年份取不晚於今天的最近一次.
func TestParseDayAtYearInference(t *testing.T) {
	jan3 := time.Date(2027, 1, 3, 12, 0, 0, 0, nutrition.Taipei)
	runDayAtCases(t, []dayAtCase{
		{name: "12/20 on 12/14 is last year", text: "12/20 跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "12/30 on 1/3 is last year", text: "12/30 跑步 30分鐘", now: jan3, wantOffset: -4, wantStatus: DayOK},
		{name: "1/3 on 1/3 is today", text: "1/3 跑步", now: jan3, wantOffset: 0, wantStatus: DayOK},
	})
}

// [F1214-15] AC-5：1/2 小時這類不是日期；12/10 跑步仍是日期.
func TestParseDayAtSlashNotDate(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "half an hour", text: "跑步 1/2 小時", wantStatus: DayNone},
		{name: "half a bowl", text: "吃了 1/2 碗飯", wantStatus: DayNone},
		{name: "sets ratio", text: "深蹲 60公斤 10/3 組", wantStatus: DayNone},
		{name: "laps ratio", text: "跑步 5/10 圈", wantStatus: DayNone},
		{name: "decimal prefix", text: "1.12/10", wantStatus: DayNone},
		{name: "positive control 12/10", text: "12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "positive control with afternoon", text: "12/10 下午跑步", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1214-15] AC-6：沒說哪一天.
func TestParseDayAtVague(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上週", text: "上週跑步 30分鐘", wantStatus: DayVague},
		{name: "前幾天", text: "前幾天跑步 30分鐘", wantStatus: DayVague},
		{name: "上週末", text: "上週末跑步 30分鐘", wantStatus: DayVague},
		{name: "前陣子", text: "前陣子游泳 1 公里", wantStatus: DayVague},
		{name: "2/30", text: "2/30 跑步", wantStatus: DayVague},
		{name: "上週三 is not vague", text: "上週三跑步 30分鐘", wantOffset: -5, wantStatus: DayOK},
		// [F1215-05][F1215-06] 87d0b240 + 10c4920c A1：沒有標準寫法的「上個月」是線索（反問，不再回太舊）；標準日期旁邊的過去線索也反問.
		{name: "上個月 is a clue", text: "上個月跑步 30分鐘", wantStatus: DayVague},
		{name: "上週 with explicit date", text: "上週 12/10 跑步 30分鐘", wantStatus: DayVague},
		{name: "a past clue beside an explicit date asks", text: "前幾天 12/10 跑步", wantStatus: DayVague},
		{name: "上個月 beside today asks", text: "今天跑步，上個月我胖了", wantStatus: DayVague},
	})
}

// [F1214-15] AC-6：單獨星期字反問；每週三是習慣陳述.
func TestParseDayAtBareWeekdayIsVague(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "週三", text: "週三跑步 30分鐘", wantStatus: DayVague},
		{name: "星期天", text: "星期天游泳 1 公里", wantStatus: DayVague},
		{name: "禮拜六", text: "禮拜六 跑步", wantStatus: DayVague},
		{name: "週末", text: "週末跑步 30分鐘", wantStatus: DayVague},
		{name: "two bare weekdays", text: "週一到週五都跑步 30分鐘", wantStatus: DayVague},
		{name: "每週三 asks", text: "每週三跑步 30分鐘", wantStatus: DayVague}, // [F1215-05] 10c4920c A5：每週三不再特別排除，反問
		{name: "這週末 said on Saturday is vague", text: "這週末跑步 30分鐘", now: time.Date(2026, 12, 19, 12, 0, 0, 0, nutrition.Taipei), wantStatus: DayVague},
		{name: "這週末 said on Monday is future", text: "這週末跑步 30分鐘", wantStatus: DayFuture},
		{name: "週三 12/9 asks", text: "週三 12/9 跑步", wantStatus: DayVague}, // [F1215-06] 10c4920c A1：單獨週三是線索，標準日期旁邊的線索也反問
	})
}

// [F1214-15] AC-7：以解析後的日期計 distinct.
func TestParseDayAtConflictDistinctDates(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上週三 + 昨天", text: "上週三跑步 昨天游泳", wantStatus: DayConflict},
		{name: "12/10 + 12/11", text: "12/10 跑步 12/11 游泳", wantStatus: DayConflict},
		{name: "same day written twice", text: "昨天 12/13 跑步", wantOffset: -1, wantStatus: DayOK},
		{name: "昨天 12/10 differ", text: "昨天 12/10 跑步", wantStatus: DayConflict},
	})
}

// [F1214-15] AC-8：句尾的「下週…」輸給明確的今天/過去日期.
func TestParseDayNextPeriodTailLosesToExplicitDay(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "today + next week tail", text: "今天跑步 30分鐘，比賽在下週三。", wantOffset: 0, wantStatus: DayOK},
		{name: "yesterday + next weekend", text: "昨天跑步 30分鐘 比賽在下週末", wantOffset: -1, wantStatus: DayOK},
		{name: "today strength + next weekend", text: "今天深蹲 60公斤 5下 3組，比賽在下週末", wantOffset: 0, wantStatus: DayOK},
		{name: "tail alone is future", text: "跑步 30分鐘 下個禮拜", wantStatus: DayFuture},
	})
}

// [F1214-15] AC-8：「下個星期三」「下個禮拜」的「個」不能打斷句首判斷.
func TestParseDayNextGeHead(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "下個星期三", text: "下個星期三跑步 30分鐘", wantStatus: DayFuture},
		{name: "下個禮拜", text: "下個禮拜跑步 30分鐘", wantStatus: DayFuture},
		{name: "下週三 still future", text: "下週三跑步 30分鐘", wantStatus: DayFuture},
		{name: "下個月", text: "下個月跑步 30分鐘", wantStatus: DayFuture},
		{name: "note in the middle is not a date", text: "跑步 30分鐘 下週要比賽", wantStatus: DayNone},
	})
}

// [F1214-16] 句中明確日期.
func TestExplicitDaysAt(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []int
	}{
		{"two dates", "把 12/3 的跑步改到 12/5", []int{-11, -9}},
		{"same day twice", "昨天 12/13 跑步", []int{-1}},
		{"last week without weekday", "上週跑步", nil},
		{"front days", "前幾天", nil},
		{"bare weekday", "週三跑步", nil},
		{"tomorrow", "明天跑步", nil},
		{"no date", "跑步 30分鐘", nil},
		{"older than 14 days", "11/20 跑步", nil},
		{"this week future", "這週三跑步", nil},
		{"this week today", "這週一跑步", []int{0}},
		{"days ago before 晚餐", "把三天前晚餐刪掉", []int{-3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExplicitDaysAt(tt.text, dayAtMon)
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ExplicitDaysAt(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

func seqInts(from, to, step int) []int {
	var out []int
	for v := from; v != to+step; v += step {
		out = append(out, v)
	}
	return out
}

// [F1214-16] DayVague 句子的反問卡候選.
func TestDayCandidatesAt(t *testing.T) {
	tests := []struct {
		name string
		text string
		now  time.Time
		want []int
	}{
		{"last week 12/7..12/13", "上週跑步 30分鐘", dayAtMon, seqInts(-7, -1, 1)},
		{"front days newest first", "前幾天跑步 30分鐘", dayAtMon, seqInts(-1, -12, -1)},
		{"bare Monday includes today", "週一跑步 30分鐘", dayAtMon, []int{0, -7, -14}},
		{"bare weekend", "週末跑步 30分鐘", dayAtMon, []int{-1, -2, -8, -9}},
		{"last weekend", "上週末跑步 30分鐘", dayAtMon, []int{-2, -1}},
		{"week before last", "上上週跑步", dayAtMon, seqInts(-14, -8, 1)},
		{"week before last on Sunday keeps only -14", "上上週跑步", dayAtSun, []int{-14}},
		{"this weekend said on Sunday", "這週末跑步 30分鐘", time.Date(2026, 12, 20, 12, 0, 0, 0, nutrition.Taipei), []int{0, -1}},
		{"the day before or every day", "因為前天天很好 跑步30分鐘", dayAtMon, append([]int{-2, 0, -1}, seqInts(-3, -11, -1)...)},
		{"not vague", "上週三跑步", dayAtMon, nil},
		{"no date", "跑步 30分鐘", dayAtMon, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DayCandidatesAt(tt.text, tt.now)
			if len(got) > 12 {
				t.Errorf("DayCandidatesAt(%q) has %d candidates, want <= 12", tt.text, len(got))
			}
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("DayCandidatesAt(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

// [F1214-16] 整句只是一個日期才 ok.
func TestDateOnlyAt(t *testing.T) {
	tests := []struct {
		text    string
		wantOff int
		wantOK  bool
	}{
		{"12/10", -4, true},
		{"昨天", -1, true},
		{"今天", 0, true},
		{"12月10日", -4, true},
		{"上週三", -5, true},
		{"  12/10！ ", -4, true},
		{"今天吃什麼", 0, false},
		{"昨天跑步", 0, false},
		{"12/10 跑步", 0, false},
		{"上週", 0, false},
		{"週三", 0, false},
		{"取消", 0, false},
		{"", 0, false},
		{"昨天 12/13", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			off, ok := DateOnlyAt(tt.text, dayAtMon)
			if ok != tt.wantOK || (ok && off != tt.wantOff) {
				t.Errorf("DateOnlyAt(%q) = (%d, %v), want (%d, %v)", tt.text, off, ok, tt.wantOff, tt.wantOK)
			}
		})
	}
}

// [F1214-31] 超過 14 天的說法（週 / 月 / 年前、去年）整句沒有其他日期時 NEVER 記成今天；殘餘「N年」反問.
// [F1215-05] 87d0b240：標準寫法只有 N天前，週 / 月 / 年前與去年前年全是日期線索，一律反問（不再回「太舊」「記 -7 / -14」），預期值整組改成 DayVague.
func TestParseDayAtOldPhrases(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "三週前", text: "三週前跑步", wantStatus: DayVague},
		{name: "3週前", text: "3週前跑步", wantStatus: DayVague},
		{name: "一個月前", text: "一個月前跑步", wantStatus: DayVague},
		{name: "兩個月前", text: "兩個月前跑步", wantStatus: DayVague},
		{name: "半個月前", text: "半個月前跑步", wantStatus: DayVague},
		{name: "半年前", text: "半年前跑步", wantStatus: DayVague},
		{name: "去年", text: "去年跑步", wantStatus: DayVague},
		{name: "前年", text: "前年跑步", wantStatus: DayVague},
		{name: "3年前", text: "3年前跑步", wantStatus: DayVague},
		{name: "一週前", text: "一週前跑步", wantStatus: DayVague},
		{name: "兩週前", text: "兩週前跑步", wantStatus: DayVague},
		{name: "today beside 去年 asks", text: "今天跑步30分鐘,比去年進步", wantStatus: DayVague},     // 10c4920c A1：標準日期旁邊的過去線索也反問
		{name: "yesterday beside 一個月前 asks", text: "昨天跑步 一個月前也有跑", wantStatus: DayVague}, // 10c4920c A1
		{name: "year without a day", text: "2026年12月的某天跑步", wantStatus: DayVague},
		{name: "overflow weeks", text: "99999999999999999999週前跑步", wantStatus: DayVague},
		{name: "overflow months", text: "99999999999999999999個月前跑步", wantStatus: DayVague},
		{name: "0週前", text: "0週前跑步", wantStatus: DayVague}, // 87d0b240：數字接週（0 也是數字）→ 反問
		{name: "零週前", text: "零週前跑步", wantStatus: DayVague}, // 同上
		{name: "2000公尺", text: "跑步 2000公尺", wantStatus: DayNone},
		{name: "1900-2100大卡", text: "全天 1900-2100大卡", wantStatus: DayNone},
		{name: "2000-3000公尺", text: "跑步 2000-3000公尺", wantStatus: DayNone},
		{name: "2000.5公里", text: "跑步 2000.5公里", wantStatus: DayNone},
		{name: "12000-13000步", text: "跑 12000-13000步", wantStatus: DayNone},
	})
}

// [F1214-32] 「N天前」的 N 整串讀（阿拉伯與中文），超過 14 天回固定句.
func TestParseDayAtDaysAgoWholeNumber(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "105天前", text: "105天前跑步", wantStatus: DayUnsupported},
		{name: "100天前", text: "100天前跑步", wantStatus: DayUnsupported},
		{name: "1000天前", text: "1000天前跑步", wantStatus: DayUnsupported},
		{name: "15天前", text: "15天前跑步", wantStatus: DayUnsupported},
		{name: "一百天前", text: "一百天前跑步", wantStatus: DayUnsupported},
		{name: "兩百天前", text: "兩百天前跑步", wantStatus: DayUnsupported},
		{name: "一百零五天前", text: "一百零五天前跑步", wantStatus: DayUnsupported},
		{name: "overflow", text: "99999999999999999999天前跑步", wantStatus: DayUnsupported},
		{name: "零天前", text: "零天前跑步", wantStatus: DayVague}, // [F1215-03] 59231199：N=0 不是標準寫法，落線索反問
		{name: "0天前", text: "0天前跑步", wantStatus: DayVague},
		{name: "3天前", text: "3天前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "十四天前", text: "十四天前跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "14天前", text: "14天前跑步", wantOffset: -14, wantStatus: DayOK},
	})
}

// [F1214-33] 頻率說法不是日期；真的日期照舊.
func TestParseDayAtFrequencyNotDate(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "一週三次", text: "跑步30分鐘 一週三次", wantStatus: DayNone},
		{name: "一週三天 asks", text: "跑步30分鐘 一週三天", wantStatus: DayVague}, // [F1215-07] 59231199 ②：頻率排除只認「次 趟 遍 回 餐」，「一週」「三天」是日期線索（87d0b240）
		{name: "一個禮拜兩次", text: "游泳 一個禮拜兩次", wantStatus: DayNone},
		{name: "一月三次", text: "跑步 一月三次", wantStatus: DayNone},
		{name: "週三跑步", text: "週三跑步", wantStatus: DayVague},
		{name: "禮拜天跑步", text: "禮拜天跑步", wantStatus: DayVague},
		{name: "週三天氣好", text: "週三天氣好 跑步30分鐘", wantStatus: DayVague},
		{name: "週三回診後", text: "週三回診後跑步", wantStatus: DayVague},
		{name: "12月10日", text: "12月10日跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10日回家", text: "12月10日回家跑步", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1214-34] 份量分數不是月日；日期後面的真字照舊是日期.
func TestParseDayAtFractionNotDate(t *testing.T) {
	// 禁字表：NEVER 當量詞，不論分子分母.
	const banned = "打把對道口段節球張本支客升只尾鍋籃上晚午早中的號日跑吃去回"
	allUnits := slashUnitChars + strings.Join(slashUnitWords, "") // [F1215-23] 單位拆成整詞與單字兩份
	for _, r := range banned {
		if strings.ContainsRune(allUnits, r) || strings.ContainsRune(slashFractionUnits, r) {
			t.Errorf("banned unit %q is in slashUnitWords / slashUnitChars or slashFractionUnits", r)
		}
	}
	var cases []dayAtCase
	for _, u := range slashUnitChars + slashFractionUnits { // 真分數 + 單字單位 + 漢字：照算份量
		cases = append(cases, dayAtCase{name: "unit " + string(u), text: "午餐吃了1/2" + string(u) + "香蕉", wantStatus: DayNone})
	}
	for _, w := range slashUnitWords {
		cases = append(cases, dayAtCase{name: "unit " + w, text: "跑步 1/2" + w, wantStatus: DayNone})
	}
	cases = append(
		cases,
		dayAtCase{name: "3/4盤炒飯", text: "午餐吃了3/4盤炒飯", wantStatus: DayNone},
		dayAtCase{name: "1/3碗飯", text: "晚餐1/3碗飯", wantStatus: DayNone},
		// 不靠 slashFractionUnits 的內容：這四個字一定要是份量（突變拿掉其中一個字時由這裡守）.
		dayAtCase{name: "1/2根香蕉", text: "午餐吃了1/2根香蕉", wantStatus: DayNone},
		dayAtCase{name: "1/2盤炒飯", text: "午餐吃了1/2盤炒飯", wantStatus: DayNone},
		dayAtCase{name: "1/2袋麵包", text: "午餐吃了1/2袋麵包", wantStatus: DayNone},
		dayAtCase{name: "1/2隻雞", text: "晚餐吃了1/2隻雞", wantStatus: DayNone},
	)
	for _, text := range []string{
		"12/10跑步", "12/10 跑步", "12/10打球", "12/10打羽毛球30分鐘", "12/10對練", "12/10只跑了5公里",
		"12/10尾牙吃很多", "12/10籃球1小時", "12/10上午跑步", "12/10晚餐吃了牛肉麵", "12/10的午餐",
		"12/10串燒配啤酒", "12/10捲餅當午餐", "12/10罐頭鮪魚", "12/10磅蛋糕", "12/10盤點", "12/10根本沒跑",
	} {
		cases = append(cases, dayAtCase{name: "date " + text, text: text, wantOffset: -4, wantStatus: DayOK})
	}
	// 分子 >= 分母的日期（12/9）後面接量詞字：不是分數，照舊是日期.
	cases = append(
		cases,
		dayAtCase{name: "date 11/30串燒配啤酒", text: "11/30串燒配啤酒", wantOffset: -14, wantStatus: DayOK},
		dayAtCase{name: "date 12/9盤點", text: "12/9盤點", wantOffset: -5, wantStatus: DayOK},
		dayAtCase{name: "date 12/9串燒配啤酒", text: "12/9串燒配啤酒", wantOffset: -5, wantStatus: DayOK},
	)
	runDayAtCases(t, cases)
}

// [F1214-35] 「N日前」=「N天前」、「前N天」反問、全形「／」當「/」.
func TestParseDayAtDayAgoVariants(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "3日前", text: "3日前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "三日前", text: "三日前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "前三天", text: "前三天跑步", wantStatus: DayVague},
		{name: "前3天", text: "前3天跑步", wantStatus: DayVague},
		{name: "全形斜線", text: "12／10 跑步", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1214-36] vague 片語先於「前晚 / 前天」比對；「之前 / 以前」不是日期.
func TestParseDayAtVagueBeforeDayWords(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "幾天前晚上", text: "幾天前晚上跑步", wantStatus: DayVague},
		{name: "幾天前晚餐", text: "幾天前晚餐", wantStatus: DayVague},
		{name: "兩三天前晚上", text: "兩三天前晚上跑步", wantStatus: DayVague},
		{name: "三四天前晚餐", text: "三四天前晚餐", wantStatus: DayVague},
		{name: "十幾天前晚餐", text: "十幾天前晚餐", wantStatus: DayVague},
		{name: "三週前晚上", text: "三週前晚上跑步", wantStatus: DayVague},   // [F1215-05] 87d0b240：N週前不是標準寫法，反問；「前晚」不得被拆出來當前天
		{name: "一個月前晚上", text: "一個月前晚上跑步", wantStatus: DayVague}, // [F1215-05] 同上
		{name: "之前晚餐", text: "之前晚餐吃了牛肉麵", wantStatus: DayNone},
		{name: "跑步之前", text: "跑步之前吃了香蕉", wantStatus: DayNone},
		{name: "前晚 regression", text: "前晚跑步", wantOffset: -2, wantStatus: DayOK},
		{name: "三天前晚餐 regression", text: "三天前晚餐吃了火鍋", wantOffset: -3, wantStatus: DayOK},
	})
}

// [F1214-37] 「去年 / 前年 + 月日」用去年 / 前年那天，超過 14 天回固定句.
// [F1215-13] 87d0b240 + 10c4920c A2/A3③：年份字（去年）是線索，月日照標準寫法換算；去年12/10 不再換算成去年那天回「太舊」而是反問.
func TestParseDayAtYearPrefixedMonthDay(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "去年12/10", text: "去年12/10晚餐吃了火鍋", wantStatus: DayVague},
		{name: "去年 12/10", text: "去年 12/10 跑步", wantStatus: DayVague},
		{name: "去年十二月十日", text: "去年十二月十日跑步", wantStatus: DayVague},
		{name: "前年3/5", text: "前年3/5跑步", wantStatus: DayUnsupported},
		{name: "12/10 regression", text: "12/10晚餐吃了火鍋", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1214-42] 亂打日期寫法不記、反問、按鈕從今天排；非日期的同形字串不受影響.
// [F1215-19] 87d0b240 + 59231199 ②：C4 另收 YYYY/MM/DD；「去7-11買了…」的 7-11 遮蔽刪除（沒有非日期單位字），照 M-D 亂打寫法反問.
func TestParseDayAtBadFormatAsks(t *testing.T) {
	asks := []string{"12-10 跑步", "12.10 跑步", "2026-12-10 跑步", "2026.12.10 跑步", "12/10/2026 跑步", "跑步 5.5", "12-10 下午跑步", "12.10 下班後跑步", "2026/12/10 跑步", "去7-11買了御飯糰"}
	for _, text := range asks {
		t.Run("asks "+text, func(t *testing.T) {
			if _, st := ParseDayAt(text, dayAtMon); st != DayVague {
				t.Errorf("ParseDayAt(%q) status = %d, want DayVague", text, st)
			}
			if !BadDateFormat(text, dayAtMon) {
				t.Errorf("BadDateFormat(%q) = false, want true", text)
			}
			got := DayCandidatesAt(text, dayAtMon)
			if len(got) != 12 || got[0] != 0 {
				t.Errorf("DayCandidatesAt(%q) = %v, want 12 candidates starting at 0", text, got)
			}
		})
	}
	notBad := []string{
		"下午3-5點跑步", "跑步 5-10km", "3-5人一起跑步", "深蹲 3-5 組", "跑步 2000-3000公尺",
		"體重65.5公斤", "跑了12.10公里", "桌球 3-1 贏了", "跑步 6:10-7:00", "跑步 7:10-8:00 30分鐘", "跑步 6：10-7：00",
		"休息1-2週", "5-6月都在跑步", "深蹲3-4輪",
	}
	for _, text := range notBad {
		t.Run("not bad "+text, func(t *testing.T) {
			if BadDateFormat(text, dayAtMon) {
				t.Errorf("BadDateFormat(%q) = true, want false", text)
			}
			if _, st := ParseDayAt(text, dayAtMon); st == DayVague {
				t.Errorf("ParseDayAt(%q) status = DayVague, want not vague", text)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "12/10 regression", text: "12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		// 10c4920c A1：按鈕回覆若直接接在原句後面，標準日期旁邊的亂打寫法也反問（接回改用 ReplaceDateWords，見 TestReplaceDateWordsContract）.
		{name: "button reply appended to the raw sentence asks again", text: "12-10 跑步30分鐘 12/10", wantStatus: DayVague},
	})
	if BadDateFormat("12/10 跑步", dayAtMon) {
		t.Error("BadDateFormat is true for a correctly written date")
	}
	if got := DayCandidatesAt("前幾天跑步", dayAtMon); len(got) == 0 || got[0] != -1 {
		t.Errorf("DayCandidatesAt(前幾天) = %v, want it to start at -1", got)
	}
}

// [F1214-43] 「上個月N號」「這個月N號」有月份就記那天；「下個月N號」是未來；不存在的日子與「上個月底」反問；單獨「上個月」照舊太舊.
// [F1215-02] 59231199 ①：標準寫法只有「上個月N號」；這個月N號 / 本月N號 / 下個月N號 / 單獨上個月是 C1 / C2 線索，一律反問.
func TestParseDayAtMonthWordDay(t *testing.T) {
	jan := time.Date(2027, 1, 5, 12, 0, 0, 0, nutrition.Taipei)
	runDayAtCases(t, []dayAtCase{
		{name: "上個月30號", text: "上個月30號跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "上個月30日", text: "上個月30日跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "上月30號", text: "上月30號跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "上個月的30號", text: "上個月的30號跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "這個月10號 asks", text: "這個月10號跑步", wantStatus: DayVague},
		{name: "本月10號 asks", text: "本月10號跑步", wantStatus: DayVague},
		{name: "這個月20號 asks", text: "這個月20號跑步", wantStatus: DayVague},
		{name: "下個月10號放句尾 is future", text: "跑步30分鐘 下個月10號", wantStatus: DayFuture}, // [F1215-33] 句尾的下個月10號 = 未來，不記
		{name: "上個月31號不存在", text: "上個月31號跑步", wantStatus: DayVague},
		{name: "上個月底", text: "上個月底跑步", wantStatus: DayVague},
		{name: "上個月29號太舊", text: "上個月29號跑步", wantStatus: DayUnsupported},
		{name: "上個月1號太舊", text: "上個月1號跑步", wantStatus: DayUnsupported},
		{name: "單獨上個月 asks", text: "上個月跑步", wantStatus: DayVague},
		{name: "1 月往前跨年", text: "上個月30號跑步", now: jan, wantOffset: -6, wantStatus: DayOK},
	})
}

// [F1214-44] 單獨「N號 / N日」不猜：反問並標記要附日期寫法提示；有月份、「N日前」「前N日」、星期日、超出 1-31 的號碼不受影響.
// [F1215-05] 87d0b240：「N號 / N日」是 C1 線索，照樣反問；C4 只認亂打四型，所以不再附日期寫法提示、按鈕照預設從 -1 排；
// 沒有 1-31 的號碼範圍限制（38號鞋也問）、也沒有「第N號」排除：59231199 ② 只排除 5 條閒聊數字.
func TestParseDayAtBareDayNumberAsks(t *testing.T) {
	for _, text := range []string{"10號跑步", "10日跑步", "十號跑步"} {
		t.Run(text, func(t *testing.T) {
			if _, st := ParseDayAt(text, dayAtMon); st != DayVague {
				t.Errorf("ParseDayAt(%q) status = %d, want DayVague", text, st)
			}
			if BadDateFormat(text, dayAtMon) {
				t.Errorf("BadDateFormat(%q) = true, want false (only the four C4 shapes carry the hint)", text)
			}
			if c := DayCandidatesAt(text, dayAtMon); len(c) == 0 || c[0] != -1 {
				t.Errorf("DayCandidatesAt(%q) = %v, want -1 first", text, c)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "3日前", text: "3日前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "12月10日", text: "12月10日跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10號", text: "12月10號跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "10號有另一個日期 asks", text: "10號跑步30分鐘 12/10", wantStatus: DayVague}, // 10c4920c A1
		{name: "第5號 asks", text: "午餐吃了牛肉麵第5號", wantStatus: DayVague},            // 87d0b240：數字接號
		{name: "38號鞋 asks", text: "38號鞋 跑步30分鐘", wantStatus: DayVague},
		{name: "前3日", text: "前3日跑步30分鐘", wantStatus: DayVague, skipOffset: true},
		{name: "前三日", text: "前三日跑步30分鐘", wantStatus: DayVague, skipOffset: true},
	})
	for _, tt := range []struct {
		text    string
		want    DayStatus
		wantBad bool
	}{
		{"週日跑步", DayVague, false},
		{"前3日跑步30分鐘", DayVague, false},
		{"前三日跑步30分鐘", DayVague, false},
	} {
		if _, st := ParseDayAt(tt.text, dayAtMon); st != tt.want || BadDateFormat(tt.text, dayAtMon) != tt.wantBad {
			t.Errorf("%q: status = %d bad = %v, want %d / %v", tt.text, st, BadDateFormat(tt.text, dayAtMon), tt.want, tt.wantBad)
		}
	}
}

// [F1214-31] 「二週前」「兩週前」= 14 天前記得下來，「三週前」太舊（補 A 組自陳零覆蓋）.
// [F1215-05] 87d0b240：N週前（含中文數字）不是標準寫法，一律反問.
func TestParseDayAtWeeksAgoChinese(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "二週前", text: "二週前跑步", wantStatus: DayVague},
		{name: "兩週前", text: "兩週前跑步", wantStatus: DayVague},
		{name: "三週前", text: "三週前跑步", wantStatus: DayVague},
	})
}

// [F1214-49] 單獨 N號 後面接「公路 / 線 / 线 / 出口」是路名或出口號碼，不當日期、不反問；「線上」是網路上，照舊反問；月日 + 路名照記.
// [F1215-05] 59231199 ②：閒聊排除只有 5 條（份量、組數、頻率、餐號、幾天幾夜），路名不在內：「10號公路」「5號出口」數字接號，照 87d0b240 反問（已知代價）.
func TestParseDayAtRoadNumberNotDate(t *testing.T) {
	for _, text := range []string{
		"10號公路騎車30分鐘", "10號線騎車30分鐘", "10號 公路騎車30分鐘", "5號出口跑步30分鐘", "10號跑步30分鐘", "10號線上瑜珈30分鐘",
	} {
		t.Run("asks "+text, func(t *testing.T) {
			if _, st := ParseDayAt(text, dayAtMon); st != DayVague {
				t.Errorf("ParseDayAt(%q) status = %d, want DayVague(%d)", text, st, DayVague)
			}
			if BadDateFormat(text, dayAtMon) {
				t.Errorf("BadDateFormat(%q) = true, want false", text)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "month day then road", text: "12月10號公路騎車30分鐘", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1214-50] 真分數後面的字是「盤點 / 盤点 / 根據 / 根据」詞的開頭 → 不是份量，照 M/D 日期判；「盤點心」是一盤點心，仍算份量.
func TestParseDayAtFractionUnitWordIsDate(t *testing.T) {
	march := time.Date(2026, 3, 6, 12, 0, 0, 0, nutrition.Taipei)
	jan := time.Date(2027, 1, 5, 12, 0, 0, 0, nutrition.Taipei)
	runDayAtCases(t, []dayAtCase{
		{name: "3/4盤點完", text: "3/4盤點完跑步30分鐘", now: march, wantOffset: -2, wantStatus: DayOK},
		{name: "3/4 盤點完 with space", text: "3/4 盤點完跑步30分鐘", now: march, wantOffset: -2, wantStatus: DayOK},
		{name: "3/4盤點", text: "3/4盤點", now: march, wantOffset: -2, wantStatus: DayOK},
		{name: "1/2盤點完 in January", text: "1/2盤點完跑步30分鐘", now: jan, wantOffset: -3, wantStatus: DayOK},
		{name: "3/4盤 is a portion", text: "吃了3/4盤炒飯", now: march, wantStatus: DayNone},
		{name: "1/2根 is a portion", text: "1/2根香蕉", now: jan, wantStatus: DayNone},
		{name: "1/2盤點心 is a portion", text: "吃了1/2盤點心跑步30分鐘", now: jan, wantStatus: DayNone},
	})
}
