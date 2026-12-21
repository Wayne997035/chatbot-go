package webhook

import (
	"chatbot-go/internal/fitness"
	"regexp"
	"strings"
)

// purchaseVetoWords [F1208-21] 購買詞：唯一一份（決策 5f885e9c）；stripPurchaseWords 與 isPurchaseNotRecord 共用.
var purchaseVetoWords = []string{"買了", "買到", "入手"}

// purchaseSetsRe [F1208-22] 組數（阿拉伯或中文數字 + 「組」）是比器材詞強的運動訊號：有組數就不否決.
var purchaseSetsRe = regexp.MustCompile(`(?:\d+|[一二兩三四五六七八九十]+)\s*組`)

// isPurchaseNotRecord [F1208-21][F1208-22] 有購買詞、沒有重訓動作詞（器材詞不算）、也沒有組數 = 買東西的句子，不是運動紀錄.
func isPurchaseNotRecord(text string) bool {
	for _, w := range purchaseVetoWords {
		if strings.Contains(text, w) {
			return !fitness.HasStrengthActionWord(text) && !purchaseSetsRe.MatchString(text)
		}
	}
	return false
}

// stripPurchaseWords [F1208-29] 去掉購買詞，讓「買了」不單獨讓 LooksLikeMealLog 成立（記餐詞表含「買了」，決策 a7703994）.
func stripPurchaseWords(text string) string {
	for _, w := range purchaseVetoWords {
		text = strings.ReplaceAll(text, w, "")
	}
	return text
}
