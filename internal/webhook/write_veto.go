package webhook

import (
	"chatbot-go/internal/nutrition"
	"strings"
)

// writeVetoQuestionWords [F1204-20] 規格 §2 規則 7 的窄字集（決策 bff7edca-1）：唯一一份.
var writeVetoQuestionWords = []string{"？", "?", "嗎", "多少", "是不是", "為何", "怎麼"}

// hasWriteVetoWord [F1204-20] 原文含窄字集任一字 = true.
// [F1207-06][F1207-08][F1214-05] 問號的相容字形（清單在 nutrition 的 questionMarkForms，這裡不重列）先經 nutrition.FoldQuestionMarks（唯一一份定義）換成清單已有的半形 ? 再比；
// 清單是 user 決策 bff7edca-1 定案的 7 個，不加字.
func hasWriteVetoWord(text string) bool {
	text = nutrition.FoldQuestionMarks(text)
	for _, w := range writeVetoQuestionWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}
