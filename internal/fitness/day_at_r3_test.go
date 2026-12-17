package fitness

import (
	"chatbot-go/internal/nutrition"
	"reflect"
	"testing"
	"time"
)

// r3Clock 台北 2026-12-N 12:00 的時鐘.
func r3Clock(day int) time.Time {
	return time.Date(2026, time.December, day, 12, 0, 0, 0, nutrition.Taipei)
}

// r3Case 審查 r2 修復的一列：status / offset 必比；wantBad / wantCands 只在 checkBad / checkCands 為真時比.
type r3Case struct {
	text       string
	now        time.Time // 零值 = dayAtMon（2026-12-14 週一）
	wantOffset int
	wantStatus DayStatus
	skipOffset bool
	checkBad   bool
	wantBad    bool
	checkCands bool
	wantCands  []int
}

func runR3Cases(t *testing.T, cases []r3Case) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.text, func(t *testing.T) {
			now := tt.now
			if now.IsZero() {
				now = dayAtMon
			}
			off, st := ParseDayAt(tt.text, now)
			if st != tt.wantStatus || (!tt.skipOffset && off != tt.wantOffset) {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (%d, %d)", tt.text, off, st, tt.wantOffset, tt.wantStatus)
			}
			if tt.checkBad {
				if got := BadDateFormat(tt.text, now); got != tt.wantBad {
					t.Errorf("BadDateFormat(%q) = %v, want %v", tt.text, got, tt.wantBad)
				}
			}
			if tt.checkCands {
				if got := DayCandidatesAt(tt.text, now); !reflect.DeepEqual(got, tt.wantCands) {
					t.Errorf("DayCandidatesAt(%q) = %v, want %v", tt.text, got, tt.wantCands)
				}
			}
		})
	}
}

// [F1214-51] 「N天 / 週 / 個月 / 年 以前 / 之前」與「多 / 半」：天 / 週照日期換算，月 / 年太舊，天 / 週帶多 / 半反問.
// [F1215-03][F1215-05] 87d0b240 + 59231199 ①：標準寫法只有「N天前」，以前 / 之前 / 多 / 半 / 週 / 月 / 年 的寫法全是日期線索，一律反問；
// 「我以前三天跑一次」是頻率（59231199 ②，一天…N次），排除、記今天.
func TestParseDayAtBeforeWordVariants(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "三天以前跑步30分鐘", wantStatus: DayVague},
		{text: "3天之前跑步30分鐘", wantStatus: DayVague},
		{text: "兩週以前跑步30分鐘", wantStatus: DayVague},
		{text: "兩個月以前跑步", wantStatus: DayVague},
		{text: "三年以前跑步", wantStatus: DayVague},
		{text: "三個多月前跑步", wantStatus: DayVague},
		{text: "一年半前跑步", wantStatus: DayVague},
		{text: "三年多前跑步", wantStatus: DayVague},
		{text: "三天多前跑步30分鐘", wantStatus: DayVague},
		{text: "兩週半前跑步30分鐘", wantStatus: DayVague},
		{text: "以前常跑步", wantStatus: DayNone},
		{text: "之前說過要跑步", wantStatus: DayNone},
		{text: "我以前三天跑一次", wantStatus: DayNone},
		{text: "今天跑步30分鐘,三年以前也常跑", wantStatus: DayVague}, // 10c4920c A1：標準日期旁邊的過去線索也反問
	})
}

// [F1214-52] 「上上個月N號」是兩個月前，一律太舊，不當上個月那天.
// [F1215-05] 59231199 ①：上上個月不是標準寫法（C2 上上 + 個月），不再回「太舊」而是反問；不得當成上個月那天的標準寫法.
func TestParseDayAtPrevPrevMonthDay(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "上上個月28號跑步30分鐘", now: r3Clock(10), wantStatus: DayVague},
		{text: "上上個月30號跑步30分鐘", now: r3Clock(3), wantStatus: DayVague},
		{text: "上上月30號跑步30分鐘", now: r3Clock(3), wantStatus: DayVague},
		{text: "上個月30號跑步", wantOffset: -14, wantStatus: DayOK},
		{text: "上上個月跑步", wantStatus: DayVague},
	})
}

// [F1214-53] 「幾日前 / 前幾日 / 前些日子」與「幾天前」同處理：反問；「前日」仍是前天.
func TestParseDayAtDayCharVagueWords(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "幾日前晚上跑步 30分鐘", wantStatus: DayVague},
		{text: "十幾日前晚餐吃了火鍋", wantStatus: DayVague},
		{text: "前幾日跑步30分鐘", wantStatus: DayVague},
		{text: "前些日子跑步30分鐘", wantStatus: DayVague},
		{text: "前日跑步30分鐘", wantOffset: -2, wantStatus: DayOK},
		{text: "幾天前跑步", wantStatus: DayVague},
		// [F1215-06] 10c4920c A1：標準日期旁邊的過去線索（幾日前、前幾日）也反問，不再記該日、丟掉第二個日期
		{text: "昨天跑步30分鐘 幾日前也有", wantStatus: DayVague},
		{text: "昨天跑步30分鐘 前幾日也有", wantStatus: DayVague},
	})
}

// [F1214-54] 總則：句子裡殘留「數量 + 時間單位 + 前」「前幾 / 前些 + 時間單位」→ 反問，不默默記今天；誤傷回歸列守閒聊與已知寫法.
func TestParseDayAtResidualClueAsks(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "十來天前跑步30分鐘", wantStatus: DayVague},
		{text: "二十來天前跑步", wantStatus: DayVague},
		{text: "前些週跑步30分鐘", wantStatus: DayVague},
		{text: "前幾週跑步30分鐘", wantStatus: DayVague},
		{text: "前幾個月跑步", wantStatus: DayVague},
		{text: "昨天跑步30分鐘 前些週也有", wantStatus: DayVague},
		// 誤傷回歸（與基線相同）
		{text: "前幾次跑步都很累", wantStatus: DayNone},
		{text: "前些時候說要跑步", wantStatus: DayNone},
		{text: "之前說過要跑步", wantStatus: DayNone},
		{text: "以前常跑步", wantStatus: DayNone},
		{text: "一天跑三次", wantStatus: DayNone},
		{text: "每天跑步30分鐘", wantStatus: DayNone},
		{text: "一年多沒跑了", wantStatus: DayVague}, // [F1215-05] 87d0b240：數字接年（一年多）→ 反問（已知代價）
		{text: "三天兩夜爬山", wantStatus: DayNone},
		{text: "抽到上上籤", wantStatus: DayNone},
		{text: "上上個月跑步", wantStatus: DayVague}, // [F1215-05] 59231199 ①：不再回太舊
		{text: "上上週跑步30分鐘", wantStatus: DayVague},
		{text: "我以前三天跑一次", wantStatus: DayNone},          // 59231199 ②：頻率（三天…一次）排除
		{text: "今天跑步30分鐘,三年以前也常跑", wantStatus: DayVague}, // [F1215-06] 10c4920c A1
		{text: "昨天跑步 三個月前開始健身", wantStatus: DayVague},    // [F1215-06] 10c4920c A1
		// 總則放在 scanVaguePhrases 內，不會配到前天 / 前晚
		{text: "前天跑步30分鐘", wantOffset: -2, wantStatus: DayOK},
		{text: "前晚跑步30分鐘", wantOffset: -2, wantStatus: DayOK},
		{text: "昨天跑步30分鐘", wantOffset: -1, wantStatus: DayOK},
	})
}

// [F1214-55] 單獨 N號 排除：N號餐、一日N餐、連續 / 每 N日、週六日；其他數字 + 日維持反問.
func TestParseDayAtBareNumberNotDayWords(t *testing.T) {
	sun := r3Clock(20)
	runR3Cases(t, []r3Case{
		{text: "午餐吃了麥當勞1號餐", wantStatus: DayNone, checkBad: true},
		{text: "吃了麥當勞2號餐", wantStatus: DayNone, checkBad: true},
		{text: "一日三餐都吃便當", wantStatus: DayNone, checkBad: true},
		{text: "一日一餐", wantStatus: DayNone, checkBad: true},
		{text: "連續3日跑步30分鐘", wantStatus: DayVague, checkBad: true},                // [F1215-05] 10c4920c A5：連續3日反問（3日是 C1，不在 5 條排除內）
		{text: "10號跑步30分鐘", wantStatus: DayVague, checkBad: true, wantBad: false}, // C4 只認亂打四型，10號 是 C1 線索，不附日期寫法提示
		{text: "這週六日爬山 3小時", wantStatus: DayFuture, checkBad: true},
		// 3b：上週六日 / 上上週六日 / 週末當天的這週六日 = 週末，不是單一天
		{text: "上週六日跑步30分鐘", wantStatus: DayVague, checkBad: true, checkCands: true, wantCands: []int{-2, -1}},
		{text: "上上週六日跑步30分鐘", wantStatus: DayVague, checkBad: true, checkCands: true, wantCands: []int{-9, -8}},
		{text: "這週六日跑步30分鐘", now: sun, wantStatus: DayVague, checkBad: true, checkCands: true, wantCands: []int{0, -1}},
		{text: "這週六跑步30分鐘", wantStatus: DayFuture},
		{text: "上週六跑步30分鐘", wantOffset: -2, wantStatus: DayOK},
		{text: "這週三日跑步30分鐘", now: sun, wantStatus: DayVague, checkBad: true, wantBad: false},
		{text: "上週五日跑步30分鐘", now: sun, wantStatus: DayVague, checkBad: true, wantBad: false},
		// 3c：單獨週六日照週末處理
		{text: "週六日跑步30分鐘", wantStatus: DayVague, checkBad: true, checkCands: true, wantCands: []int{-1, -2, -8, -9}},
		{text: "週六跑步30分鐘", wantStatus: DayVague, checkCands: true, wantCands: []int{-2, -9}},
		{text: "週日跑步30分鐘", wantStatus: DayVague, checkCands: true, wantCands: []int{-1, -8}},
		{text: "週末跑步30分鐘", wantStatus: DayVague, checkCands: true, wantCands: []int{-1, -2, -8, -9}},
		// 3d：句尾「下週六日」是未來
		{text: "跑步30分鐘 下週六日", wantStatus: DayFuture},
		{text: "跑步30分鐘 下個週六日", wantStatus: DayFuture},
		{text: "今天跑步30分鐘 下週六日", wantOffset: 0, wantStatus: DayOK},
		{text: "下週六日跑步30分鐘", wantStatus: DayFuture},
		{text: "跑步30分鐘 下週六", wantStatus: DayFuture},
	})
}

// [F1214-56] 小數「3.5天前 / 1.5週前 / 三點五天前」不讀成整數：反問.
func TestParseDayAtDecimalAgoAsks(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "3.5天前跑步30分鐘", wantStatus: DayVague},
		{text: "1.5週前跑步30分鐘", wantStatus: DayVague},
		{text: "三點五天前跑步", wantStatus: DayVague},
		{text: "5天前跑步30分鐘", wantOffset: -5, wantStatus: DayOK},
	})
}

// [F1214-57] 「這週三次 / 上週三次」是頻率，不當星期日期；「這週三 / 上週三」照舊.
func TestParseDayAtThisWeekTimesNotDay(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "這週三次跑步30分鐘", now: r3Clock(15), wantStatus: DayNone},
		{text: "上週三次跑步30分鐘", now: r3Clock(15), wantStatus: DayVague},
		{text: "這週三跑步30分鐘", wantStatus: DayFuture},
		{text: "上週三跑步30分鐘", wantOffset: -5, wantStatus: DayOK},
	})
}

// [F1214-60] 「12-10-2026 / 12.10.2026 / 12/10/26」亂打寫法：反問並附提示.
func TestParseDayAtBadMDYVariantsAsk(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "12-10-2026 跑步 30分鐘", wantStatus: DayVague, checkBad: true, wantBad: true},
		{text: "12.10.2026 跑步 30分鐘", wantStatus: DayVague, checkBad: true, wantBad: true},
		{text: "12/10/26 跑步 30分鐘", wantStatus: DayVague, checkBad: true, wantBad: false}, // [F1215-43] 9a830f41：斜線兩位年與範圍 12/9/10 同形，反問（橫線 12-10-26 仍照 10c4920c 記今天）
		{text: "12/10/2026 跑步 30分鐘", wantStatus: DayVague, checkBad: true, wantBad: true},
		{text: "12/10跑步30分鐘", wantOffset: -4, wantStatus: DayOK},
		{text: "7-11買水", wantStatus: DayVague}, // [F1215-19] 59231199 ②：7-11 遮蔽刪除（沒有非日期單位字），照 M-D 亂打寫法反問（已知代價）
	})
}

// [F1214-61] 「去年的 / 2025年」+ 月日：換算那一年那天（太舊）；今年照舊.
// [F1215-13] 10c4920c A2/A3③：年份字（去年、四位數年）一律是線索，月日不再換算成那一年，整句反問.
func TestParseDayAtYearNumberPrefix(t *testing.T) {
	runR3Cases(t, []r3Case{
		{text: "去年的12/10跑步 30分鐘", wantStatus: DayVague},
		{text: "2025年12/10跑步 30分鐘", wantStatus: DayVague},
		{text: "去年的12月10日跑步", wantStatus: DayVague},
		{text: "去年12/10跑步 30分鐘", wantStatus: DayVague},
		{text: "2026年12/10跑步 30分鐘", wantStatus: DayVague},
		{text: "12/10跑步30分鐘", wantOffset: -4, wantStatus: DayOK},
	})
}
