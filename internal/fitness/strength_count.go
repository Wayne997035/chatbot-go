package fitness

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SetCount [F1203-02] 規則退路數出的組數與秒數（不認動作名）.
type SetCount struct {
	Sets    int
	Seconds float64
}

// eachSideWords 出現在某個「N組」前面（上一個「N組」結尾或行首起算）時，該 N 左右各算一組.
// 「單邊」「單手」不在內：只描述一側，不必然兩側都做.
var eachSideWords = []string{
	"左右",
	"兩邊各", "兩側各", "雙邊各",
}

// eachSideFactor 單邊動作左右各做一次 → 該組數乘幾.
const eachSideFactor = 2

var (
	countSetsRe    = regexp.MustCompile(`(\d+)\s*組`)
	countSecondsRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*秒`)
)

// CountSetsRule [F1203-02][F1203-32] 規則退路：數文字裡的「N組」「N秒」，不認動作名、不看「N下」。
// 文字先 normalize（中文數字轉阿拉伯；「一百五」這類模稜兩可的寫法原樣保留，數不到）並逐行處理。
// 計時組：「N組」到下一個「N組」（或行尾）之間的片段含「N秒」、不含「下」（次數句型）、不含「休息」，
// 或「N秒」緊鄰在「N組」前面（中間只隔空白）且該「N秒」前面緊鄰不是「休息」、也沒被前一個「N組」認領過 →
// 該組是計時組：不加進 Sets，秒數 += N × （左右各?2:1）× 秒，該「N秒」不再進全文加總；
// 是否計時交給 timedBy（與 EstimateFromExercises 同一份判準）。其餘「N秒」照舊全文加總。
// 沒有任何「N組」且沒有計時組回 ok=false.
func CountSetsRule(text string) (SetCount, bool) {
	s := normalize(text)
	var c SetCount
	secLocs := countSecondsRe.FindAllStringSubmatchIndex(s, -1)
	consumed := make([]bool, len(secLocs))
	timedGroups := 0
	base := 0
	for _, line := range strings.Split(s, "\n") {
		setLocs := countSetsRe.FindAllStringSubmatchIndex(line, -1)
		prev := 0
		for gi, loc := range setLocs {
			n, err := strconv.Atoi(line[loc[2]:loc[3]])
			if err != nil || n <= 0 || n > maxCountedSets {
				prev = loc[1]
				continue
			}
			if hasEachSideWord(line[prev:loc[0]]) {
				n *= eachSideFactor
			}
			segEnd := len(line)
			if gi+1 < len(setLocs) {
				segEnd = setLocs[gi+1][0]
			}
			if si := timedSecondsIndex(s, secLocs, consumed, base+loc[0], base+loc[1], base+segEnd); si >= 0 {
				consumed[si] = true
				timedGroups++
				c.Seconds += float64(n) * secondsAt(s, secLocs[si])
			} else {
				c.Sets += n
			}
			prev = loc[1]
		}
		base += len(line) + 1
	}
	for i, loc := range secLocs {
		if !consumed[i] {
			c.Seconds += secondsAt(s, loc)
		}
	}
	if c.Sets == 0 && timedGroups == 0 {
		// [F1203-52] 沒有組數也沒有計時組：只有「動作詞加重量加 1下」記一組；只有次數（N 至少 2）不猜.
		if hasOneRepWithWeight(text) {
			c.Sets = oneRepSets
			return c, true
		}
		return SetCount{}, false
	}
	return c, true
}

// oneRepSets [F1203-52] 「硬舉 140kg 1下」這種只寫一下的句子算幾組.
const oneRepSets = 1

// secondsAt 取「N秒」比對結果的秒數（解析失敗當 0）.
func secondsAt(s string, loc []int) float64 {
	v, err := strconv.ParseFloat(s[loc[2]:loc[3]], 64)
	if err != nil {
		return 0
	}
	return v
}

// timedSecondsIndex [F1203-32] 這個「N組」（s[setStart:setEnd]，後段到 segEnd）有沒有對應的計時秒數；回傳 secLocs 的索引，沒有回 -1。
// 先看緊鄰在後面的（「3組 每組30秒」，兩者之間只能有空白、一個分隔標點、一個連接詞，見 adjacentAfterSets），再看緊鄰在前面的「30秒 3組」；
// 後段含「下」視為有次數（timedBy 判不成計時）；中間隔了動作名或「休息」的秒數不是這個 N組 的.
func timedSecondsIndex(s string, secLocs [][]int, consumed []bool, setStart, setEnd, segEnd int) int {
	seg := s[setEnd:segEnd]
	reps := 0
	if strings.Contains(seg, "下") {
		reps = 1
	}
	for i, loc := range secLocs {
		if !consumed[i] && loc[0] >= setEnd && loc[1] <= segEnd && adjacentAfterSets(s[setEnd:loc[0]]) && timedBy(secondsAt(s, loc), reps) {
			return i
		}
	}
	for i, loc := range secLocs {
		if consumed[i] || loc[1] > setStart || strings.TrimSpace(s[loc[1]:setStart]) != "" || strings.Contains(s[loc[0]:setStart], "\n") {
			continue
		}
		if strings.HasSuffix(strings.TrimRight(s[:loc[0]], " \t\u3000"), "休息") {
			continue
		}
		if timedBy(secondsAt(s, loc), reps) {
			return i
		}
	}
	return -1
}

// adjacentAfterSets 「N組」與後面的「N秒」緊鄰：中間只能有空白、最多一個分隔標點（，, 、 ； ;）、
// 最多一個連接詞（每組、各、x、×），其他字（動作名、休息）都不算.
func adjacentAfterSets(gap string) bool {
	g := strings.TrimSpace(gap)
	if r, size := utf8.DecodeRuneInString(g); strings.ContainsRune("，,、；;", r) {
		g = strings.TrimSpace(g[size:])
	}
	for _, w := range []string{"每組", "各", "x", "×"} {
		if rest, ok := strings.CutPrefix(g, w); ok {
			g = strings.TrimSpace(rest)
			break
		}
	}
	return g == ""
}

// maxCountedSets 單一「N組」的 N 上限；比這大的數字視為不是組數（避免 Atoi 之後乘法溢位，總量上限由 EstimateFromCount 擋）.
const maxCountedSets = 1000

func hasEachSideWord(segment string) bool {
	for _, w := range eachSideWords {
		if strings.Contains(segment, w) {
			return true
		}
	}
	return false
}
