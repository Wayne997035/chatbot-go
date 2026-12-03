package fitness

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// strengthLexicon 重訓動作詞表（小寫、子字串比對）.
// 刻意不收單字「推」「舉」「蹲」「飛鳥」（鳥類）「下拉」（下拉選單）「核心」「划船」（已在運動名別名，單獨照舊）.
var strengthLexicon = []string{
	// 器材
	"啞鈴", "槓鈴", "壺鈴", "彈力帶", "史密斯", "龍門架", "藥球", "單槓", "雙槓",
	// 動作
	"肩推", "上舉", "推舉", "臥推", "深蹲", "硬舉", "伏地挺身", "引體向上", "仰臥起坐", "捲腹",
	"棒式", "平板支撐", "弓箭步", "彎舉", "側平舉", "前平舉", "聳肩", "腿推", "腿舉", "臀推",
	"抬腿", "夾胸", "反向飛鳥", "高位下拉", "滑輪下拉", "山羊挺身",
	// 英文
	"dumbbell", "barbell", "kettlebell", "squat", "deadlift", "bench press",
	"pushup", "push-up", "pullup", "pull-up", "plank", "lunge",
}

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
	if strengthSetsRe.MatchString(s) {
		return true
	}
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
	return HasStrengthLexicon(text) || hasCountPattern(normalize(text))
}

// NeedsStrengthAI [F1203-01] 文字該交給 AI 解析：含組/下句型 ∧（動作詞 ∨ 活動為重訓/划船）.
func NeedsStrengthAI(text string) bool {
	s := normalize(text)
	if !hasCountPattern(s) {
		return false
	}
	if HasStrengthLexicon(text) {
		return true
	}
	a := FindActivity(s)
	return a != nil && (a.Name == "重訓" || a.Name == "划船")
}

// recordUnitRe [F1203-38] 「N秒」「N次」句型（對 normalize 後的文字）.
var recordUnitRe = regexp.MustCompile(`\d+\s*(?:秒|次)`)

// HasRecordSignal [F1203-38] 句子帶紀錄訊號（有數字加單位）：時間/小時/半小時/距離/熱量、N組、N下（N 至少 2）、N秒、N次.
// 「1下」「兩個啞鈴」「五公斤」「3點」都不算；決定性、不叫 AI.
func HasRecordSignal(text string) bool {
	if Parse(text).HasAmount() {
		return true
	}
	s := normalize(text)
	return hasCountPattern(s) || recordUnitRe.MatchString(s)
}
