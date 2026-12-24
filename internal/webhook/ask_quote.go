package webhook

import (
	"context"
	"strings"
)

// askQuoteRunes [F1225-70] 問句前引用原句的字數上限.
const askQuoteRunes = 20

// askAbout [F1225-70] 走 AI 路徑時在問句前引用原句，讓使用者看得出在問哪一句；AI 停用與退路的回覆逐字不變.
// 原句的空白與換行收成一個半形空格，超過上限截斷加「…」；原句只進回覆，NEVER 進 log.
func askAbout(ctx context.Context, text, question string) string {
	if !inAIStage(ctx) {
		return question
	}
	quote := strings.Join(strings.Fields(text), " ")
	if quote == "" {
		return question
	}
	if rs := []rune(quote); len(rs) > askQuoteRunes {
		quote = string(rs[:askQuoteRunes]) + "…"
	}
	return "「" + quote + "」" + question
}

// inAIStage [F1225-70] ctx 是否帶 withAIStage 的標記.
func inAIStage(ctx context.Context) bool {
	marked, _ := ctx.Value(aiStageKey{}).(bool)
	return marked
}
