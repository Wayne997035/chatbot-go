package intent

import (
	"regexp"
	"time"
)

// 本檔是 weather_query 的日期範圍參數：格式驗證、跨鍵檢查與取值.

// weather_query 的日期範圍鍵名.
const (
	ArgFrom = "from"
	ArgTo   = "to"
)

// maxRangeDays from 到 to 的日曆日差上限（不含頭）.
const maxRangeDays = 62

const dateLayout = "2006-01-02"

var dateShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

var quakeTimeShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$`)

// validDate [F1221-04] YYYY-MM-DD 且是真實存在的日期.
func validDate(val, _ string) bool {
	if !dateShape.MatchString(val) {
		return false
	}
	_, err := time.Parse(dateLayout, val)
	return err == nil
}

// weatherCross [F1221-04] weather_query 的跨鍵檢查：from、to 同有同無；place 或 from 至少一個；from ≤ to 且相差 ≤ 62 天.
func weatherCross(args map[string]string) bool {
	from, hasFrom := args[ArgFrom]
	to, hasTo := args[ArgTo]
	if hasFrom != hasTo {
		return false
	}
	if _, hasPlace := args["place"]; !hasPlace && !hasFrom {
		return false
	}
	if !hasFrom || !hasTo { // 到這裡 from、to 同有同無，只有「都有」才需要比日期.
		return true
	}
	f, errF := time.Parse(dateLayout, from)
	t, errT := time.Parse(dateLayout, to)
	if errF != nil || errT != nil || t.Before(f) {
		return false
	}
	return t.Sub(f) <= maxRangeDays*24*time.Hour
}

// validQuakeTime [F1223-10] YYYY-MM-DD HH:MM 且是真實存在的時刻（24:00 不收）.
func validQuakeTime(val, _ string) bool {
	if !quakeTimeShape.MatchString(val) {
		return false
	}
	_, err := time.Parse(quakeTimeLayout, val)
	return err == nil
}

// quakeCross [F1223-10] quake_query 的跨鍵檢查：from、to 同有同無（都沒有也可以）；from 不晚於 to；不設天數上限.
func quakeCross(args map[string]string) bool {
	from, hasFrom := args[ArgFrom]
	to, hasTo := args[ArgTo]
	if hasFrom != hasTo {
		return false
	}
	if !hasFrom {
		return true
	}
	f, errF := time.Parse(quakeTimeLayout, from)
	t, errT := time.Parse(quakeTimeLayout, to)
	return errF == nil && errT == nil && !t.Before(f)
}

// DateRange [F1221-04] from、to 都有才回 ok；值已在 Parse 驗過格式，這裡不重驗.
func DateRange(args map[string]string) (from, to string, ok bool) {
	from, hasFrom := args[ArgFrom]
	to, hasTo := args[ArgTo]
	if !hasFrom || !hasTo {
		return "", "", false
	}
	return from, to, true
}
