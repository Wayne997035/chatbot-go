package fitness

import (
	"regexp"
	"strconv"
	"strings"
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

// CountSetsRule [F1203-02] 規則退路：數文字裡的「N組」「N秒」，不認動作名、不看「N下」。
// 文字先 normalize（中文數字轉阿拉伯；「一百五」這類模稜兩可的寫法原樣保留，數不到）並逐行處理；
// 沒有任何「N組」（總組數為 0）回 ok=false.
func CountSetsRule(text string) (SetCount, bool) {
	s := normalize(text)
	var c SetCount
	for _, line := range strings.Split(s, "\n") {
		prev := 0
		for _, loc := range countSetsRe.FindAllStringSubmatchIndex(line, -1) {
			n, err := strconv.Atoi(line[loc[2]:loc[3]])
			if err != nil || n <= 0 || n > maxCountedSets {
				prev = loc[1]
				continue
			}
			if hasEachSideWord(line[prev:loc[0]]) {
				n *= eachSideFactor
			}
			c.Sets += n
			prev = loc[1]
		}
	}
	for _, m := range countSecondsRe.FindAllStringSubmatch(s, -1) {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			c.Seconds += v
		}
	}
	if c.Sets == 0 {
		return SetCount{}, false
	}
	return c, true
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
