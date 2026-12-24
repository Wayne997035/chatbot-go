package fitness

import "testing"

// [F1203-33] TestParseDay 規格 A15：預期值來自需求（今天/昨天/前天、同義詞、未來日、大前天記 -3、兩日衝突）.
func TestParseDay(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		wantOffset int
		wantStatus DayStatus
	}{
		{"yesterday", "昨天跑步 30 分鐘", -1, DayOK},
		{"day before yesterday", "前天", -2, DayOK},
		{"today", "今天", 0, DayOK},
		{"no day word", "跑步", 0, DayNone},
		{"same day twice", "昨天跑步 30 分鐘 昨天游泳 1 公里", -1, DayOK},
		{"yesterday and day before", "昨天跑步 前天游泳", 0, DayConflict},
		{"yesterday and today", "昨天跑步 今天游泳", 0, DayConflict},
		{"three days ago is recordable", "大前天去划船 兩組", -3, DayOK},
		{"yesterday synonym 昨日", "昨日重訓 1 小時", -1, DayOK},
		{"yesterday synonym 昨晚", "昨晚重訓 1 小時", -1, DayOK},
		{"yesterday synonym 昨夜", "昨夜重訓 1 小時", -1, DayOK},
		{"day before synonym 前日", "前日重訓 1 小時", -2, DayOK},
		{"day before synonym 前晚", "前晚重訓 1 小時", -2, DayOK},
		{"today synonym 今日", "今日重訓 1 小時", 0, DayOK},
		{"day word mid sentence", "我昨天去重訓 3組10下", -1, DayOK},
		{"tomorrow is future", "明天跑步 30 分鐘", 0, DayFuture},
		{"day after tomorrow is future", "後天去划船 兩組", 0, DayFuture},
		{"three days ahead is future", "大後天去划船 兩組", 0, DayFuture},
		{"SE48-03 目前日常 is not 前日", "目前日常跑步 30 分鐘", 0, DayNone},
		{"SE48-03 提前日 is not 前日", "提前日跑步 30 分鐘", 0, DayNone},
		{"SE48-03 control 前日 still day before", "前日跑步 30 分鐘", -2, DayOK},
		{"SE48-05 masking must not glue a new day word 昨目前天", "昨目前天跑步 30 分鐘", 0, DayNone},
		{"SE48-05 day word after a masked compound is kept", "提前日前天深蹲 3組", -2, DayOK},
		{"SE48-05 項目 followed by 前天", "項目前天深蹲 3組", -2, DayOK},
		{"節目 followed by 前天", "節目前天跑步30分鐘", -2, DayOK},                               // [F1224-31]
		{"項目 followed by 前天 at the end", "深蹲 3組 項目前天", -2, DayOK},                    // [F1224-31]
		{"事項 目前天天 is not 前天", "事項目前天天跑步", 0, DayNone},                                // [F1224-31]
		{"項目 前天數 is not 前天", "項目前天數 跑步30分鐘", 0, DayNone},                             // [F1224-31]
		{"目前天天 without an item word is not 前天", "我目前天天跑步 30分鐘", 0, DayNone},          // [F1224-31]
		{"next week is future", "下週三跑步 30分鐘", 0, DayFuture},                          // [F1211-10]
		{"next week variant 下周", " 我下周三跑步 30分鐘", 0, DayFuture},                       // [F1211-10]
		{"week after next", "下下週三跑步 30分鐘", 0, DayFuture},                             // [F1211-10]
		{"next week synonym 下星期", "下星期三跑步 30分鐘", 0, DayFuture},                       // [F1211-10]
		{"next week synonym 下禮拜", "下禮拜三跑步 30分鐘", 0, DayFuture},                       // [F1211-10]
		{"next month is future", "下個月跑步 30分鐘", 0, DayFuture},                         // [F1211-10]
		{"next week at the very end is the date", "跑步 30分鐘 下週三", 0, DayFuture},       // [F1211-10]
		{"next weekend at the very end", "跑步 30分鐘 下週末", 0, DayFuture},                // [F1211-10]
		{"next week at the very end with a full stop", "跑步 30分鐘 下週三。", 0, DayFuture}, // [F1211-10]
		{"next week at the very end in brackets", "跑步 30分鐘（下週三）", 0, DayFuture},      // [F1211-10]
		{"next weekend as a note", "跑步 30分鐘 下週末要比賽", 0, DayNone},                     // [F1211-10]
		{"next week as a note after the workout", "跑步 30分鐘 下週要比賽", 0, DayNone},       // [F1211-10]
		{"today with a next month note", "今天跑步 30分鐘 下個月要比賽", 0, DayOK},               // [F1211-10]
		{"下週 inside 樓下週邊 is a place", "樓下週邊跑步 30分鐘", 0, DayNone},                     // [F1211-10]
		{"bare weekday is vague", "週六跑步 30分鐘", 0, DayVague},                          // [F1214-20] 42151119：只寫星期字要反問
		{"future words mixed stay future", "明天 後天 跑步", 0, DayFuture},
		{"past with a mid-sentence future note", "昨天去划船 兩組,明天再來兩組", -1, DayOK}, // [F1215-32] 75e03ffc ②：句中的明天是附註
		{"today with a mid-sentence future note", "今天跑步 明天跑步", 0, DayOK},       // [F1215-32] 75e03ffc ②
		// [F1224-32] 句首「下週…」：後面寫了日詞又有量 → 照那天；其餘照舊是計畫.
		{"next week head, done today", "下週的比賽 我今天跑步30分鐘", 0, DayOK},
		{"next week head, done yesterday", "下週的比賽 我昨天跑步30分鐘", -1, DayOK},
		{"next week head, done the day before", "下週比賽 前天深蹲 3組10下", -2, DayOK},
		{"next week head, done last night", "下個月比賽 昨晚跑步30分鐘", -1, DayOK},
		{"next week head, amount belongs to the plan", "下週跑步30分鐘 今天先休息", 0, DayFuture},
		{"next week head, not today", "下週跑步30分鐘 不是今天", 0, DayFuture},
		{"next week head, days ago is not a day word", "下週比賽 3天前跑步30分鐘", 0, DayFuture},
		{"next week head, M/D is not a day word", "下週比賽 12/10 跑步30分鐘", 0, DayFuture},
		{"next week head, two days", "下週比賽 今天跑步30分鐘 昨天游泳1公里", 0, DayConflict},
		// [F1224-50] 「前天天」是「…前」加「天天」，不是前天；[F1224-51] 「下週的今天」是下週；[F1224-52] 今早算今天做完的.
		{"every day before next week", "下週前天天跑步30分鐘", 0, DayFuture},
		{"every day before next month", "下個月前天天跑步30分鐘", 0, DayFuture},
		{"every day before next wednesday", "下週三前天天跑步30分鐘", 0, DayFuture},
		{"every day before the race next week", "下週比賽前天天跑步30分鐘", 0, DayFuture},
		{"every day before the holiday", "放假前天天跑步30分鐘", 0, DayNone},
		{"fine weather the day before", "前天天氣很好 跑步30分鐘", -2, DayOK},
		{"item and weather", "這項目前天候不佳跑步30分鐘", 0, DayNone},
		{"every day with a modal before the holiday", "放假前天天都會跑步30分鐘", 0, DayNone},
		{"every single day before the race next week", "下週比賽前天天都跑步30分鐘", 0, DayFuture},
		{"weight training every day before the race", "下週比賽前天天重量訓練30分鐘", 0, DayFuture},
		{"rope skipping every day before the race", "下週比賽前天天跳繩30分鐘", 0, DayFuture},
		{"core work every day before the race", "下週比賽前天天都核心訓練20分鐘", 0, DayFuture},
		{"stretching every day before the trip", "出國前天天伸展30分鐘", 0, DayVague},
		{"i ran after dark the day before", "我前天天黑後跑步30分鐘", -2, DayOK},
		{"dark before the race day", "比賽前天天還沒亮就跑步30分鐘", 0, DayVague},
		{"rice bowl the day before", "早餐前天天津飯", 0, DayVague},
		{"naive the day before", "我前天天真以為跑得完 跑步30分鐘", -2, DayOK},
		{"a space between the event and 前", "放假 前天天跑步30分鐘", 0, DayNone},
		{"very hot the day before", "雖然前天天超熱 還是跑步30分鐘", 0, DayVague},
		{"heavy rain the day before", "因為前天天下大雨 在家跑步30分鐘", 0, DayVague},
		{"a bit cold the day before", "不過前天天有點冷 跑步30分鐘", 0, DayVague},
		{"hot body the day before", "前天天熱身體不舒服 還是跑步30分鐘", -2, DayOK},
		{"warm up every day before the race", "下週比賽前天天熱身10分鐘", 0, DayFuture},
		{"snowing the day before", "聽說前天天又下雪 跑步30分鐘", 0, DayVague},
		{"ball games every day before next week", "下週前天天打球30分鐘", 0, DayFuture},
		{"rained the day before", "前天天下雨 跑步30分鐘", -2, DayOK},
		{"thunder the day before", "前天天打雷 在家跑步30分鐘", -2, DayOK},
		{"tempura the day before", "前天天婦羅定食", -2, DayOK},
		{"run after dark the day before", "前天天黑後跑步30分鐘", -2, DayOK},
		{"run after it was all dark the day before", "前天天都黑了才跑步30分鐘", -2, DayOK},
		{"slowly getting dark the day before", "前天天慢慢黑了 跑步30分鐘", -2, DayOK},
		{"three days ago, every word", "大前天天跑步30分鐘", -3, DayOK},
		// 「前天天…」前面緊接一件事、後面不是動作也不是天氣 → 兩種讀法都通，反問.
		{"fine day before or every day", "因為前天天很好 跑步30分鐘", 0, DayVague},
		{"blue sky the day before", "還好前天天空很藍 跑步30分鐘", 0, DayVague},
		{"we had a fine day before", "我們前天天很好就去跑步30分鐘", -2, DayOK},
		{"we visited a temple the day before", "我們前天天后宮走路5公里", -2, DayOK},
		{"every day at the track before the race", "下週比賽前天天到台大操場跑步5公里", 0, DayFuture},
		{"every day rain or shine before the race", "下週比賽前天天風雨無阻跑步5公里", 0, DayFuture},
		{"the day before is stated later", "因為前天天很好 前天跑步30分鐘", 0, DayVague},
		{"rest the day before, every day before the race", "前天休息 比賽前天天到公園跑步30分鐘", 0, DayVague},
		{"fine weather the day before", "因為前天天氣很好 跑步30分鐘", -2, DayOK},
		{"another day is stated", "今天跑步30分鐘 出國前天天伸展", 0, DayVague},
		{"yesterday off, ran the day before", "昨天沒跑 雖然前天天超熱還是跑步30分鐘", 0, DayVague},
		{"sore today, ran the day before", "今天腿好痠 因為前天天很冷還硬跑5公里", 0, DayVague},
		{"ran the day before, rest tomorrow", "雖然前天天超熱還是跑步30分鐘 明天休息", 0, DayConflict},
		{"ran the day before, runs tomorrow", "雖然前天天超熱還是跑步30分鐘 明天跑步1小時", 0, DayConflict},
		{"ran today, every day before the trip, runs tomorrow", "今天跑步30分鐘 出國前天天伸展 明天跑步1小時", 0, DayConflict},
		{"race next week, ran the day before", "下週比賽 雖然前天天超熱還是跑步30分鐘", 0, DayVague},
		{"10K next week, every day before it", "下週10K前天天到公園跑步5公里", 0, DayFuture},
		{"every day before the 10K", "10K前天天到公園跑步5公里", 0, DayVague},
		{"every day before the half marathon in brackets", "練習(半馬)前天天到公園跑步5公里", 0, DayVague},
		{"every day before a race named by its distance", "鐵人113前天天到公園跑步5公里", 0, DayVague},
		{"race next week, only talks about the day before", "下週比賽 還好前天天空很藍", 0, DayFuture},
		{"next week's distance, then ran the day before", "下週比賽10公里 雖然前天天超熱還是跑步30分鐘", 0, DayConflict},
		{"next Wednesday's swim, then ran the day before", "下星期三游泳5公里 雖然前天天超熱還是跑步30分鐘", 0, DayConflict},
		{"next week's distance, then the day before after a space", "下週比賽10公里 前天天超熱還是跑步30分鐘", 0, DayConflict},
		{"next week's distance, then yesterday", "下週比賽10公里 我昨天跑步30分鐘", 0, DayConflict},
		{"next week's distance, then this morning", "下週要跑10公里 今早先跑5公里", 0, DayConflict},
		{"a spaced 10K next week, every day before it", "下週 10K 前天天到公園跑步5公里", 0, DayConflict},
		{"a spaced 10K, every day before it", "10K 前天天到公園跑步5公里", 0, DayVague},
		{"a spaced exam next week, every day before it", "下週考 TOEIC 前天天到公園跑步5公里", 0, DayVague},
		{"a new phrase after a space", "我比賽完 前天天超熱還是跑步30分鐘", -2, DayOK},
		{"fine weather three days ago", "因為大前天天氣很好 跑步30分鐘", -3, DayOK},
		{"a school ending in 大", "下週考台大前天天到公園跑步5公里", 0, DayFuture},
		{"a school ending in 大, no next week", "考台大前天天到公園跑步5公里", 0, DayVague},
		{"cold the day before", "前天氣溫很低 跑步30分鐘", -2, DayOK},
		{"asthma the day before", "前天氣喘發作 只跑步10分鐘", -2, DayOK},
		{"air fried the day before", "我前天氣炸雞胸 跑步30分鐘", -2, DayOK},
		{"off the waiting list the day before", "前天候補上瑜珈課60分鐘", -2, DayOK},
		{"cold before going out", "出門前天氣溫很低 跑步30分鐘", 0, DayVague},
		{"every day before reporting in", "報到前天天伸展30分鐘", 0, DayVague},
		{"the event is tomorrow", "明天出國 出國前天天伸展30分鐘", 0, DayConflict},
		{"item and dusk", "這項目前天黑跑步30分鐘", 0, DayNone},
		{"weather before leaving", "出門前天候不佳跑步30分鐘", 0, DayNone},
		{"today of next week", "下週的今天跑步30分鐘", 0, DayFuture},
		{"today right after next week", "下週今天跑步30分鐘", 0, DayFuture},
		{"next week head, done this morning", "下週比賽 今早跑步30分鐘", 0, DayNone},
		{"next week head, tonight is still ahead", "下週比賽 今晚跑步30分鐘", 0, DayFuture},
		{"today first, next week last", "今天跑步 30分鐘 比賽在下週", 0, DayOK},
		{"yesterday first, next week last", "昨天跑步 30分鐘，下週三。", -1, DayOK},
		{"empty", "", 0, DayNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotOffset, gotStatus := ParseDay(tt.text)
			if gotOffset != tt.wantOffset || gotStatus != tt.wantStatus {
				t.Errorf("ParseDay(%q) = (%d, %d), want (%d, %d)", tt.text, gotOffset, gotStatus, tt.wantOffset, tt.wantStatus)
			}
		})
	}
}
