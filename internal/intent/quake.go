package intent

import "time"

// QuakeQuery 想知道地震或海嘯實際發生的情況；開關通知是 QuakeOn、QuakeOff.
const QuakeQuery = "quake_query"

// quakeTimeLayout quake_query 的 from、to 格式（台灣時間，到分鐘）.
const quakeTimeLayout = "2006-01-02 15:04"

// QuakeRange 把 quake_query 的 from、to 換成查詢範圍：OriginTime >= from 且 < to（結束那一分鐘算在內，所以 to 多加一分鐘）.
// 沒給時間回 ok=false；格式在 Parse 驗過，這裡解析不了也回 ok=false.
func QuakeRange(args map[string]string) (from, to time.Time, ok bool) {
	rawFrom, rawTo, ok := DateRange(args)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	f, errF := time.ParseInLocation(quakeTimeLayout, rawFrom, taipei)
	t, errT := time.ParseInLocation(quakeTimeLayout, rawTo, taipei)
	if errF != nil || errT != nil {
		return time.Time{}, time.Time{}, false
	}
	return f, t.Add(time.Minute), true
}
