package weather

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// FindPlaces [F1215-60][F1215-61] 句中的官方鄉鎮名（去重、依出現順序）；onlyPlaces = 句子只由地名與分隔字組成且至少一個地名.
// candidates 是天氣資料庫的全部縣市鄉鎮（FindAllDistricts）. 路由（只有地名直接回天氣）與問答（問到的地點帶進天氣背景）共用.
func FindPlaces(text string, candidates []DistrictEntry) ([]PlaceMatch, bool) {
	tokens, only := scanPlaces(text, candidates)
	return distinctPlaces(tokens), only
}

// placeListSeparators [F1215-60] 只有地名的訊息裡，地名之間允許出現的字（「士林 內湖」「士林、內湖」「士林跟內湖」）；
// [F1215-65] 手機上換行分隔的「士林\n內湖」也是只有地名.
const placeListSeparators = " 　、,，/／跟和與与及\n\r\t"

// weatherWords [F1215-63][F1215-64] 句子明說在問天氣的字眼（封閉清單）. 冷、熱只收問句寫法（會冷、冷不冷），
// 不收單字 —— 「熱量」「熱門」「冷凍」不是問天氣. 不在清單的問法（「士林會不會很悶」）問答背景沒有天氣、也不附查天氣按鈕，
// 規則 5 會請使用者傳送位置.
var weatherWords = []string{
	"天氣", "下雨", "降雨", "氣溫", "溫度", "幾度", "預報", "氣象", "濕度", "紫外線", "颱風", "寒流", "下雪", "降溫", "帶傘",
	"會冷", "冷不冷", "會熱", "熱不熱",
}

// MentionsWeather 句中有 weatherWords 任一個.
func MentionsWeather(text string) bool {
	for _, w := range weatherWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// weatherQueryWords [F1215-64] 查天氣句型裡，地名與分隔字以外允許出現的字詞（閉集）. 句子只要多一個不在這裡的字，
// 就不是單純查天氣（「我在內湖 體溫幾度算發燒」「天氣好冷 士林有什麼好吃的」），AI 不可用時不搶，交給問答.
// 地名與用語同字、同長時地名勝（scanWith 先登記地名，同分同 token 數不覆寫）；用語 NEVER 收「地名 + 別的字」這種會整段吞掉地名的寫法.
var weatherQueryWords = []string{
	"天氣", "下雨", "降雨", "降雨機率", "機率", "氣溫", "溫度", "幾度", "預報", "天氣預報", "氣象", "濕度", "紫外線", "颱風", "寒流",
	"下雪", "降溫", "帶傘", "會冷", "冷不冷", "會熱", "熱不熱",
	"的", "得", "嗎", "呢", "啊", "呀", "吧", "喔", "?", "？", "!", "！", "。", "~", "～",
	"如何", "怎樣", "怎麼樣", "好嗎", "會", "會不會", "要", "有沒有", "多少", "給我", "告訴我", "查", "查詢", "查一下", "看", "看一下",
	"請問", "請", "幫我", "我要", "我想", "想", "知道", "都", "一下",
	"今天", "明天", "後天", "現在", "今日", "明日", "這週", "本週", "週末", "早上", "中午", "下午", "晚上", "今晚", "明早",
}

// followUpWords [F1215-66] 只換地點的追問（「那士林呢」「內湖的呢」）裡，地名與分隔字以外允許出現的字詞（封閉清單）.
var followUpWords = []string{"那", "那麼", "那邊", "呢", "的呢", "咧", "?", "？"}

// tomorrowWords [F1215-75] 「明天」的寫法（封閉清單）. 天氣卡的「明天」段就是這一天（白天時段）：
// 收「明早」（早上落在白天時段內）；不收「明晚」—— 白天的預報答不了晚上.
var tomorrowWords = []string{"明天", "明日", "明早"}

// followUpAndTomorrowWords [F1215-75] 追問字加「明天」：「那士林明天呢」「那明天呢」.
var followUpAndTomorrowWords = append(append([]string{}, followUpWords...), tomorrowWords...)

// TomorrowMentions [F1215-78] 句中 tomorrowWords（明天、明日、明早）出現幾次. 恰好一次才是在問明天：
// 「明天的明天呢」「明日的明日呢」是後天，NEVER 拿明天的時段回答（同「明天晚上」交 AI 的理由）.
// 三個字互不包含，逐字計數不會重複算.
func TomorrowMentions(text string) int {
	n := 0
	for _, w := range tomorrowWords {
		n += strings.Count(text, w)
	}
	return n
}

// FollowUpPlaces [F1215-66] 句子只由官方地名、分隔字與追問字組成 → 句中的地名（去重、依出現順序）；否則 nil.
// 只在上一輪剛查過天氣時用（「那士林呢」= 換個地點再查一次）. [F1215-75] 也收「明天」（「那士林明天呢」）.
func FollowUpPlaces(text string, candidates []DistrictEntry) []PlaceMatch {
	tokens, onlyFollowUp := scanWith(text, candidates, followUpAndTomorrowWords)
	if !onlyFollowUp {
		return nil
	}
	return distinctPlaces(tokens)
}

// otherDayWords [F1215-75] 查天氣用語裡「明天白天」以外的時間（封閉清單）. 整句有其中一個（「明天後天會下雨嗎」「那今天明天呢」
// 「明天晚上呢」）就不是明天卡答得了的 —— 交原路（意圖 AI），NEVER 拿明天白天的時段回答別天或晚上（同「明晚」不收的理由）.
var otherDayWords = []string{"今天", "今日", "今晚", "現在", "後天", "這週", "本週", "週末", "晚上"}

// tomorrowFollowUpWords [F1215-75] 「那明天呢」這類只換時間的追問裡允許出現的字詞：追問字、「明天」、查天氣用語（扣掉 otherDayWords）.
var tomorrowFollowUpWords = append(append([]string{}, followUpAndTomorrowWords...),
	slices.DeleteFunc(slices.Clone(weatherQueryWords), func(w string) bool { return slices.Contains(otherDayWords, w) })...)

// TomorrowFollowUp [F1215-75] 句子沒有地名、只由追問字、「明天」、查天氣用語與分隔字組成，且有「明天」
// （「那明天呢」「明天呢」「那明天會下雨嗎」「明天要帶傘嗎」）. 只在上一輪剛查過天氣時用 = 同一個地點，問明天.
// 意圖 AI 的 weather_query 必填地名（registry.go），沒有地點的追問只能在這裡接.
func TomorrowFollowUp(text string) bool {
	return TomorrowMentions(text) == 1 && onlyWords(NormalizePlace(text), tomorrowFollowUpWords)
}

// onlyWords [F1215-75] 整句（去掉分隔字後）可以完全切成 words 裡的字詞.
func onlyWords(text string, words []string) bool {
	rs := []rune(text)
	ok := make([]bool, len(rs)+1)
	ok[0] = true
	for i := range rs {
		if !ok[i] {
			continue
		}
		if strings.ContainsRune(placeListSeparators, rs[i]) {
			ok[i+1] = true
		}
		for _, w := range words {
			if n := utf8.RuneCountInString(w); i+n <= len(rs) && string(rs[i:i+n]) == w {
				ok[i+n] = true
			}
		}
	}
	return len(rs) > 0 && ok[len(rs)]
}

// maxButtonPlaces [F1215-68] 一則回覆最多附幾個「查天氣」按鈕.
const maxButtonPlaces = 3

// buttonNoWeatherWords [F1215-71] 沒有天氣字眼的句子要附按鈕，整句只能由地名、分隔字與這些字組成：追問字、「明天」、「請問」.
// 刻意不收「我想」「我要」「看」「查」「一下」這類常見動詞 —— 地名有同形字（成功、清水、大同、和平），
// 「我想成功」「我要清水」「一下和平」會被當成在問台東成功鎮、台中清水區的天氣（s1215c reviewer R1-01）.
var buttonNoWeatherWords = append(append([]string{}, followUpAndTomorrowWords...), "請問")

// buttonQuestionMarks [F1215-76] 沒有天氣字眼的句子要有其中一個才附按鈕（決策 d740c7e9）：句子在問，才是在問那個地點.
// 「明天成功」「請問成功」「那清水」沒有 —— 成功、清水、和平、大同是同形字，那、明天、請問本身不構成問句（s1215c reviewer R2-02）.
// 代價：「請問內湖」「明天士林」也不附.
var buttonQuestionMarks = []string{"呢", "咧", "?", "？"}

// ButtonPlaces [F1215-68] 沒回天氣的回覆要附「查天氣」按鈕的地點：句中有官方地名，而且有天氣字眼、
// 或整句只由地名、分隔字與 buttonNoWeatherWords 組成且是問句（buttonQuestionMarks）（「那士林呢」「請問內湖呢」）.
// 「我要怎麼成功減重」「士林夜市好吃嗎」「我想成功」「明天成功」不附. 同名鄉鎮各給一個（使用者自己選），最多 maxButtonPlaces 個.
func ButtonPlaces(text string, candidates []DistrictEntry) []DistrictEntry {
	var tokens []PlaceMatch
	if MentionsWeather(text) {
		tokens, _ = FindPlaces(text, candidates)
	} else if !slices.ContainsFunc(buttonQuestionMarks, func(m string) bool { return strings.Contains(text, m) }) {
		return nil
	} else if ts, only := scanWith(text, candidates, buttonNoWeatherWords); only {
		tokens = distinctPlaces(ts)
	}
	var out []DistrictEntry
	for _, t := range NarrowToCommonCity(tokens) {
		for _, e := range t.Entries {
			if len(out) == maxButtonPlaces {
				return out
			}
			if !hasEntry(out, e) {
				out = append(out, e)
			}
		}
	}
	return out
}

// PlaceLabel [F1215-68] 按鈕標籤與問答背景用的地點名：縣市級資料（City「台灣」）只寫縣市，其餘寫 縣市 + 鄉鎮.
func PlaceLabel(e DistrictEntry) string {
	if NormalizePlace(e.City) == "台灣" {
		return e.District
	}
	return e.City + e.District
}

// PlaceQueryText [F1215-68] 按鈕按下去送出的字：一律 City + District 全寫，只對得上這一筆
// （縣市級只送「臺北市」會比對到台北所有區、出候選卡）.
func PlaceQueryText(e DistrictEntry) string {
	return e.City + e.District
}

// WeatherQueryPlaces [F1215-64] 句子只由官方地名、分隔字與查天氣用語組成，且有天氣字眼 → 句中的官方地名（去重、依出現順序）；
// 否則 nil. AI 不可用時的退路只接這種句子（「士林內湖得天氣如何」「今天士林會下雨嗎」）.
func WeatherQueryPlaces(text string, candidates []DistrictEntry) []PlaceMatch {
	if !MentionsWeather(text) {
		return nil
	}
	tokens, onlyWeatherQuery := scanWith(text, candidates, weatherQueryWords)
	if !onlyWeatherQuery {
		return nil
	}
	return distinctPlaces(tokens)
}

// PlaceMatch 句中找到的一個官方地名寫法，與它對得上的鄉鎮（同名鄉鎮在不同縣市時有多筆）.
type PlaceMatch struct {
	Name    string
	Entries []DistrictEntry
}

// aliasIndex 每種寫法對得上的鄉鎮，與最長寫法的字數.
func aliasIndex(candidates []DistrictEntry) (byAlias map[string][]DistrictEntry, longest int) {
	byAlias = make(map[string][]DistrictEntry)
	for _, c := range candidates {
		for _, a := range PlaceAliases(c) {
			if !hasEntry(byAlias[a], c) {
				byAlias[a] = append(byAlias[a], c)
			}
			longest = max(longest, utf8.RuneCountInString(a))
		}
	}
	return byAlias, longest
}

// scanPlaces [F1215-60] 句中的官方鄉鎮名（依出現順序）.
// onlyPlaces = 句子只由地名與 placeListSeparators 組成，且至少一個地名.
func scanPlaces(text string, candidates []DistrictEntry) (tokens []PlaceMatch, onlyPlaces bool) {
	return scanWith(text, candidates, nil)
}

// scanWith 同 scanPlaces，另外允許 fillers 裡的字詞（不算地名）出現在句中；onlyPlaces 改成「只由地名、分隔字與 fillers 組成」.
func scanWith(text string, candidates []DistrictEntry, fillers []string) (tokens []PlaceMatch, onlyPlaces bool) {
	byAlias, longest := aliasIndex(candidates)
	isFiller := make(map[string]bool, len(fillers))
	for _, w := range fillers {
		isFiller[w] = true
		longest = max(longest, utf8.RuneCountInString(w))
	}
	rs := []rune(NormalizePlace(text))
	// 整句一起切（不從左貪心）：「獅潭和平鎮」要切成 獅潭 /和/ 平鎮，而不是先吃掉「和平」剩一個「鎮」.
	// cost[i] = 前 i 字裡沒被地名或分隔字涵蓋的字數（越少越好）；同分取地名數少的（偏好較長的全名：「台北士林」一個，不拆成兩個）.
	const inf = 1 << 30
	n := len(rs)
	cost, count := make([]int, n+1), make([]int, n+1)
	type back struct {
		from int
		tok  *PlaceMatch
	}
	backs := make([]back, n+1)
	for i := 1; i <= n; i++ {
		cost[i] = inf
	}
	relax := func(j, c, k int, b back) {
		if c < cost[j] || c == cost[j] && k < count[j] {
			cost[j], count[j], backs[j] = c, k, b
		}
	}
	for i := 0; i < n; i++ {
		if cost[i] == inf {
			continue
		}
		for l := 1; l <= min(longest, n-i); l++ {
			w := string(rs[i : i+l])
			// 地名先登記：與用語同字同長時 relax 不覆寫，地名勝（TestScanPrefersPlaceOverSameFiller）.
			if es, ok := byAlias[w]; ok {
				relax(i+l, cost[i], count[i]+1, back{from: i, tok: &PlaceMatch{Name: w, Entries: es}})
			}
			if isFiller[w] {
				relax(i+l, cost[i], count[i]+1, back{from: i})
			}
		}
		extra := 1
		if strings.ContainsRune(placeListSeparators, rs[i]) {
			extra = 0
		}
		relax(i+1, cost[i]+extra, count[i], back{from: i})
	}
	for j := n; j > 0; j = backs[j].from {
		if backs[j].tok != nil {
			tokens = append(tokens, *backs[j].tok)
		}
	}
	slices.Reverse(tokens)
	return tokens, cost[n] == 0 && len(tokens) > 0
}

func hasEntry(es []DistrictEntry, c DistrictEntry) bool {
	for _, e := range es {
		if e.City == c.City && e.District == c.District {
			return true
		}
	}
	return false
}

// distinctPlaces 去掉重複的寫法（「士林 士林區」算一個地方）.
func distinctPlaces(tokens []PlaceMatch) []PlaceMatch {
	var out []PlaceMatch
	for _, t := range tokens {
		dup := false
		for _, o := range out {
			if sameEntries(o.Entries, t.Entries) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, t)
		}
	}
	return out
}

func sameEntries(a, b []DistrictEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for _, e := range a {
		if !hasEntry(b, e) {
			return false
		}
	}
	return true
}

// NarrowToCommonCity [F1215-61] 多個地名都只在同一個縣市有（「大安跟信義」都在台北市）→ 每個地名只留那個縣市；
// 沒有共同縣市或共同縣市不只一個（「中山跟信義」台北、基隆都有）→ 照舊全留.
func NarrowToCommonCity(tokens []PlaceMatch) []PlaceMatch {
	var common map[string]bool
	for _, t := range tokens {
		cities := make(map[string]bool)
		for _, e := range t.Entries {
			cities[NormalizePlace(e.City)] = true
		}
		if common == nil {
			common = cities
			continue
		}
		for c := range common {
			if !cities[c] {
				delete(common, c)
			}
		}
	}
	if len(common) != 1 {
		return tokens
	}
	out := make([]PlaceMatch, 0, len(tokens))
	for _, t := range tokens {
		var kept []DistrictEntry
		for _, e := range t.Entries {
			if common[NormalizePlace(e.City)] {
				kept = append(kept, e)
			}
		}
		out = append(out, PlaceMatch{Name: t.Name, Entries: kept})
	}
	return out
}
