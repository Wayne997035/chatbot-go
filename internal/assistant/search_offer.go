package assistant

import "regexp"

// searchMarkerRe [F1227-30] 上網查標記：完整、缺右括號、單括號、全形括號、帶關鍵字（[[SEARCH：流感]]）、任意大小寫，
// 以及結尾截斷到 [[S 以上；外面包的反引號一起拿掉.
var searchMarkerRe = regexp.MustCompile("(?i)`?(?:" +
	`[\[［【]{2}\s*SEARCH(?:\s*[:：][^\]］】\n]*)?\s*[\]］】]{0,2}|` +
	`[\[［【]\s*SEARCH(?:\s*[:：][^\]］】\n]*)?\s*(?:[\]］】]{1,2}|$)|` +
	`[\[［【]{2}\s*S(?:E(?:A(?:R(?:C)?)?)?)?\s*$` +
	")`?")

// systemPromptSearchOffer [F1227-31] 開啟上網查按鈕時的 System 後綴（接在最後；NEVER 改 systemPrompt 字面）.
const systemPromptSearchOffer = "\n" + `13. 你自己沒有辦法上網。只有當問題需要近期的或外部的事實（例如今年的時程、最新公告、價格、活動、新聞、營業資訊），而且你沒有把握時，` +
	`才照常簡短回答你知道的部分、說明可能不是最新的，並在回答最後另起一行只寫 [[SEARCH]]。` +
	`使用者自己的紀錄與身體資料、食物或運動的熱量與估算、修改或刪除紀錄、天氣與地震，一律不要寫這個標記。不要提到按鈕，也不要說你會幫他查。`

// splitSearchMarker [F1227-30] 移除所有上網查標記，並回報是否移除過.
func splitSearchMarker(text string) (string, bool) {
	if !searchMarkerRe.MatchString(text) {
		return text, false
	}
	return searchMarkerRe.ReplaceAllString(text, ""), true
}

// SearchOfferEnabled [F1227-31] 是否開啟上網查按鈕；a 為 nil 回 false.
func (a *Assistant) SearchOfferEnabled() bool {
	return a != nil && a.searchOffer
}

// stripSearch [F1227-30] 開啟時才剝標記；關閉時原樣回傳.
func (a *Assistant) stripSearch(text string) (string, bool) {
	if !a.searchOffer {
		return text, false
	}
	return splitSearchMarker(text)
}

// withSearchOffer [F1227-31] 開啟時把後綴接在 System 最後.
func (a *Assistant) withSearchOffer(system string) string {
	if !a.searchOffer {
		return system
	}
	return system + systemPromptSearchOffer
}

// offerSearch [F1227-32] 模型要求查網路，且不是改紀錄、剛記錄、分析追問、可記成一餐、查到紀錄的情況.
func offerSearch(wanted bool, question string, hints Hints, food bool, records int) bool {
	return wanted && !hints.EditTried && hints.Recorded == RecordedNone && !isAnalysisQuestion(question) && !food && records == 0
}
