package fitness

import (
	"reflect"
	"testing"
	"time"

	"chatbot-go/internal/nutrition"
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
		{name: "2026/12/10", text: "2026/12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "2026年12月10日", text: "2026年12月10日跑步", wantOffset: -4, wantStatus: DayOK},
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
		{name: "十二月十", text: "十二月十 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "一週前", text: "一週前跑步", wantOffset: -7, wantStatus: DayOK},
		{name: "兩個禮拜前", text: "兩個禮拜前跑步", wantOffset: -14, wantStatus: DayOK},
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
		{name: "上上週三 is -12", text: "上上週三跑步", wantOffset: -12, wantStatus: DayOK},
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
		{name: "上個月 is too old", text: "上個月跑步 30分鐘", wantStatus: DayUnsupported},
		{name: "上週 with explicit date", text: "上週 12/10 跑步 30分鐘", wantOffset: -4, wantStatus: DayOK},
		{name: "explicit beats vague", text: "前幾天 12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "上個月 with another date does not count", text: "今天跑步，上個月我胖了", wantOffset: 0, wantStatus: DayOK},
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
		{name: "每週三 is a habit", text: "每週三跑步 30分鐘", wantStatus: DayNone},
		{name: "這週末 said on Saturday is vague", text: "這週末跑步 30分鐘", now: time.Date(2026, 12, 19, 12, 0, 0, 0, nutrition.Taipei), wantStatus: DayVague},
		{name: "這週末 said on Monday is future", text: "這週末跑步 30分鐘", wantStatus: DayFuture},
		{name: "週三 12/9 is explicit", text: "週三 12/9 跑步", wantOffset: -5, wantStatus: DayOK},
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
