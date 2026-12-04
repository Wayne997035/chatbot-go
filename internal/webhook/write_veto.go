package webhook

import "strings"

// writeVetoQuestionWords [F1204-20] 規格 §2 規則 7 的窄字集（決策 bff7edca-1）：唯一一份.
var writeVetoQuestionWords = []string{"？", "?", "嗎", "多少", "是不是", "為何", "怎麼"}

// hasWriteVetoWord [F1204-20] 原文含窄字集任一字 = true.
func hasWriteVetoWord(text string) bool {
	for _, w := range writeVetoQuestionWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}
