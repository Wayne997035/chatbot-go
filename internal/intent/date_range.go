package intent

// 本檔是 weather_query 日期範圍的跨 leaf 契約；詳見 .implement/weekwx/contract.md. 目前只有 stub，實作由第二棒 C 負責.

// [F1221-20] stub:由第二棒 C 實作（args 鍵名常數 ArgFrom / ArgTo）.
const (
	ArgFrom = "from"
	ArgTo   = "to"
)

// [F1221-20] stub:由第二棒 C 實作.
func DateRange(_ map[string]string) (from, to string, ok bool) {
	return "", "", false
}
