package webhook

import "strings"

// writeVetoQuestionWords [F1204-20] 規格 §2 規則 7 的窄字集（決策 bff7edca-1）：唯一一份.
var writeVetoQuestionWords = []string{"？", "?", "嗎", "多少", "是不是", "為何", "怎麼"}

// writeVetoQuestionMarkForms [F1207-06][F1207-08] 問號的相容字形（U+FE56 ﹖、U+FE16 ︖、U+2047 ⁇、U+2048 ⁈、U+2049 ⁉）
// 換成清單已有的半形 ? 再比；清單是 user 決策 bff7edca-1 定案的 7 個，不加字.
var writeVetoQuestionMarkForms = strings.NewReplacer("﹖", "?", "︖", "?", "⁇", "?", "⁈", "?", "⁉", "?")

// hasWriteVetoWord [F1204-20] 原文含窄字集任一字 = true.
func hasWriteVetoWord(text string) bool {
	text = writeVetoQuestionMarkForms.Replace(text)
	for _, w := range writeVetoQuestionWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}
