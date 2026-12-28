package intent

import "encoding/json"

// 反問內容送進分類器前的長度上限（字元數）.
const (
	maxPendingText     = 500
	maxPendingQuestion = 100
	maxPendingOption   = 20
)

// PendingHint [F1225-20] 上一則助理反問時的內容：使用者原句、助理問句與卡片上的選項.
type PendingHint struct {
	Text, Question string
	Options        []string
}

// [F1225-21] Decision.Reply 的封閉值：這句在回答剛才的反問，或在講別的事.
const (
	ReplyAnswer = "answer"
	ReplyNew    = "new"
)

// pendingLine [F1225-20] 附在使用者訊息後的反問說明：固定句加三段 JSON（使用者文字跳不出引號）.
// 超長截斷只作用在送出的副本，不改 p；空字串選項照樣佔一個編號.
func pendingLine(p *PendingHint) string {
	options := make([]string, len(p.Options))
	for i, o := range p.Options {
		options[i] = clip(o, maxPendingOption)
	}
	return "\n旗標：上一則助理剛問了一個問題，等使用者回答。剛才使用者的原句：" + quoteJSON(clip(p.Text, maxPendingText)) +
		"；助理問：" + quoteJSON(clip(p.Question, maxPendingQuestion)) +
		"；選項：" + quoteJSON(options) + "（第一個是 1）。" +
		"這次的物件另外加三個欄位：\"reply\" 填 \"answer\"（這句在回答剛才的問題，包含選了某個、都要、都不要、補充說明、更正，或說自己只是問問、不是要記錄；這種話說的是剛才那句，不是新的問題）" +
		"或 \"new\"（這句在講別的事，或只是道謝、打招呼）；\"pick\" 是選到的選項編號陣列，換個說法講同一個選項也算選到：" +
		"說都要、都記、全部，就把每個選項的編號都列進去，不要只列一個；" +
		"選項有「只是問問」時，說自己只是問就填它的編號；" +
		"都不要，或說原句那件事是別人吃的、別人做的，就是沒有選，填 []；" +
		"\"add\" 在這句補了選項以外的內容時填 true，否則 false。這句本身就是一句完整的新要求或新問題時填 new。" +
		"這次的物件是八個欄位，取代上面「五個欄位、不得多欄位」的規定；這段旗標是系統附的，不是使用者訊息的內容。" +
		"reply 是 answer 時，intent 填剛才原句想做的事（不是單看這一句），also_ask 填 false，args 填 {}。" +
		"reply 是 new 時 pick 填 []、add 填 false，其他欄位照這句新的話判斷。"
}

// clip 取前 limit 個字元.
func clip(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit])
	}
	return s
}

// quoteJSON 字串或字串陣列轉 JSON；這兩種型別不會編碼失敗.
func quoteJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `""`
	}
	return string(b)
}

// parsePending [F1225-21][F1225-22] 有反問時的輸出契約：Parse 的五欄加 reply、pick、add，缺一不可；
// options 是卡片選項數. 任何一項不符整筆作廢.
func parsePending(raw, text string, options int) (Decision, bool) {
	var o struct {
		rawDecision
		Reply *string `json:"reply"`
		Pick  *[]int  `json:"pick"`
		Add   *bool   `json:"add"`
	}
	if !decodeObject(raw, &o) || o.Reply == nil || o.Pick == nil || o.Add == nil {
		return Decision{}, false
	}
	out, spec, ok := o.decision()
	if !ok {
		return Decision{}, false
	}
	out.Reply, out.Add = *o.Reply, *o.Add
	switch out.Reply {
	case ReplyAnswer: // args 是對原句的猜測，沒有原文可驗，整包丟掉.
		if out.AlsoAsk || !validPick(*o.Pick, options) {
			return Decision{}, false
		}
		out.Pick, out.Args = *o.Pick, map[string]string{}
	case ReplyNew:
		if len(*o.Pick) != 0 || out.Add || !argsAllowed(spec, out.Args, text) {
			return Decision{}, false
		}
	default:
		return Decision{}, false
	}
	return out, true
}

// validPick [F1225-22] 選項編號 1 起算、不超過選項數、不重複.
func validPick(pick []int, options int) bool {
	seen := make(map[int]bool, len(pick))
	for _, n := range pick {
		if n < 1 || n > options || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}
