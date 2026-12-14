package nutrition

import (
	"fmt"
	"time"
)

// Taipei 台灣時區；載入失敗時用固定 +8.
var Taipei = loadTaipei()

func loadTaipei() *time.Location {
	if loc, err := time.LoadLocation("Asia/Taipei"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*60*60)
}

// DayRange 回傳 t 所在台灣日期的 [00:00, 隔天 00:00).
func DayRange(t time.Time) (from, to time.Time) {
	local := t.In(Taipei)
	from = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, Taipei)
	return from, from.AddDate(0, 0, 1)
}

// DayPrefix [F1203-34][F1214-17] 不是今天的紀錄一律寫日期「M/D 的」（例 12/9 的，含昨天與前天；餐與運動共用）；今天與未來回空字串.
func DayPrefix(at, now time.Time) string {
	today, _ := DayRange(now)
	day, _ := DayRange(at)
	if !day.Before(today) {
		return ""
	}
	local := day.In(Taipei)
	return fmt.Sprintf("%d/%d 的", int(local.Month()), local.Day())
}
