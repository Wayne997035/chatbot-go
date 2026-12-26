package fitness

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// strengthEquipmentWords [F1203-51] 重訓器材詞（小寫、子字串比對）。只有器材不算動作：「我買了 20公斤啞鈴」不是紀錄.
var strengthEquipmentWords = []string{
	"啞鈴", "槓鈴", "壺鈴", "彈力帶", "史密斯", "龍門架", "藥球", "單槓", "雙槓",
	"dumbbell", "barbell", "kettlebell",
}

// strengthActionWords [F1203-51] 重訓動作詞（小寫、子字串比對）.
// 刻意不收單字「推」「舉」「蹲」「飛鳥」（鳥類）「下拉」（下拉選單）「核心」「划船」（已在運動名別名，單獨照舊）.
var strengthActionWords = []string{
	"肩推", "上舉", "推舉", "臥推", "深蹲", "硬舉", "伏地挺身", "引體向上", "仰臥起坐", "捲腹",
	"棒式", "平板支撐", "弓箭步", "彎舉", "側平舉", "前平舉", "聳肩", "腿推", "腿舉", "臀推",
	"抬腿", "夾胸", "反向飛鳥", "高位下拉", "滑輪下拉", "山羊挺身",
	"squat", "deadlift", "bench press",
	"pushup", "push-up", "pullup", "pull-up", "plank", "lunge",
}

// strengthLexicon 重訓詞表 = 器材詞 + 動作詞（HasStrengthLexicon 的比對範圍，行為不變）.
var strengthLexicon = append(append([]string{}, strengthEquipmentWords...), strengthActionWords...)

// strengthSetsRe 「N組」句型（對 normalize 後的文字）.
var strengthSetsRe = regexp.MustCompile(`\d+\s*組`)

// strengthRepsRe 「N下」句型：N 至少 2（排除「等一下」「看一下」的 1 下）。
// RE2 沒有 lookahead，「下」後一字的排除由 hasRepsPattern 用程式碼判斷.
var strengthRepsRe = regexp.MustCompile(`(?:[2-9]|\d{2,})\s*下`)

// notRepsNextChars 「N下」後面接這些字時是別的意思（3下午、2下班、1下雨 ...），不算次數.
const notRepsNextChars = "午班雨去來面載個週周次"

// HasStrengthLexicon [F1203-01] 文字含重訓動作詞表任一詞（只看詞表，不看句型）；
// webhook 組的退路條件 fallbackOK 用它。比對對象是 normalize 後的文字（小寫、全形轉半形）.
func HasStrengthLexicon(text string) bool {
	s := normalize(text)
	for _, w := range strengthLexicon {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// hasCountPattern 文字含「N組」或「N下」句型（N 為 2 以上且「下」後一字不在排除字內）.
func hasCountPattern(s string) bool {
	return strengthSetsRe.MatchString(s) || hasRepsCount(s)
}

// hasRepsCount [F1203-51] 文字含「N下」句型（N 至少 2，且「下」後一字不在排除字內）.
func hasRepsCount(s string) bool {
	for _, loc := range strengthRepsRe.FindAllStringIndex(s, -1) {
		next, _ := utf8.DecodeRuneInString(s[loc[1]:])
		if next == utf8.RuneError || !strings.ContainsRune(notRepsNextChars, next) {
			return true
		}
	}
	return false
}

// LooksLikeStrength [F1203-01] 文字像重訓句（動作詞 ∨ 組/下句型）.
func LooksLikeStrength(text string) bool {
	return HasStrengthLexicon(text) || hasCountPattern(normalize(text)) || hasOneRepWithWeight(text)
}

// 活動表（activities）裡重訓與划船的正名；兩者同屬走重訓路徑的活動.
const (
	StrengthActivityName = "重訓"
	RowingActivityName   = "划船"
)

// IsStrengthActivity [F1225-42] 文字（先經 normalize）對到的活動是重訓或划船.
func IsStrengthActivity(text string) bool {
	a := FindActivity(normalize(text))
	return a != nil && isStrengthOrRowing(a)
}

// isStrengthOrRowing 活動是重訓或划船.
func isStrengthOrRowing(a *Activity) bool {
	return a.Name == StrengthActivityName || a.Name == RowingActivityName
}

// NeedsStrengthAI [F1203-01] 文字該交給 AI 解析：含組/下句型 ∧（動作詞 ∨ 活動為重訓/划船）.
func NeedsStrengthAI(text string) bool {
	s := normalize(text)
	if !hasCountPattern(s) && !hasOneRepWithWeight(text) {
		return false
	}
	return HasStrengthLexicon(text) || IsStrengthActivity(text)
}

// recordUnitRe [F1203-38] 「N秒」「N次」句型（對 normalize 後的文字）.
var recordUnitRe = regexp.MustCompile(`\d+\s*[秒次]`)

// HasRecordSignal [F1203-38] 句子帶紀錄訊號（有數字加單位）：時間/小時/半小時/距離/熱量、N組、N下（N 至少 2）、N秒、N次.
// 「1下」「兩個啞鈴」「五公斤」「3點」都不算；決定性、不叫 AI.
func HasRecordSignal(text string) bool {
	if Parse(text).HasAmount() {
		return true
	}
	s := normalize(text)
	return hasCountPattern(s) || recordUnitRe.MatchString(s) || hasOneRepWithWeight(text)
}

// strengthWeightRe [F1203-51] 重量句型「N公斤」「N kg」（對 normalize 後的文字；磅不支援）.
var strengthWeightRe = regexp.MustCompile(`\d+(?:\.\d+)?\s*(?:公斤|kg)`)

// oneRepRe [F1203-51] 「1下」句型（1 前面不能是數字，避免吃到 11下、21下）.
var oneRepRe = regexp.MustCompile(`(?:^|\D)1\s*下`)

// HasStrengthActionWord [F1203-51] 文字含重訓動作詞（不含器材詞）.
func HasStrengthActionWord(text string) bool {
	s := normalize(text)
	for _, w := range strengthActionWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// hasOneRepWithWeight [F1203-51] 動作詞 ∧ 重量 ∧「1下」：算一組一下（「硬舉 140kg 1下」）.
// 「1下」後一字不在 notRepsNextChars 內，且原句沒有「一下」（normalize 會把「一下」轉成「1下」，
// 所以「做一下深蹲 60公斤」「看一下」要看原文排除）.
func hasOneRepWithWeight(text string) bool {
	if strings.Contains(text, "一下") || !HasStrengthActionWord(text) {
		return false
	}
	s := normalize(text)
	if !strengthWeightRe.MatchString(s) {
		return false
	}
	for _, loc := range oneRepRe.FindAllStringIndex(s, -1) {
		next, _ := utf8.DecodeRuneInString(s[loc[1]:])
		if next == utf8.RuneError || !strings.ContainsRune(notRepsNextChars, next) {
			return true
		}
	}
	return false
}

// NeedsSetsAnswer [F1203-51] 動作詞加重量，但完全沒有可數的東西（沒組數、次數、秒數、時間、1下）→ 該回問組數.
func NeedsSetsAnswer(text string) bool {
	return HasStrengthActionWord(text) &&
		strengthWeightRe.MatchString(normalize(text)) &&
		!HasRecordSignal(text)
}

// RepsOnlyNeedsSets [F1203-51] 重訓詞加重量，只有次數（N 至少 2）沒有組數、秒數、時間 → 該回問組數，不猜一組.
// 比對範圍用 HasStrengthLexicon（含器材詞）：規格範例「槓鈴 20公斤 空槓 10下」只有器材詞，
// 而「N下」本身已是明確的重訓計數訊號；「只有器材沒有任何計數」才需要排除器材（見 NeedsSetsAnswer）.
func RepsOnlyNeedsSets(text string) bool {
	s := normalize(text)
	return HasStrengthLexicon(text) &&
		strengthWeightRe.MatchString(s) &&
		hasRepsCount(s) &&
		!strengthSetsRe.MatchString(s) &&
		!countSecondsRe.MatchString(s) &&
		!Parse(text).HasAmount()
}
