package nutrition

import "time"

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

// DayPrefix [F1203-34] 不是今天的紀錄加上「昨天的」「前天的」（餐與運動共用；今天或更早/更晚回空字串）.
func DayPrefix(at, now time.Time) string {
	today, _ := DayRange(now)
	day, _ := DayRange(at)
	switch int(today.Sub(day).Hours() / 24) {
	case 1:
		return "昨天的"
	case 2:
		return "前天的"
	default:
		return ""
	}
}
