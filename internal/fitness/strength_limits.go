package fitness

import (
	"chatbot-go/internal/storage/database/workout"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 超限判斷（決策 506208d7）：全部沿用 strength_calc.go 與 strength_ai.go 既有的範圍常數，不新增門檻.
// 第 1 層 strengthAnswerExceeds 看 AI 的答案；第 2 層 ExceedsStrengthLimits 看規則讀得到的字面.

// strengthAnswerExceeds [F1204-25] AI 的答案結構合格（kind 為 strength、數字皆整數且非負、至少 1 個動作）、
// 但任一數值超出既有上限：動作數、單一動作的組數 / 次數 / 秒數 / 重量、有效總組數、估算分鐘、total_minutes.
// 全為 0、負數、非整數、空動作、非 JSON、未知 kind 都不是超限（那是 AI 失敗，照舊）.
func strengthAnswerExceeds(text string) bool {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return false
	}
	var a strengthAnswer
	if json.Unmarshal([]byte(text[start:end+1]), &a) != nil || a.Kind != StrengthKindStrength {
		return false
	}
	if math.IsNaN(a.TotalMinutes) || a.TotalMinutes < 0 {
		return false
	}
	ex, ok := a.cleanExercises()
	if !ok || len(ex) == 0 || !exercisesNonNegative(ex) {
		return false
	}
	return a.TotalMinutes > maxStrengthMinutes || exercisesExceed(ex)
}

// exercisesNonNegative 每個動作的數字都 >= 0 且重量不是 NaN / Inf.
func exercisesNonNegative(ex []workout.Exercise) bool {
	for i := range ex {
		e := &ex[i]
		if e.Sets < 0 || e.Reps < 0 || e.Seconds < 0 || e.WeightKG < 0 || math.IsNaN(e.WeightKG) || math.IsInf(e.WeightKG, 0) {
			return false
		}
	}
	return true
}

// exercisesExceed 動作數、任一動作的欄位、有效總組數、依組數與秒數估算的分鐘（算法同 EstimateFromExercises）任一超出上限.
func exercisesExceed(ex []workout.Exercise) bool {
	if len(ex) > maxStrengthExercises {
		return true
	}
	sets, seconds := 0, 0.0
	for i := range ex {
		e := &ex[i]
		if e.Sets > maxExerciseSets || e.Reps > maxExerciseReps || e.Seconds > maxExerciseSeconds || e.WeightKG > maxExerciseWeightKG {
			return true
		}
		if isTimed(e) {
			seconds += timedSeconds(e)
		} else {
			sets += effectiveSets(e)
		}
	}
	return sets > maxStrengthTotalSets || round1(float64(sets)*MinutesPerSet+seconds/60) > maxStrengthMinutes
}

// 規則字面的數字句型（對 normalize 後的文字，第 1 組是數字）：「N公斤」「Nkg」同 strengthWeightRe 的型；組、下、秒同 countSetsRe 與 strengthRepsRe 的型.
var (
	limitWeightRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(?:公斤|kg)`)
	limitRepsRe   = regexp.MustCompile(`(\d+)\s*下`)
)

// ExceedsStrengthLimits [F1204-26] 規則讀得到的字面超出同一組上限：重量、組數、次數、每組秒數、單一計時組的時間任一超限.
// 純函式、只讀 normalize 後的字串；字面解析失敗或溢位的不算.
// 不看有沒有重訓訊號（那由呼叫端的 fallbackOK 決定）.
func ExceedsStrengthLimits(text string) bool {
	s := normalize(text)
	return literalOver(limitWeightRe, s, maxExerciseWeightKG, "") ||
		literalOver(countSetsRe, s, maxExerciseSets, "") ||
		literalOver(limitRepsRe, s, maxExerciseReps, notRepsNextChars) ||
		literalOver(countSecondsRe, s, maxExerciseSeconds, "") ||
		perSetTimeOverLimit(s) ||
		totalMinutesOverLimit(text) ||
		timedSingleOverLimit(text, s)
}

// limitPerSetTimeRe [F1204-31] 「每組2小時」「每組90分鐘」：每組後只隔空白就是數字（「每組休息2分鐘」不比對）；第 1 組數字、第 2 組單位.
var limitPerSetTimeRe = regexp.MustCompile(`每組\s*(\d+(?:\.\d+)?)\s*個?\s*(小時|鐘頭|分鐘|分)`)

// perSetTimeOverLimit [F1204-31] 每組時間寫成小時 / 分鐘（組數退路只數組與秒，讀不到）（決策 542908f9）.
// P1：每組時間換成秒超過每組秒數上限；P2：「N組」到下一個「N組」或行尾之間的第一個每組時間，組數 × 每組分鐘超過重訓總分鐘上限
// （第 1 層對同一組數字也是組數 × 每組秒數估算）.不乘「左右」（少擋不誤擋）；s 為 normalize 後文字，解析失敗不算.
func perSetTimeOverLimit(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		for _, m := range limitPerSetTimeRe.FindAllStringSubmatch(line, -1) {
			if perSetMin, ok := perSetMinutes(m[1], m[2]); ok && perSetMin*60 > maxExerciseSeconds {
				return true
			}
		}
		setLocs := countSetsRe.FindAllStringSubmatchIndex(line, -1)
		for gi, loc := range setLocs {
			sets, err := strconv.Atoi(line[loc[2]:loc[3]])
			if err != nil || sets <= 0 || sets > maxCountedSets {
				continue
			}
			segEnd := len(line)
			if gi+1 < len(setLocs) {
				segEnd = setLocs[gi+1][0]
			}
			m := limitPerSetTimeRe.FindStringSubmatch(line[loc[1]:segEnd])
			if m == nil {
				continue
			}
			if perSetMin, ok := perSetMinutes(m[1], m[2]); ok && float64(sets)*perSetMin > maxStrengthMinutes {
				return true
			}
		}
	}
	return false
}

// perSetMinutes 數字加單位換成分鐘（小時、鐘頭 × 60）；數字解析失敗回 false.
func perSetMinutes(num, unit string) (float64, bool) {
	n, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0, false
	}
	if unit == "小時" || unit == "鐘頭" {
		n *= 60
	}
	return n, true
}

// totalMinutesOverLimit [F1204-31] 句子寫的總時間超過重訓總分鐘上限（「深蹲 3組 共400分鐘」；組數退路只數組與秒，讀不到）.
// 句子帶非重訓活動名（跑步、游泳…）時 Parse 讀到的時間屬於那個活動，不當重訓總時間（裁決 g#2）.
func totalMinutesOverLimit(text string) bool {
	p := Parse(text)
	return (p.Activity == nil || isStrengthOrRowing(p.Activity)) && p.DurationMin > maxStrengthMinutes
}

// isStrengthOrRowing 活動是重訓或划船（與 NeedsStrengthAI 同一組名稱）.
func isStrengthOrRowing(a *Activity) bool {
	return a.Name == "重訓" || a.Name == "划船"
}

// literalOver re 的第 1 組數字（解析失敗、溢位不算）大於 limit；skipNext 內的字緊接在比對結果後面時不算（「3下午」）.
func literalOver(re *regexp.Regexp, s string, limit float64, skipNext string) bool {
	for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
		n, err := strconv.ParseFloat(s[loc[2]:loc[3]], 64)
		if err != nil || n <= limit {
			continue
		}
		if skipNext != "" {
			if next, _ := utf8.DecodeRuneInString(s[loc[1]:]); next != utf8.RuneError && strings.ContainsRune(skipNext, next) {
				continue
			}
		}
		return true
	}
	return false
}

// timedSingleOverLimit [F1204-26][F1204-31] 只有一個計時組：沒有活動名、詞表（含器材詞）命中且動作詞至多一個、沒有組 / 下句型、不是「動作詞加重量加 1下」、
// 沒有「N秒」，而時間換成秒超過每組秒數上限（「棒式 2小時」「單槓懸吊 2小時」）.讀法同語料 oracle（strength_corpus_test.go）：詞加時間、沒有其他可數的 = 一個計時組.
// 器材詞也算（裁決 g#1，決策 542908f9 ④）；多個動作詞加總時間（「深蹲 硬舉 臥推 共2小時」）不是單一計時組，不判.
func timedSingleOverLimit(text, s string) bool {
	p := Parse(text)
	return p.Activity == nil && HasStrengthLexicon(text) && strengthActionWordCount(text) <= 1 &&
		!hasCountPattern(s) && !hasOneRepWithWeight(text) && !countSecondsRe.MatchString(s) &&
		p.DurationMin*60 > maxExerciseSeconds
}

// strengthActionWordCount [F1204-26] 動作詞表（不含器材詞）在 normalize 後文字裡的詞數：每個詞的每次出現是一個區間，
// 有任一字重疊的區間併成一個（「肩推舉」的「肩推」與「推舉」算 1 個）；同詞出現兩次、區間不重疊算 2 個.
func strengthActionWordCount(text string) int {
	s := normalize(text)
	var spans [][2]int
	for _, w := range strengthActionWords {
		for from := 0; ; {
			i := strings.Index(s[from:], w)
			if i < 0 {
				break
			}
			spans = append(spans, [2]int{from + i, from + i + len(w)})
			from += i + 1 // 退一個位元組找重疊出現（「棒式棒式」每個都算）
		}
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	count, curEnd := 0, -1
	for _, sp := range spans {
		if sp[0] >= curEnd {
			count++
			curEnd = sp[1]
		} else if sp[1] > curEnd {
			curEnd = sp[1]
		}
	}
	return count
}
