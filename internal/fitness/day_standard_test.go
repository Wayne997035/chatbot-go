package fitness

import (
	"chatbot-go/internal/nutrition"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

// dayAtSat 週六時鐘 2026-12-19（驗「這週末」當天是方向不明）.
var dayAtSat = time.Date(2026, 12, 19, 12, 0, 0, 0, nutrition.Taipei)

// [F1215-01] 標準寫法 S1-S7 與同義換字（決策 59231199 ①：只換字、不加新句型）.
func TestParseDayStandardSynonyms(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上禮拜三", text: "上禮拜三跑步 30分鐘", wantOffset: -5, wantStatus: DayOK},
		{name: "上星期三", text: "上星期三跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "上周三", text: "上周三跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "上个星期三", text: "上个星期三跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "上礼拜三", text: "上礼拜三跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "這周三 is future", text: "這周三跑步", wantStatus: DayFuture, skipOffset: true},
		{name: "这周一", text: "这周一跑步", wantOffset: 0, wantStatus: DayOK},
		{name: "本週一", text: "本週一跑步", wantOffset: 0, wantStatus: DayOK},
		{name: "三天前", text: "三天前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "三日前", text: "三日前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "两天前", text: "两天前跑步", wantOffset: -2, wantStatus: DayOK},
		{name: "大前天", text: "大前天跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "今日", text: "今日跑步", wantOffset: 0, wantStatus: DayOK},
		{name: "昨日", text: "昨日跑步", wantOffset: -1, wantStatus: DayOK},
		{name: "前日", text: "前日跑步", wantOffset: -2, wantStatus: DayOK},
		// 負例：週一為一週之始，週日時鐘上週三 = -11.
		{name: "Sunday clock 上週三", text: "上週三跑步", now: dayAtSun, wantOffset: -11, wantStatus: DayOK},
	})
}

// [F1215-02] 月日 S8-S10：尾字必須有、M-D 不換算.
func TestParseDayStandardMonthDay(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "12/10", text: "12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12／10", text: "12／10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10日", text: "12月10日跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10號", text: "12月10號跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10号", text: "12月10号跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "十二月十日", text: "十二月十日跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12月十號", text: "12月十號跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "上個月30號", text: "上個月30號跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "上月30日", text: "上月30日跑步", wantOffset: -14, wantStatus: DayOK},
		// 負例.
		{name: "12月10 缺尾字", text: "12月10 跑步", wantStatus: DayVague},
		{name: "上個月10號 太舊", text: "上個月10號跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "2/30 不存在", text: "2/30 跑步", wantStatus: DayVague},
	})
	if _, st := ParseDayAt("12-10 跑步", dayAtMon); st != DayVague || !BadDateFormat("12-10 跑步", dayAtMon) {
		t.Errorf("12-10 must ask and be BadDateFormat, got status %d bad=%v", st, BadDateFormat("12-10 跑步", dayAtMon))
	}
}

// [F1215-03] N天前 S5 邊界：1-14 OK、≥15 太舊、天與前不得空白、以前不算.
func TestParseDayAgoStandardOnly(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "十四天前", text: "十四天前跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "14天前", text: "14天前跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "十五天前", text: "十五天前跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "15天前", text: "15天前跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "overflow", text: "99999999999999999999天前跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "三天前晚餐", text: "三天前晚餐吃了火鍋", wantOffset: -3, wantStatus: DayOK},
		// 負例.
		{name: "三天 前", text: "三天 前跑步", wantStatus: DayVague},
		{name: "三天以前", text: "三天以前跑步", wantStatus: DayVague},
		{name: "0天前", text: "0天前跑步", wantStatus: DayVague},
		{name: "兩三天前", text: "兩三天前跑步", wantStatus: DayVague},
		{name: "三天多前", text: "三天多前跑步", wantStatus: DayVague},
	})
}

// [F1215-04] 14 天窗口與缺年份.
func TestParseDayWindowAndYear(t *testing.T) {
	jan3 := time.Date(2027, 1, 3, 12, 0, 0, 0, nutrition.Taipei)
	runDayAtCases(t, []dayAtCase{
		{name: "11/30 is -14", text: "11/30 跑步", wantOffset: -14, wantStatus: DayOK},
		{name: "11/29 is -15", text: "11/29 跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "12/14 today", text: "12/14 跑步", wantOffset: 0, wantStatus: DayOK},
		{name: "12/20 last year", text: "12/20 跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "12/30 on 1/3", text: "12/30 跑步", now: jan3, wantOffset: -4, wantStatus: DayOK},
		{name: "1/3 on 1/3", text: "1/3 跑步", now: jan3, wantOffset: 0, wantStatus: DayOK},
	})
}

// [F1215-05] 日期線索 C1-C4 反問（決策 87d0b240：數字接天日號週月年、前 / 以前 / 上接時間字）.
func TestParseDayClueAsks(t *testing.T) {
	asks := []string{
		"上週跑步 30分鐘", "前幾天跑步", "前兩週跑步 30分鐘", "前三個月跑步", "前一晚跑步 30分鐘", "前一陣子跑步",
		"一週前跑步", "兩個月前跑步", "三週前跑步", "半年前跑步", "三年前跑步", "三日以前跑步 30分鐘", "半年多前跑步",
		"十來天前跑步", "這幾日跑步", "15號跑步", "10號跑步", "2025年跑步 30分鐘", "去年跑步", "上上週三跑步",
		"上個月跑步", "週三跑步 30分鐘", "每週三跑步 30分鐘", "週末跑步", "2026/12/10 跑步", "2026年12月10日跑步",
		"12.10 跑步", "12/10/2026 跑步",
	}
	for _, text := range asks {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
	for _, text := range []string{"12.10 跑步", "12/10/2026 跑步"} {
		if !BadDateFormat(text, dayAtMon) {
			t.Errorf("BadDateFormat(%q) = false, want true", text)
		}
	}
}

// [F1215-05] C2 不吃上午 / 下班 這類閒聊字；負例直接斷言 (0,None).
func TestParseDayClueNotFiredOnChat(t *testing.T) {
	for _, text := range []string{"上午跑步", "下午跑步 30分鐘", "下班後跑步", "以前常跑步", "之前說過要跑步", "目前日常跑步", "跑步 30分鐘"} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayNone || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayNone)", text, off, st)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "這週末 Monday is future", text: "這週末跑步", wantStatus: DayFuture, skipOffset: true},
		{name: "這週末 Saturday is vague", text: "這週末跑步", now: dayAtSat, wantStatus: DayVague},
	})
}

// [F1215-06] 標準日期 + 過去 / 方向不明線索 → 反問（決策 10c4920c A1）.
func TestParseDayDatePlusPastClueAsks(t *testing.T) {
	for _, text := range []string{
		"昨天跑步 30分鐘，15號也有", "昨天跑步 前些週也有", "今天跑步，2025年也有", "昨天跑步 上上週也有",
		"上週 12/10 跑步", "週三 12/9 跑步", "前幾天 12/10 跑步",
	} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
}

// [F1215-06] 未來附註不是線索（決策 10c4920c A1）.
func TestParseDayFutureNoteNotClue(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "下週要比賽", text: "跑步 30分鐘 下週要比賽", wantStatus: DayNone},
		{name: "今天 + 下個月要比賽", text: "今天跑步 30分鐘 下個月要比賽", wantOffset: 0, wantStatus: DayOK},
		{name: "預計下週六日", text: "預計下週六日跑步 30分鐘", wantStatus: DayFuture},
		{name: "樓下週邊", text: "樓下週邊跑步", wantStatus: DayNone},
		{name: "比賽在下週三。", text: "今天跑步 30分鐘，比賽在下週三。", wantOffset: 0, wantStatus: DayOK},
		{name: "比賽在下週末", text: "昨天跑步 30分鐘 比賽在下週末", wantOffset: -1, wantStatus: DayOK},
		{name: "tail alone is future", text: "跑步 30分鐘 下週三", wantStatus: DayFuture, skipOffset: true},
	})
}

// [F1215-07] 閒聊排除 E1-E5（決策 59231199 ②）：份量、組數、頻率、餐號、幾天幾夜.
func TestParseDayChatExclusions(t *testing.T) {
	for _, text := range []string{
		"跑步 1/2 小時", "吃了 1/2 碗飯", "吃了 1/2根香蕉", "深蹲 60公斤 3組 10/10/10下", "3組10下", "深蹲 60公斤 10/3 組",
		"跑步 5/10 圈", "一天跑三次", "一週3次", "一日三餐都吃便當", "午餐吃了麥當勞2號餐", "三天兩夜爬山", "這週三次跑步",
		"1.12/10", "一週運動五次", "一日兩次",
	} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayNone || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayNone)", text, off, st)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		// E3 不吃掉「前」：一週前 照舊反問.
		{name: "一週前跑步 3次 still asks", text: "一週前跑步 3次", wantStatus: DayVague},
	})
}

// [F1215-07] 每條排除都不吞掉真日期：句子同時含排除片段與標準寫法，照記標準寫法那天.
func TestDateExclusionKeepsRealDate(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "E1 份量", text: "12/10 吃了 1/2 碗飯", wantOffset: -4, wantStatus: DayOK},
		{name: "E1 M-D 單位", text: "昨天 休息1-2週", wantOffset: -1, wantStatus: DayOK},
		{name: "E2 組數", text: "昨天深蹲 3組10下", wantOffset: -1, wantStatus: DayOK},
		{name: "E3 頻率", text: "昨天一天跑三次", wantOffset: -1, wantStatus: DayOK},
		{name: "E4 餐號", text: "昨天吃了2號餐", wantOffset: -1, wantStatus: DayOK},
		{name: "E5 幾天幾夜", text: "12/10 三天兩夜爬山", wantOffset: -4, wantStatus: DayOK},
		{name: "date alone", text: "12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10串燒 is a date", text: "12/10串燒", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10盤點 is a date", text: "12/10盤點", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1215-08] 一句多日期 → DayConflict（決策 59231199 ③）；同一天寫兩種算 1 個.
func TestParseDayConflictDistinct(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上週三 + 昨天", text: "上週三跑步 昨天游泳", wantStatus: DayConflict},
		{name: "12/10 + 12/11", text: "12/10 跑步 12/11 游泳", wantStatus: DayConflict},
		{name: "昨天 12/10", text: "昨天 12/10 跑步", wantStatus: DayConflict},
		{name: "11/20 + 12/10 (too old counts)", text: "11/20 跑步 12/10 游泳", wantStatus: DayConflict},
		{name: "昨天 + 句中明天", text: "昨天跑步 明天跑步", wantOffset: -1, wantStatus: DayOK}, // [F1215-32] 75e03ffc ②：句中的明天是附註，記昨天
		{name: "meal sentence", text: "昨天早餐蛋餅 12/10 午餐便當", wantStatus: DayConflict},
		// 負例.
		{name: "same day twice", text: "昨天 12/13 跑步", wantOffset: -1, wantStatus: DayOK},
		{name: "tail note is not a second date", text: "今天跑步 30分鐘，比賽在下週三。", wantOffset: 0, wantStatus: DayOK},
	})
}

// [F1215-09] 收斂優先序 T5：句首下週 > 多日期 > 太舊 > 線索 > 未來 > OK.
func TestParseDayPrecedence(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "太舊先於線索", text: "11/29 跑步 前幾天", wantStatus: DayUnsupported, skipOffset: true},
		{name: "多日期先於太舊", text: "11/29 跑步 12/10 游泳", wantStatus: DayConflict},
		{name: "句首下週先於線索", text: "下週三跑步 15號", wantStatus: DayFuture},
		{name: "未來標記 + 線索 = 反問", text: "明天跑步 前幾天", wantStatus: DayVague},
		{name: "線索 + 未來標記 = 反問", text: "前幾天 明天跑步", wantStatus: DayVague},
	})
}

// [F1215-12] ExplicitDaysAt 只回標準片段（線索片段不貢獻日期）.
func TestExplicitDaysAtStandardOnly(t *testing.T) {
	tests := []struct {
		text string
		want []int
	}{
		{"把 12/3 的跑步改到 12/5", []int{-11, -9}},
		{"把三天前晚餐刪掉", []int{-3}},
		{"把上週三的跑步刪掉", []int{-5}},
		{"把三天以前的跑步刪掉", nil},
		{"把上上週三的跑步刪掉", nil},
		// 日期列舉（、 前是另一個日期）不是範圍：三天都要認得（assistant 改紀錄指名多天）.
		{"把 12/1、12/2、12/3 的紀錄都刪掉", []int{-13, -12, -11}},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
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

// [F1215-13] 年份字 C5：明年 / 去年 / 今年 / 前年 / 四位數年 一律反問，不換算成今年.
func TestParseDayYearWordsAsk(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "明年12/10", text: "明年12/10跑步", wantStatus: DayVague},
		{name: "明年的12/10", text: "明年的12/10跑步", wantStatus: DayVague},
		{name: "去年12/10", text: "去年12/10跑步", wantStatus: DayVague},
		{name: "今年", text: "今年跑步 30分鐘", wantStatus: DayVague},
		{name: "前年", text: "前年跑步", wantStatus: DayVague},
		{name: "2025年12/10", text: "2025年12/10跑步 30分鐘", wantStatus: DayVague},
		// 負例.
		{name: "12/10 regression", text: "12/10 跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "年底", text: "年底跑步 30分鐘", wantStatus: DayNone},
		{name: "今天", text: "今天跑步 30分鐘", wantOffset: 0, wantStatus: DayOK},
	})
}

// [F1215-14] 範圍 C7①：標準寫法前面緊貼 到 / ~ / 〜 / 至，或數字後的「、」→ 整句反問.
func TestParseDayRangeNotStandard(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "三到四天前", text: "三到四天前跑步 30分鐘", wantStatus: DayVague},
		{name: "3~4天前", text: "3~4天前跑步", wantStatus: DayVague},
		{name: "3〜4天前", text: "3〜4天前跑步", wantStatus: DayVague},
		{name: "三至四天前", text: "三至四天前跑步", wantStatus: DayVague},
		{name: "12/9到12/10", text: "12/9到12/10 跑步", wantStatus: DayVague},
		{name: "三、四天前", text: "三、四天前跑步", wantStatus: DayVague},
		{name: "3、4天前", text: "3、4天前跑步", wantStatus: DayVague},
		{name: "兩、三天前", text: "兩、三天前跑步", wantStatus: DayVague},
		// 「跑到三天前才停」的「到」前面是動詞，不算範圍：決策 23216803 ② 翻成 (-3,OK)，改由 TestParseDayRangeNeedsNumberBefore 守.
		// 負例.
		{name: "三天前", text: "三天前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "到 followed by space", text: "跑 5 到 10 公里 三天前", wantOffset: -3, wantStatus: DayOK},
		{name: "、 after a non-number", text: "跑步、三天前", wantOffset: -3, wantStatus: DayOK},
	})
}

// [F1215-15] 週末對 C7②：上週六、日 / 上週六日 反問；單獨上週六 / 上週日仍是標準.
func TestParseDayWeekendPairAsks(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上週六、日", text: "上週六、日跑步 30分鐘", wantStatus: DayVague},
		{name: "上週六日", text: "上週六日跑步 30分鐘", wantStatus: DayVague},
		{name: "上週六和週日", text: "上週六和週日都跑步", wantStatus: DayVague},
		{name: "上週六 alone", text: "上週六跑步", wantOffset: -2, wantStatus: DayOK},
		{name: "上週日 alone", text: "上週日跑步", wantOffset: -1, wantStatus: DayOK},
	})
	got := DayCandidatesAt("上週六、日跑步 30分鐘", dayAtMon)
	if !reflect.DeepEqual(got, []int{-2, -1}) {
		t.Errorf("DayCandidatesAt(上週六、日) = %v, want [-2 -1]", got)
	}
}

// [F1215-16] 無數字過去說法 C6：日前 / 不久前 / 前陣子 / 前段時間 / 一陣子前.
func TestParseDayNoNumberPastWordsAsk(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "日前", text: "日前跑步 30分鐘", wantStatus: DayVague},
		{name: "不久前", text: "不久前跑步", wantStatus: DayVague},
		{name: "前陣子", text: "前陣子跑步", wantStatus: DayVague},
		{name: "前段時間", text: "前段時間跑步 30分鐘", wantStatus: DayVague},
		{name: "一陣子前", text: "一陣子前跑步", wantStatus: DayVague},
		// 負例.
		{name: "三日前", text: "三日前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "前天", text: "前天跑步", wantOffset: -2, wantStatus: DayOK},
		{name: "目前日常", text: "目前日常跑步", wantStatus: DayNone},
		// 已知代價（規格 AC-18）：「日前」字面命中，不另列排除.
		{name: "生日前一天 known limitation", text: "生日前一天跑步", wantStatus: DayVague},
	})
}

// [F1215-17] 數字與單位之間的空白算換字、照收；「天」與「前」之間仍不得有空白.
func TestParseDaySpaceBetweenNumberAndUnit(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "3 天前", text: "3 天前跑步 30分鐘", wantOffset: -3, wantStatus: DayOK},
		{name: "12 月 10 日", text: "12 月 10 日跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "三 天前", text: "三 天前跑步", wantOffset: -3, wantStatus: DayOK},
		// 負例.
		{name: "三天 前", text: "三天 前跑步", wantStatus: DayVague},
		{name: "12月10 缺尾字", text: "12月10 跑步", wantStatus: DayVague},
		{name: "每週三", text: "每週三跑步", wantStatus: DayVague},
		{name: "連續 3日", text: "連續 3日跑步 30分鐘", wantStatus: DayVague},
		{name: "連續3日", text: "連續3日跑步", wantStatus: DayVague},
	})
}

// [F1215-18] 「點 / 点」只有前面是數字才當小數點（決策 10c4920c A4b）.
func TestParseDayPointCharDecimalOnlyAfterDigit(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "地點3天前", text: "地點3天前跑步 30分鐘", wantOffset: -3, wantStatus: DayOK},
		{name: "地点3天前", text: "地点3天前跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "3點5天前", text: "3點5天前跑步", wantStatus: DayVague},
		{name: "三點五天前", text: "三點五天前跑步", wantStatus: DayVague},
		{name: "3.5天前", text: "3.5天前跑步", wantStatus: DayVague},
		{name: "5天前", text: "5天前跑步", wantOffset: -5, wantStatus: DayOK},
		// 已知限制：配速 5/30 照 M/D 換算成去年，整筆拒記（不處理，見 TestParseDayKnownLimitations）.
		{name: "配速 5/30", text: "配速 5/30 跑步", wantStatus: DayUnsupported, skipOffset: true},
	})
}

// [F1215-19] 已知限制釘住（決策 10c4920c：兩位年 / D/M/YYYY / 配速不補）.
// 這四類會靜默記今天或整筆拒記；要補必須走新決策，NEVER 為了讓這支測試綠而改預期.
func TestParseDayKnownLimitations(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "配速 5/30", text: "配速 5/30 跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "配速 5/30/10", text: "跑步 30分鐘 配速 5/30/10", wantStatus: DayNone},
		{name: "兩位年 12-10-26", text: "12-10-26 跑步", wantStatus: DayNone},
		{name: "D/M/YYYY", text: "31/12/2026 跑步", wantStatus: DayNone},
		// 對照：C4 四型仍反問.
		{name: "12-10-2026", text: "12-10-2026 跑步", wantStatus: DayVague},
	})
	if !BadDateFormat("12-10-2026 跑步", dayAtMon) {
		t.Error("BadDateFormat(12-10-2026) = false, want true")
	}
}

// [F1215-20] 「標準日期 + 線索」反問時，句中那個日期排在按鈕第一顆（SE-R3-03）.
func TestDayCandidatesPutStatedDateFirst(t *testing.T) {
	for _, tt := range []struct {
		text      string
		wantFirst int
	}{
		{"今天跑步 30分鐘 幾年前也跑過", 0},
		{"昨天跑步 30分鐘，15號也有", -1},
		{"今天晚餐吃了幾年前買的泡麵", 0},
	} {
		t.Run(tt.text, func(t *testing.T) {
			if _, st := ParseDayAt(tt.text, dayAtMon); st != DayVague {
				t.Fatalf("ParseDayAt(%q) status = %d, want DayVague", tt.text, st)
			}
			got := DayCandidatesAt(tt.text, dayAtMon)
			if len(got) == 0 || got[0] != tt.wantFirst || len(got) > 12 {
				t.Errorf("DayCandidatesAt(%q) = %v, want first %d and at most 12", tt.text, got, tt.wantFirst)
			}
		})
	}
	// 負例：D=0 時候選照預設分支，第一顆不是 0.
	if got := DayCandidatesAt("前幾天跑步", dayAtMon); len(got) == 0 || got[0] != -1 {
		t.Errorf("DayCandidatesAt(前幾天) = %v, want first -1", got)
	}
	if got := DayCandidatesAt("上週六、日跑步 30分鐘", dayAtMon); !reflect.DeepEqual(got, []int{-2, -1}) {
		t.Errorf("DayCandidatesAt(上週六、日) = %v, want [-2 -1]", got)
	}
}

// askCorpusItem 反問卡語料：一句話與它的時鐘（零值 = dayAtMon）.
type askCorpusItem struct {
	text string
	now  time.Time
}

// askCorpus [F1215-11] 規格 T7 契約的語料全集：AC-5、AC-6、AC-9、AC-15 至 AC-20 的 DayVague 句、舊 finding 對照表的反問句，
// 加 Lead 指定的 明天跑步 前幾天 / 前幾天 明天跑步 / 週六時鐘的 這週末跑步 / 週一時鐘的 這週五跑步 前幾天 / 前幾天 下週要比賽 跑步 30分鐘.
// 成員任一句的 DayCandidatesAt 為空 = 測試失敗，NEVER 把句子移出語料，唯一例外：決策 23216803 ② 翻成標準寫法的 `跑到三天前才停`.
var askCorpus = func() []askCorpusItem {
	var items []askCorpusItem
	for _, s := range []string{
		// AC-5
		"上週跑步 30分鐘", "前幾天跑步", "前兩週跑步 30分鐘", "前三個月跑步", "前一晚跑步 30分鐘", "前一陣子跑步",
		"一週前跑步", "兩個月前跑步", "三週前跑步", "半年前跑步", "三年前跑步", "三日以前跑步 30分鐘", "半年多前跑步",
		"十來天前跑步", "這幾日跑步", "15號跑步", "10號跑步", "2025年跑步 30分鐘", "去年跑步", "上上週三跑步",
		"上個月跑步", "週三跑步 30分鐘", "每週三跑步 30分鐘", "週末跑步", "2026/12/10 跑步", "2026年12月10日跑步",
		"12.10 跑步", "12/10/2026 跑步",
		// AC-6
		"昨天跑步 30分鐘，15號也有", "昨天跑步 前些週也有", "今天跑步，2025年也有", "昨天跑步 上上週也有",
		"上週 12/10 跑步", "週三 12/9 跑步", "前幾天 12/10 跑步",
		// AC-9 與 Lead 補的未來標記句
		"明天跑步 前幾天", "前幾天 明天跑步", "前幾天 下週要比賽 跑步 30分鐘",
		// AC-15 至 AC-20
		"明年12/10跑步", "明年的12/10跑步", "去年12/10跑步", "今年跑步 30分鐘", "前年跑步", "2025年12/10跑步 30分鐘",
		"三到四天前跑步 30分鐘", "3~4天前跑步", "3〜4天前跑步", "三至四天前跑步", "12/9到12/10 跑步", "三、四天前跑步",
		"3、4天前跑步", "兩、三天前跑步", "上週六、日跑步 30分鐘", "上週六日跑步 30分鐘", "上週六和週日都跑步",
		"日前跑步 30分鐘", "不久前跑步", "前陣子跑步", "前段時間跑步 30分鐘", "一陣子前跑步", "生日前一天跑步",
		"三天 前跑步", "12月10 跑步", "連續 3日跑步 30分鐘", "連續3日跑步", "3點5天前跑步 30分鐘", "三點五天前跑步", "3.5天前跑步",
		// 舊 finding 對照表的反問句
		"前兩週跑步30分鐘", "前一週跑步", "前三年跑步", "前個月跑步", "三日多前跑步", "十四日之前跑步", "半年以前跑步",
		"今天跑步30分鐘，十幾年前開始跑", "十幾年前跑步", "今天晚餐吃了幾年前買的泡麵", "昨天跑步30分鐘 前些週也有",
		"練了兩週 前天跑步30分鐘", "休息一天 前天跑步", "跑了三天 前晚最累 30分鐘", "健身三個月 前天跑步",
		"休息一天 前天晚餐吃了牛肉麵", "今天跑步30分鐘 幾年前也跑過馬拉松", "昨天跑步 幾個月前開始健身", "二十多天前跑步",
		"三年以前跑步", "這幾日跑步30分鐘", "这几日跑步", "週六、日跑步30分鐘", "上上個月底跑步30分鐘", "三天以前跑步",
		"上上個月28號跑步", "上上個月30號跑步", "幾日前晚上跑步 30分鐘", "12-10-2026 跑步", "2025年12/10跑步", "去年的12/10跑步",
		"十來天前30分鐘", "前些週吃了火鍋", "前幾天深蹲 60公斤", "三天多前跑步30分鐘", "兩週半前跑步30分鐘",
		"上週三、四跑步 30分鐘", "週一、三跑步 30分鐘", // [F1215-21]
		"上週三到五跑步 30分鐘", "上週三/四跑步 30分鐘", "上週三，四跑步", "上週三 四跑步", "上週三-五跑步", "上週三四五跑步 30分鐘", // [F1215-48]
		"12/9/10/11跑步 30分鐘", "12/9/99 跑步", // [F1215-49]
	} {
		items = append(items, askCorpusItem{text: s})
	}
	items = append(items,
		askCorpusItem{text: "這週末跑步", now: dayAtSat},
		askCorpusItem{text: "這週五跑步 前幾天"},
	)
	return items
}()

func mdText(now time.Time, off int) string {
	d := civilDay(now).AddDate(0, 0, off)
	return fmt.Sprintf("%d/%d", int(d.Month()), d.Day())
}

// [F1215-11] ReplaceDateWords 替換契約：每一句反問句 × 每一顆候選按鈕，接回後必為 (該日, DayOK).
func TestReplaceDateWordsContract(t *testing.T) {
	for _, it := range askCorpus {
		now := it.now
		if now.IsZero() {
			now = dayAtMon
		}
		t.Run(it.text, func(t *testing.T) {
			if _, st := ParseDayAt(it.text, now); st != DayVague {
				t.Fatalf("ParseDayAt(%q) status = %d, want DayVague (corpus holds only ask sentences)", it.text, st)
			}
			cands := DayCandidatesAt(it.text, now)
			if len(cands) == 0 {
				t.Fatalf("DayCandidatesAt(%q) is empty: corpus sentence must produce buttons", it.text)
			}
			for _, off := range cands {
				joined := ReplaceDateWords(it.text, now, mdText(now, off))
				if got, st := ParseDayAt(joined, now); got != off || st != DayOK {
					t.Errorf("ParseDayAt(ReplaceDateWords(%q, %s)) = %q -> (%d, %d), want (%d, DayOK)", it.text, mdText(now, off), joined, got, st, off)
				}
			}
		})
	}
	t.Run("keeps non-date text", func(t *testing.T) {
		for _, tt := range []struct{ text, keep string }{
			{"跑步 1/2 小時 前些週", "1/2 小時"},
			{"昨天吃了 1/2 碗飯 前些週", "吃了 1/2 碗飯"},
			{"前幾天 下週要比賽 跑步 30分鐘", "下週要比賽"},
		} {
			if got := ReplaceDateWords(tt.text, dayAtMon, "12/10"); !strings.Contains(got, tt.keep) {
				t.Errorf("ReplaceDateWords(%q) = %q, lost %q", tt.text, got, tt.keep)
			}
		}
	})
	t.Run("clue words are removed", func(t *testing.T) {
		got := ReplaceDateWords("十來天前跑步 30分鐘", dayAtMon, "12/10")
		if strings.Contains(got, "十來") || !strings.Contains(got, "12/10") || !strings.Contains(got, "跑步 30分鐘") {
			t.Errorf("ReplaceDateWords = %q", got)
		}
	})
}

// dayAtWed 週三時鐘 2026-12-16（驗「這週一、二」：這週一二都在今天之前）.
var dayAtWed = time.Date(2026, 12, 16, 12, 0, 0, 0, nutrition.Taipei)

func containsInt(in []int, v int) bool {
	for _, x := range in {
		if x == v {
			return true
		}
	}
	return false
}

// [F1215-21] 星期字列舉（上週三、四 / 這週一、二 / 週一、三）一律反問，NEVER 只記第一天、默默丟掉後面的日子.
func TestParseDayWeekdayListAsks(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "上週三、四", text: "上週三、四跑步 30分鐘", wantStatus: DayVague},
		{name: "上週一、三、五", text: "上週一、三、五跑步", wantStatus: DayVague},
		{name: "週一、三", text: "週一、三跑步 30分鐘", wantStatus: DayVague},
		{name: "這週一、二", text: "這週一、二跑步", now: dayAtWed, wantStatus: DayVague},
		{name: "這週三、四 (today is Wed)", text: "這週三、四跑步", now: dayAtWed, wantStatus: DayVague},
		// F1215-15 不退步：週末對照舊.
		{name: "上週六、日", text: "上週六、日跑步 30分鐘", wantStatus: DayVague},
		// 反例：「、」後面不是列舉星期字，標準寫法照記.
		{name: "上週三 alone", text: "上週三跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "上週三、跑步", text: "上週三、跑步 30分鐘", wantOffset: -5, wantStatus: DayOK},
		{name: "上週三、一起跑步", text: "上週三、一起跑步 30分鐘", wantOffset: -5, wantStatus: DayOK},
		{name: "上週三、五公里慢跑", text: "上週三、五公里慢跑", wantOffset: -5, wantStatus: DayOK},
		{name: "上週三、六點跑步", text: "上週三、六點跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "上週三、天氣好", text: "上週三、天氣好跑步", wantOffset: -5, wantStatus: DayOK},
		// 未來字不是線索（決策 10c4920c A1）：這週五、六 在週一是未來.
		{name: "這週五、六有比賽", text: "這週五、六有比賽", wantStatus: DayFuture},
	})

	for _, text := range []string{"上週三、四跑步 30分鐘", "週一、三跑步 30分鐘", "上週一、三、五跑步"} {
		if len(DayCandidatesAt(text, dayAtMon)) == 0 {
			t.Errorf("DayCandidatesAt(%q) is empty, want buttons", text)
		}
	}
	if got := DayCandidatesAt("上週三、四跑步 30分鐘", dayAtMon); !containsInt(got, -5) || !containsInt(got, -4) {
		t.Errorf("DayCandidatesAt(上週三、四) = %v, want both -5 and -4", got)
	}
	if got := DayCandidatesAt("週一、三跑步 30分鐘", dayAtMon); !containsInt(got, 0) || !containsInt(got, -7) ||
		!containsInt(got, -14) || !containsInt(got, -5) || !containsInt(got, -12) {
		t.Errorf("DayCandidatesAt(週一、三) = %v, want 0 -7 -14 (Mon) and -5 -12 (Wed)", got)
	}
	got := DayCandidatesAt("這週三、四跑步", dayAtWed)
	if !containsInt(got, 0) {
		t.Errorf("DayCandidatesAt(這週三、四, Wed) = %v, want it to contain 0", got)
	}
	for _, o := range got {
		if o > 0 {
			t.Errorf("DayCandidatesAt(這週三、四, Wed) = %v, want every candidate <= 0", got)
		}
	}

	// 接回：列舉整段（含「、」）換成按下的那天，不殘留.
	for _, tt := range []struct {
		text string
		now  time.Time
		date string
		want int
	}{
		{"上週三、四跑步 30分鐘", dayAtMon, "12/9", -5},
		{"週一、三跑步 30分鐘", dayAtMon, "12/9", -5},
		{"這週一、二跑步", dayAtWed, "12/14", -2},
	} {
		replaced := ReplaceDateWords(tt.text, tt.now, tt.date)
		if strings.Contains(replaced, "、") {
			t.Errorf("ReplaceDateWords(%q) = %q, want no leftover 、", tt.text, replaced)
		}
		if off, st := ParseDayAt(replaced, tt.now); off != tt.want || st != DayOK {
			t.Errorf("ParseDayAt(%q) = (%d, %d), want (%d, DayOK)", replaced, off, st, tt.want)
		}
	}
}

// [F1215-22] 範圍 C7① 要分隔字前一字是數字或另一個日期片段的結尾；「改到12/5」「跑到三天前才停」的「到」前面是動詞，不是範圍.
func TestParseDayRangeNeedsNumberBefore(t *testing.T) {
	explicit := []struct {
		text string
		want []int
	}{
		{"把 12/3 的跑步改到12/5", []int{-11, -9}},
		{"把昨天的跑步改到前天", []int{-2, -1}},
	}
	for _, tt := range explicit {
		t.Run(tt.text, func(t *testing.T) {
			if got := ExplicitDaysAt(tt.text, dayAtMon); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ExplicitDaysAt(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "跑到三天前才停", text: "跑到三天前才停", wantOffset: -3, wantStatus: DayOK},
		// 句首：分隔字前面沒有字 = 不是範圍，也不得越界.
		{name: "句首 到12/5", text: "到12/5跑步", wantOffset: -9, wantStatus: DayOK},
		{name: "句首 至三天前", text: "至三天前跑步", wantOffset: -3, wantStatus: DayOK},
		// 反例：前一字是數字或日期片段結尾，照舊算範圍反問.
		{name: "三到四天前", text: "三到四天前跑步 30分鐘", wantStatus: DayVague},
		{name: "3~4天前", text: "3~4天前跑步", wantStatus: DayVague},
		{name: "12/9到12/10", text: "12/9到12/10 跑步", wantStatus: DayVague},
		{name: "從12/3到12/5", text: "從12/3到12/5都有跑", wantStatus: DayVague},
		{name: "昨天到今天", text: "昨天到今天都有跑", wantStatus: DayVague},
	})
}

// ── s1215 第 1 輪修正(修改單 .reviews/s1215/fix/r1/;決策 75e03ffc、987d1248)──

// [F1215-23] 單字單位後面緊接漢字是別的詞（公園、包場、個人），日期照記；真分數照算份量.
func TestDateUnitWordNotSwallowDate(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "12/10公園", text: "12/10公園跑步30分鐘", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10 公司", text: "12/10 公司尾牙", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10小聚", text: "12/10小聚", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10包場", text: "12/10包場聚餐", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10分享", text: "12/10分享跑步", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10個人", text: "12/10個人練習跑步", wantOffset: -4, wantStatus: DayOK},
		// 負例：份量照舊.
		{name: "1/2 碗飯", text: "吃了 1/2 碗飯", wantStatus: DayNone},
		{name: "1/2 小時", text: "跑步 1/2 小時", wantStatus: DayNone},
		{name: "10/3 組", text: "深蹲 60公斤 10/3 組", wantStatus: DayNone},
		{name: "5/10 圈", text: "跑步 5/10 圈", wantStatus: DayNone},
	})
}

// [F1215-24] 接回自驗：一月時按 1/5 這類按鈕，接回句「1/5 串燒…」會被份量規則吃掉；自驗改用「1/5，…」，仍記到按下的那天.
func TestReplaceDateWordsSelfCheck(t *testing.T) {
	jan := time.Date(2027, 1, 10, 12, 0, 0, 0, nutrition.Taipei)
	for _, s := range []string{"前幾天串燒吃了5串", "前幾天根本沒跑 今天補跑30分鐘 前些週也有"} {
		if _, st := ParseDayAt(s, jan); st != DayVague {
			continue
		}
		for _, off := range DayCandidatesAt(s, jan) {
			j := ReplaceDateWords(s, jan, mdText(jan, off))
			if got, st := ParseDayAt(j, jan); got != off || st != DayOK {
				t.Errorf("ParseDayAt(ReplaceDateWords(%q, %s)) = %q -> (%d, %d), want (%d, DayOK)", s, mdText(jan, off), j, got, st, off)
			}
		}
	}
}

// [F1215-38] 「12-10週三」是亂打的日期加星期，不是「1-2週」的範圍：反問一次，按了就記.
func TestBadFormatDateWithWeekday(t *testing.T) {
	if off, st := ParseDayAt("12-10週三跑步", dayAtMon); st != DayVague {
		t.Fatalf("ParseDayAt(12-10週三跑步) = (%d, %d), want DayVague", off, st)
	}
	j := ReplaceDateWords("12-10週三跑步", dayAtMon, "12/9")
	if j != "12/9 跑步" { // 「12-10週三」整段是一個日期，換成按下的日子；當成「1-2週」範圍會留下殘字
		t.Errorf("ReplaceDateWords(12-10週三跑步, 12/9) = %q, want %q", j, "12/9 跑步")
	}
	if off, st := ParseDayAt(j, dayAtMon); off != -5 || st != DayOK {
		t.Errorf("ParseDayAt(%q) = (%d, %d), want (-5, DayOK)", j, off, st)
	}
}

// [F1215-25] 閒聊排除的起點緊接在日期字後面時不排除：前幾天跑了3趟要問、12月10日跑步3次記 12/10.
func TestChatExclusionKeepsPastClue(t *testing.T) {
	for _, text := range []string{
		"前幾天跑了3趟 30分鐘", "前幾天跑了三次", "前兩天跑了3次", "這幾天跑了3次", "這幾日跑了三次",
		"前幾天游了3趟", "前幾天吃了2次火鍋", "前一天跑了兩次 30分鐘", "15號餐廳吃了牛肉麵", "12月跑步3次",
	} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "12月10日跑步3次", text: "12月10日跑步3次", wantOffset: -4, wantStatus: DayOK},
		{name: "十二月十日跑步3次", text: "十二月十日跑步3次", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10日游泳2趟", text: "12月10日游泳2趟", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10號餐廳", text: "12月10號餐廳聚餐", wantOffset: -4, wantStatus: DayOK},
		// 負例：閒聊照舊排除.
		{name: "一天跑三次", text: "一天跑三次", wantStatus: DayNone},
		{name: "一週3次", text: "一週3次", wantStatus: DayNone},
		{name: "我以前三天跑一次", text: "我以前三天跑一次", wantStatus: DayNone},
		{name: "2號餐", text: "午餐吃了麥當勞2號餐", wantStatus: DayNone},
		{name: "昨天2號餐", text: "昨天吃了2號餐", wantOffset: -1, wantStatus: DayOK},
	})
}

// [F1215-26] 「每週一次 / 每週三次」是頻率，不是星期字；「每週三跑步」照舊反問.
func TestChatExclusionEveryWeekFreq(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "每週一次", text: "每週一次跑步30分鐘", wantStatus: DayNone},
		{name: "每週三次", text: "每週三次跑步30分鐘", wantStatus: DayNone},
		{name: "每週3次", text: "每週3次跑步", wantStatus: DayNone},
		{name: "每週三", text: "每週三跑步 30分鐘", wantStatus: DayVague},
	})
}

// [F1215-27] 線索的數字、量詞、單位之間各可有一個空白（決策 10c4920c A5），不默默記今天.
func TestParseDayClueSpace(t *testing.T) {
	for _, text := range []string{
		"3 週前跑步30分鐘", "2 週前跑步", "三 個月前跑步 30分鐘", "半 年前跑步", "三 天以前跑步30分鐘",
		"10 號跑步30分鐘", "2025 年跑步30分鐘", "12 號跑步", "十二 號跑步", "3 年前開始跑 今天跑步30分鐘", "三天 前跑步",
	} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
}

// [F1215-28] 阿拉伯數字寫星期（週5、星期3、這週3）→ 反問，候選照那個星期排.
func TestParseDayArabicWeekdayAsks(t *testing.T) {
	for _, text := range []string{"週5跑步 30分鐘", "星期3跑步", "這週3跑步"} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
	if got := DayCandidatesAt("週5跑步 30分鐘", dayAtMon); len(got) == 0 || got[0] != -3 {
		t.Errorf("DayCandidatesAt(週5跑步) = %v, want first -3", got)
	}
	runDayAtCases(t, []dayAtCase{{name: "每週3次", text: "每週3次跑步", wantStatus: DayNone}})
}

// [F1215-29] 「以前」後面不是 上 / 數字 + 時間字時不保留：以前日常、以前晚餐、以前天天不是前日 / 前晚 / 前天.
func TestParseDayYiqianNotDayBefore(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "以前日常", text: "以前日常都沒運動 跑步30分鐘", wantStatus: DayNone},
		{name: "以前晚餐", text: "以前晚餐都不吃 今天吃了牛肉麵", wantOffset: 0, wantStatus: DayOK},
		{name: "以前天天", text: "以前天天跑步 今天跑了30分鐘", wantOffset: 0, wantStatus: DayOK},
		{name: "以前三天 still asks", text: "以前三天跑步", wantStatus: DayVague},
		{name: "前天", text: "前天跑步", wantOffset: -2, wantStatus: DayOK},
	})
}

// [F1215-30] 大前日 = 大前天 = -3；大大前天、前前天認不準 → 反問.
func TestParseDayOddDayWords(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "大前日", text: "大前日跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "大前天", text: "大前天跑步", wantOffset: -3, wantStatus: DayOK},
		{name: "大大前天", text: "大大前天跑步", wantStatus: DayVague},
		{name: "前前天", text: "前前天跑步", wantStatus: DayVague},
	})
}

// [F1215-31] 「出門前天氣很冷」的「前天」不是前天.
func TestParseDayBeforeWeather(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "前天氣", text: "跑步 30分鐘，出門前天氣很冷", wantStatus: DayNone},
		{name: "前天天氣", text: "前天天氣很好 跑步30分鐘", wantOffset: -2, wantStatus: DayOK},
	})
}

// [F1215-32] 句中（非句首非句尾）的未來字是附註：記句中其他日期，沒有就記今天（決策 75e03ffc ②、10c4920c A1）.
func TestParseDayMidFutureIsNote(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "今天 + 明天休息", text: "今天跑步30分鐘 明天休息", wantOffset: 0, wantStatus: DayOK},
		{name: "昨天 + 明天", text: "昨天跑步 明天跑步", wantOffset: -1, wantStatus: DayOK},
		// [F1215-47] 句中附註要有今天 / 過去的日期錨點（10c4920c A1「標準日期旁邊」）；沒錨點照舊是未來.
		{name: "明天要比賽", text: "跑步30分鐘 明天要比賽", wantStatus: DayFuture, skipOffset: true},
		{name: "明天繼續", text: "跑步 30 分鐘，明天繼續", wantStatus: DayFuture, skipOffset: true},
		{name: "那明天", text: "那明天跑步30分鐘", wantStatus: DayFuture, skipOffset: true},
		{name: "好 明天", text: "好 明天跑步30分鐘", wantStatus: DayFuture, skipOffset: true},
		{name: "明天早上", text: "跑步30分鐘 明天早上", wantStatus: DayFuture, skipOffset: true},
		{name: "明天表情", text: "跑步30分鐘明天😀", wantStatus: DayFuture, skipOffset: true},
		{name: "明天做", text: "臥推 3組10下 明天做", wantStatus: DayFuture, skipOffset: true},
		{name: "錨點 + 明天早上", text: "今天跑步30分鐘 明天早上再跑", wantOffset: 0, wantStatus: DayOK},
		{name: "這週末要比賽", text: "昨天跑步 30分鐘 這週末要比賽", wantOffset: -1, wantStatus: DayOK},
		// 負例：句首 / 句尾仍是未來；句首未來 + 日期仍衝突；線索照舊反問.
		{name: "明天跑步", text: "明天跑步", wantStatus: DayFuture, skipOffset: true},
		{name: "句尾明天", text: "跑步 30分鐘 明天", wantStatus: DayFuture, skipOffset: true},
		{name: "明天跑步 今天休息", text: "明天跑步 今天休息", wantStatus: DayConflict},
		{name: "前幾天 明天跑步", text: "前幾天 明天跑步", wantStatus: DayVague},
		{name: "昨天和今天", text: "昨天和今天都有跑", wantStatus: DayConflict},
	})
}

// [F1215-33] N天後是未來說法（句首 = 未來、句中 = 附註），不是線索；「下個月10號」整段同下週類.
func TestParseDayDaysLaterIsFuture(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "三天後比賽", text: "跑步 30分鐘 三天後比賽", wantStatus: DayFuture, skipOffset: true}, // [F1215-47] 沒錨點
		{name: "一週後比賽", text: "今天跑步30分鐘 一週後比賽", wantOffset: 0, wantStatus: DayOK},
		{name: "下個月10號要比賽", text: "今天跑步 30分鐘 下個月10號要比賽", wantOffset: 0, wantStatus: DayOK},
		{name: "三天後跑步", text: "三天後跑步", wantStatus: DayFuture, skipOffset: true},
		{name: "句尾下個月10號", text: "跑步30分鐘 下個月10號", wantStatus: DayFuture, skipOffset: true},
	})
}

// [F1215-34] 這週列舉：整段都還沒到 = 未來（決策 75e03ffc ①）；有一天是今天或過去 → 反問，換字序結果相同.
func TestParseDayThisWeekMixedList(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "這週五、一", text: "這週五、一跑步 30分鐘", wantStatus: DayVague},
		{name: "這週一、五", text: "這週一、五跑步 30分鐘", wantStatus: DayVague},
		{name: "這週五、六", text: "這週五、六有比賽", wantStatus: DayFuture, skipOffset: true},
		{name: "這週末", text: "這週末跑步", wantStatus: DayFuture, skipOffset: true},
	})
	if got := DayCandidatesAt("這週五、一跑步 30分鐘", dayAtMon); len(got) == 0 || got[0] != 0 {
		t.Errorf("DayCandidatesAt(這週五、一) = %v, want first 0", got)
	}
}

// [F1215-35] 範圍寫法（全形～、- 、或、逗號、斜線、後半截省略月份）一律反問（決策 987d1248）.
func TestParseDayRangeSeparatorsMore(t *testing.T) {
	for _, text := range []string{
		"3～4天前跑步", "三～四天前跑步", "3-4天前跑步", "3或4天前跑步", "3,4天前跑步", "3/4天前跑步",
		"12/9~10 跑步", "12/9-10 跑步", "12/9、10 跑步", "12/9到10 跑步",
	} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{{name: "昨天和今天", text: "昨天和今天都有跑", wantStatus: DayConflict}})
	if got := ExplicitDaysAt("把 12/1、12/2、12/3 的紀錄都刪掉", dayAtMon); !reflect.DeepEqual(got, []int{-13, -12, -11}) {
		t.Errorf("ExplicitDaysAt(12/1、12/2、12/3) = %v, want [-13 -12 -11]", got)
	}
}

// [F1215-36] 星期列舉不用「、」（跟 和 及 或、直接相連）與「、四下午」都反問；跟朋友、跟四個朋友照記.
func TestParseDayWeekdayListNoComma(t *testing.T) {
	for _, text := range []string{
		"上週三跟四跑步 30分鐘", "上週三和四跑步 30分鐘", "上週三及四跑步", "上週三或四跑步", "上週三四跑步",
		"上週三、四下午跑步 30分鐘", "上禮拜三、四下班後跑步 30分鐘", "週一跟三跑步",
		// [F1215-48] 範圍字、斜線、逗號、單一空白也是列舉 / 範圍（決策 987d1248 ①；security-engineer SE1215-R2-02）.
		"上週三到五跑步 30分鐘", "上週三/四跑步 30分鐘", "上週三至五跑步", "上週三~五跑步", "上週三-五跑步", "上週三，四跑步", "上週三 四跑步",
		"上週三四五跑步 30分鐘", "上週二三四跑步", "上週三四五六跑步", // 三個以上直接連寫
	} {
		t.Run(text, func(t *testing.T) {
			if off, st := ParseDayAt(text, dayAtMon); st != DayVague || off != 0 {
				t.Errorf("ParseDayAt(%q) = (%d, %d), want (0, DayVague)", text, off, st)
			}
		})
	}
	runDayAtCases(t, []dayAtCase{
		{name: "跟朋友", text: "上週三跟朋友跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "和老婆", text: "上週三和老婆跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "跟四個朋友", text: "上週三跟四個朋友跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "、五公里", text: "上週三、五公里慢跑", wantOffset: -5, wantStatus: DayOK},
		{name: "、六點", text: "上週三、六點跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "到五點", text: "上週三到五點跑步", wantOffset: -5, wantStatus: DayOK}, // [F1215-48] 五點是時刻
		{name: "一小時", text: "上週三 一小時跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "四十分鐘", text: "上週三四十分鐘跑步", wantOffset: -5, wantStatus: DayOK}, // 四十是數字，不是星期字
		{name: "五點", text: "上週三五點跑步", wantOffset: -5, wantStatus: DayOK},
		{name: "四五點", text: "上週三四五點跑步", wantOffset: -5, wantStatus: DayOK},   // [F1215-51] 連寫串尾接停字：同「上週三五點」，記週三
		{name: "四五公里", text: "上週三四五公里慢跑", wantOffset: -5, wantStatus: DayOK}, // [F1215-51] 同「上週三、五公里慢跑」
	})
	if got := DayCandidatesAt("上週三四五跑步", dayAtMon); len(got) < 3 || !reflect.DeepEqual(got[:3], []int{-5, -4, -3}) {
		t.Errorf("DayCandidatesAt(上週三四五跑步) = %v, want first [-5 -4 -3]", got)
	}
	if got := DayCandidatesAt("上週三到五跑步", dayAtMon); len(got) < 2 || !reflect.DeepEqual(got[:2], []int{-5, -3}) {
		t.Errorf("DayCandidatesAt(上週三到五跑步) = %v, want first [-5 -3]", got)
	}
}

// [F1215-37] 句中提到的日子（列舉每一天、範圍兩端）排在按鈕最前面（決策 987d1248）.
func TestDayCandidatesMentionedFirst(t *testing.T) {
	for _, tt := range []struct {
		text  string
		first []int
	}{
		{"上週三跟四跑步 30分鐘", []int{-5, -4}},
		{"上週三、四跑步 30分鐘", []int{-5, -4}},
		{"12/9~10 跑步", []int{-5, -4}},
		{"週一跟三跑步", []int{0, -5}},
	} {
		got := DayCandidatesAt(tt.text, dayAtMon)
		if len(got) < len(tt.first) || !reflect.DeepEqual(got[:len(tt.first)], tt.first) || len(got) > 12 {
			t.Errorf("DayCandidatesAt(%q) = %v, want first %v and at most 12", tt.text, got, tt.first)
		}
	}
}

// [F1215-40] M月D日後面接時刻（7點、2點）照記那天，與「12/10 7點」一致.
func TestParseDayMonthDayThenClock(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "12月10日7點", text: "12月10日7點跑步30分鐘", wantOffset: -4, wantStatus: DayOK},
		{name: "12月10號2點", text: "12月10號2點", wantOffset: -4, wantStatus: DayOK},
		{name: "12/10 7點", text: "12/10 7點跑步30分鐘", wantOffset: -4, wantStatus: DayOK},
	})
}

// [F1215-41] 沒有其他測試守的分支釘住現況：單獨「這週」反問、讀不出數的「一二十天前」「十十天前」反問.
func TestParseDayPinnedBranches(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "這週", text: "這週跑步 30分鐘", wantStatus: DayVague},
		{name: "一二十天前", text: "一二十天前跑步", wantStatus: DayVague},
		{name: "十十天前", text: "十十天前跑步", wantStatus: DayVague},
	})
}

// [F1215-42] 真分數形 M/D 後接單位字 + 漢字（1/5下雨、2/9杯麵、1/2 碗飯），日子落在 14 天窗口內：分不出日期還是份量 → 反問
// （決策 0e1f1a54）；按鈕先放那天、再放今天；按的不是那天 = 份量，接回句改寫成「2分之1」保留.
func TestParseDayFractionDateAsks(t *testing.T) {
	jan := time.Date(2027, 1, 10, 12, 0, 0, 0, nutrition.Taipei)
	feb := time.Date(2027, 2, 12, 12, 0, 0, 0, nutrition.Taipei)
	runDayAtCases(t, []dayAtCase{
		{name: "1/5下雨", text: "1/5下雨 在家跑步30分鐘", now: jan, wantStatus: DayVague},
		{name: "1/5包場", text: "1/5包場聚餐", now: jan, wantStatus: DayVague},
		{name: "1/5 個人", text: "1/5 個人練習跑步", now: jan, wantStatus: DayVague},
		{name: "1/2 碗飯", text: "午餐吃了 1/2 碗飯", now: jan, wantStatus: DayVague},
		{name: "2/9杯麵", text: "2/9杯麵當晚餐", now: feb, wantStatus: DayVague},
		// 負例：單位字後面不是漢字、整詞單位、下午、未來（1/5 在 1/3 說）、太舊（1/5 在 1/25 說）照舊.
		{name: "1/2碗", text: "1/2碗", now: jan, wantStatus: DayNone},
		{name: "1/2 小時", text: "跑步 1/2 小時", now: jan, wantStatus: DayNone},
		{name: "1/5 下午", text: "1/5 下午跑步", now: jan, wantOffset: -5, wantStatus: DayOK},
		{name: "未來 1/5", text: "1/5下雨跑步", now: time.Date(2027, 1, 3, 12, 0, 0, 0, nutrition.Taipei), wantStatus: DayNone},
		{name: "太舊 1/5", text: "1/5下雨跑步", now: time.Date(2027, 1, 25, 12, 0, 0, 0, nutrition.Taipei), wantStatus: DayNone},
	})
	for _, tt := range []struct {
		text  string
		first []int
	}{
		{"1/5下雨 在家跑步30分鐘", []int{-5, 0}},
		{"午餐吃了 1/2 碗飯", []int{-8, 0}},
	} {
		if got := DayCandidatesAt(tt.text, jan); len(got) < 2 || !reflect.DeepEqual(got[:2], tt.first) {
			t.Errorf("DayCandidatesAt(%q) = %v, want first %v", tt.text, got, tt.first)
		}
	}
	for _, s := range []string{"1/5下雨 在家跑步30分鐘", "午餐吃了 1/2 碗飯", "1/5 個人練習跑步"} {
		for _, off := range DayCandidatesAt(s, jan) {
			j := ReplaceDateWords(s, jan, mdText(jan, off))
			if got, st := ParseDayAt(j, jan); got != off || st != DayOK {
				t.Errorf("ParseDayAt(ReplaceDateWords(%q, %s)) = %q -> (%d, %d), want (%d, DayOK)", s, mdText(jan, off), j, got, st, off)
			}
		}
	}
	if j := ReplaceDateWords("午餐吃了 1/2 碗飯", jan, mdText(jan, 0)); !strings.Contains(j, "2分之1") {
		t.Errorf("ReplaceDateWords(午餐吃了 1/2 碗飯, 今天) = %q, want 份量保留成「2分之1」", j)
	}
}

// [F1215-43] M/D 後面緊接 / 或 ／ 再接比 D 大的 1-2 位數（12/9／10、12/9/10）是範圍 → 反問，兩端排按鈕最前（決策 0e1f1a54）.
// 斜線兩位年「12/10/26」與它同形，一併反問；比 D 小的是比值（配速 5/30/10），照舊.
func TestParseDaySlashRangeAsks(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "12/9／10", text: "12/9／10跑步", wantStatus: DayVague},
		{name: "12/9/10", text: "12/9/10跑步", wantStatus: DayVague},
		{name: "12/10/26", text: "12/10/26 跑步", wantStatus: DayVague},
		{name: "12/9/10 下午", text: "12/9/10 下午跑步", wantStatus: DayVague},
		{name: "配速 5/30/10", text: "跑步 30分鐘 配速 5/30/10", wantStatus: DayNone},
		// 後面接單位是次數 / 重量（決策 10c4920c 的理由：會撞 3組 8/10/12下），照舊記今天.
		{name: "3組 8/10/12下", text: "臥推 3組 8/10/12下", wantStatus: DayNone},
		{name: "8/10/12公斤", text: "8/10/12公斤", wantStatus: DayNone},
		// [F1215-49] 斜線連串一段比一段大是範圍（security-engineer SE1215-R2-03）；變小是比值、接單位是次數.
		{name: "12/9/10/11", text: "12/9/10/11跑步 30分鐘", wantStatus: DayVague},
		{name: "12/9/99 兩位年", text: "12/9/99 跑步", wantStatus: DayVague}, // 9a830f41：斜線兩位年反問
		{name: "配速 5/30/10/5", text: "跑步 30分鐘 配速 5/30/10/5", wantStatus: DayNone},
		{name: "3組 8/10/12/14下", text: "臥推 3組 8/10/12/14下", wantStatus: DayNone},
	})
	if got := DayCandidatesAt("12/9/10/11跑步", dayAtMon); len(got) < 3 || !reflect.DeepEqual(got[:3], []int{-5, -4, -3}) {
		t.Errorf("DayCandidatesAt(12/9/10/11跑步) = %v, want first [-5 -4 -3]", got)
	}
	if got := DayCandidatesAt("12/9／10跑步", dayAtMon); len(got) < 2 || !reflect.DeepEqual(got[:2], []int{-5, -4}) {
		t.Errorf("DayCandidatesAt(12/9／10跑步) = %v, want first [-5 -4]", got)
	}
}

// 前審交接觀察釘住（行為已符合 987d1248，原型前沒有測試守）：週 + 阿拉伯數字 + 單位反問；非真分數 M/D 後接單位字 + 漢字是日期.
func TestParseDayReviewHandoffPins(t *testing.T) {
	runDayAtCases(t, []dayAtCase{
		{name: "週5公里", text: "週5公里", wantStatus: DayVague},
		{name: "週3小時重訓", text: "週3小時重訓", wantStatus: DayVague},
		{name: "5/10 圈跑步", text: "5/10 圈跑步", wantStatus: DayUnsupported, skipOffset: true},
		{name: "10/3 組員", text: "10/3 組員一起跑", wantStatus: DayUnsupported, skipOffset: true},
	})
}

// [F1215-44] 只拿掉句中的未來附註；句首 / 句尾的未來字原樣（那是真的計畫）.
// TestDonePart [F1215-46] 只記做完的那段（決策 2a70fb42 ②）：從第一個句中未來字切開，前段去掉尾端空白與標點；句首 / 句尾的未來字不切.
func TestDonePart(t *testing.T) {
	for _, tt := range []struct {
		text, want string
		cut        bool
	}{
		{"今天臥推 3組10下 明天再練腿", "今天臥推 3組10下", true},
		{"昨天去划船 兩組,明天再來兩組", "昨天去划船 兩組", true},
		{"跑步 30分鐘 明天要比賽", "跑步 30分鐘 明天要比賽", false}, // [F1215-47] 前面沒有日期錨點：不是附註
		{"那明天跑步30分鐘", "那明天跑步30分鐘", false},
		{"今天休息 明天跑步 30分鐘", "今天休息", true},
		{"今天游泳 1公里 後天再游", "今天游泳 1公里", true},
		{"今天跑步30分鐘 這週五再跑", "今天跑步30分鐘", true}, // 時鐘週一：這週五未到 = 未來字
		{"明天跑步 30分鐘", "明天跑步 30分鐘", false},
		{"跑步 30分鐘 明天", "跑步 30分鐘 明天", false},
		{"今天跑步30分鐘", "今天跑步30分鐘", false},
	} {
		if got, cut := DonePart(tt.text, dayAtMon); got != tt.want || cut != tt.cut {
			t.Errorf("DonePart(%q) = (%q, %v), want (%q, %v)", tt.text, got, cut, tt.want, tt.cut)
		}
	}
}

// TestSplitAtFuture [F1215-46] 第一個不在句尾、前面有字的未來字切開；anchored = 前面有今天 / 過去的日期（句中附註）.
func TestSplitAtFuture(t *testing.T) {
	for _, tt := range []struct {
		text, want      string
		found, anchored bool
	}{
		{"今天跑步30分鐘 明天休息", "今天跑步30分鐘", true, true},
		{"午餐吃了牛肉麵 明天再吃", "午餐吃了牛肉麵", true, false},
		{"那明天跑步30分鐘", "那", true, false},
		{"明天跑步 30分鐘", "明天跑步 30分鐘", false, false},
		{"跑步 30分鐘 明天", "跑步 30分鐘 明天", false, false},
	} {
		got, found, anchored := SplitAtFuture(tt.text, dayAtMon)
		if got != tt.want || found != tt.found || anchored != tt.anchored {
			t.Errorf("SplitAtFuture(%q) = (%q, %v, %v), want (%q, %v, %v)", tt.text, got, found, anchored, tt.want, tt.found, tt.anchored)
		}
	}
}

// TestReplaceDateWordsRejoinsAgain [F1215-50] 接回自驗：刪掉日期片段後殘字黏成新線索（「31前幾天週三」刪完剩「31 週」）→ 再刪一次，
// 每顆按鈕接回都是 (該日, DayOK)，不出第二張卡（reviewer r2 終止回報的觀察）；固定種子的亂拼句全部成立.
func TestReplaceDateWordsRejoinsAgain(t *testing.T) {
	check := func(text string) int {
		bad := 0
		for _, off := range DayCandidatesAt(text, dayAtMon) {
			joined := ReplaceDateWords(text, dayAtMon, mdText(dayAtMon, off))
			if got, st := ParseDayAt(joined, dayAtMon); got != off || st != DayOK {
				bad++
				if bad == 1 {
					t.Errorf("ReplaceDateWords(%q, %s) = %q -> (%d, %d), want (%d, DayOK)", text, mdText(dayAtMon, off), joined, got, st, off)
				}
			}
		}
		return bad
	}
	if _, st := ParseDayAt("三天後 31前幾天週三三天後飯", dayAtMon); st != DayVague {
		t.Fatalf("status = %d, want DayVague", st)
	}
	check("三天後 31前幾天週三三天後飯")
	toks := []string{"三天後", "前幾天", "週三", "31", "今天", "昨天", "明天", "上週", "12/9", "3", "飯", "跑步", "30分鐘", " ", "，", "1/5", "下週三", "這週五", "兩週前", "號", "三", "天", "前", "後"}
	r := rand.New(rand.NewSource(1215))
	badSentences := 0
	for range 20000 / raceSlowdown { // 競態偵測下 2 萬句要跑近兩分鐘，縮成 2 千句
		var b strings.Builder
		for range 3 + r.Intn(6) {
			b.WriteString(toks[r.Intn(len(toks))])
		}
		if text := b.String(); func() bool { _, st := ParseDayAt(text, dayAtMon); return st == DayVague }() && check(text) > 0 {
			badSentences++
		}
	}
	if badSentences > 0 {
		t.Errorf("random sentences with a bad button: %d, want 0", badSentences)
	}
}

// TestSplitAtWeekNote [F1215-46] 句中「下週X / 下個月10號」附註（前面有字、不在句尾）之前那段；句首 / 句尾的不切.
func TestSplitAtWeekNote(t *testing.T) {
	for _, tt := range []struct {
		text, want string
		found      bool
	}{
		{"昨天跑步30分鐘 下週三跑5公里", "昨天跑步30分鐘", true},
		{"前幾天 下週要比賽 跑步 30分鐘", "前幾天", true},
		{"今天跑步 30分鐘 下個月10號要比賽", "今天跑步 30分鐘", true},
		{"下週要比賽 跑步30分鐘", "下週要比賽 跑步30分鐘", false},
		{"跑步30分鐘 下週三", "跑步30分鐘 下週三", false},
	} {
		if got, found := SplitAtWeekNote(tt.text, dayAtMon); got != tt.want || found != tt.found {
			t.Errorf("SplitAtWeekNote(%q) = (%q, %v), want (%q, %v)", tt.text, got, found, tt.want, tt.found)
		}
	}
}

// TestParseDayWeekdayLongRunLinear [F1215-51] 超長連寫星期字（上週三 + 幾千個三）判讀時間要跟長度成正比，不能平方：
// 任何使用者都能送整段連寫字，一則訊息又會掃好幾次；超過一週天數的連寫一律算列舉反問（決策 987d1248 ②）.
// 比的是長度 4 倍時的耗時倍數（線性約 4 倍、平方約 16 倍），不比絕對時間 —— gate 用 -race -cover 跑，絕對門檻會飄.
func TestParseDayWeekdayLongRunLinear(t *testing.T) {
	cost := func(s string) time.Duration { // 三次取最快，壓掉排程雜訊
		best := time.Duration(1<<63 - 1)
		for range 3 {
			start := time.Now()
			ParseDayAt(s, dayAtMon)
			best = min(best, time.Since(start))
		}
		return best
	}
	for _, mk := range []func(n int) string{
		func(n int) string { return "上週三" + strings.Repeat("三", n) },
		func(n int) string { return "這週" + strings.Repeat("一", n) },
		func(n int) string { return "上週三" + strings.Repeat("四", n) + "十分鐘" },
	} {
		short, long := cost(mk(1500)), cost(mk(6000))
		if long > 10*short {
			t.Errorf("ParseDayAt(%s…): 1500 字 %v、6000 字 %v，長度 4 倍耗時 %.1f 倍，want 線性（< 10 倍）",
				string([]rune(mk(4))[:4]), short, long, float64(long)/float64(short))
		}
	}
	if off, st := ParseDayAt("上週三"+strings.Repeat("三", 5000), dayAtMon); st != DayVague {
		t.Errorf("ParseDayAt(上週三 + 5000 個三) = (%d, %d), want DayVague", off, st)
	}
}

// TestParseDayWeekdayRunBoundary [F1215-55] 連寫上限的分界：第一個列舉星期字後面直接相連的星期字 ≤ 8 個時與逐步判斷相同
// （「上週三」+ 8 個「四」+「點跑步」/「十分鐘」→ 記週三，串尾接停字或數字都一樣），≥ 9 個算列舉反問（一週只有 7 天，再長是亂打，決策 987d1248 ②）.
func TestParseDayWeekdayRunBoundary(t *testing.T) {
	if off, st := ParseDayAt("上週三"+strings.Repeat("四", 8)+"點跑步", dayAtMon); off != -5 || st != DayOK {
		t.Errorf("ParseDayAt(上週三 + 8 個四 + 點跑步) = (%d, %d), want (-5, DayOK)", off, st)
	}
	if off, st := ParseDayAt("上週三"+strings.Repeat("四", 9)+"點跑步", dayAtMon); st != DayVague {
		t.Errorf("ParseDayAt(上週三 + 9 個四 + 點跑步) = (%d, %d), want DayVague", off, st)
	}
	// [F1215-56] 串尾接數字（十分鐘）分界相同：走滿上限停在數字上不算列舉（reviewer s1215b R2-01）.
	if off, st := ParseDayAt("上週三"+strings.Repeat("四", 8)+"十分鐘", dayAtMon); off != -5 || st != DayOK {
		t.Errorf("ParseDayAt(上週三 + 8 個四 + 十分鐘) = (%d, %d), want (-5, DayOK)", off, st)
	}
	if off, st := ParseDayAt("上週三"+strings.Repeat("四", 9)+"十分鐘", dayAtMon); st != DayVague {
		t.Errorf("ParseDayAt(上週三 + 9 個四 + 十分鐘) = (%d, %d), want DayVague", off, st)
	}
}

// [F1224-30] 「三日以前」這類寫法照樣反問，但不是日期格式打錯，不附「日期請寫成 12/10」的提示.
func TestParseDayClueAgoNoFormatHint(t *testing.T) {
	for _, text := range []string{"三日以前跑步", "十四日之前跑步", "三日多前跑步"} {
		if off, st := ParseDayAt(text, dayAtMon); off != 0 || st != DayVague {
			t.Errorf("ParseDayAt(%q) = (%d, %v), want (0, DayVague)", text, off, st)
		}
		if BadDateFormat(text, dayAtMon) {
			t.Errorf("BadDateFormat(%q) = true, want false", text)
		}
	}
}

// [F1224-32] 句首「下週…」又寫今天、旁邊還有一個日期：反問卡要有按鈕，按下去就記那天，不再變回計畫.
func TestDayCandidatesNextWeekHeadWithDayWord(t *testing.T) {
	const text = "下週比賽 今天跑步30分鐘 15號也有"
	if _, st := ParseDayAt(text, dayAtMon); st != DayVague {
		t.Fatalf("status = %v, want DayVague", st)
	}
	got := DayCandidatesAt(text, dayAtMon)
	if len(got) == 0 || got[0] != 0 {
		t.Fatalf("candidates = %v, want today first", got)
	}
	picked := ReplaceDateWords(text, dayAtMon, "12/10")
	if off, st := ParseDayAt(picked, dayAtMon); off != -4 || st != DayOK {
		t.Errorf("ParseDayAt(%q) = (%d, %v), want (-4, DayOK)", picked, off, st)
	}
}
