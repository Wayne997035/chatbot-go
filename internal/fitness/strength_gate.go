package fitness

// LooksLikeStrength [F1203-01] 文字像重訓句（動作詞 ∨ 組/下句型）；契約批 stub，行為由 fitness 組實作.
func LooksLikeStrength(text string) bool { return false }

// NeedsStrengthAI [F1203-01] 文字該交給 AI 解析（句型 ∧ （動作詞 ∨ 活動為重訓/划船））；契約批 stub.
func NeedsStrengthAI(text string) bool { return false }

// HasStrengthLexicon [F1203-01] 文字含重訓動作詞表任一詞（只看詞表，不看句型）；
// webhook 組的退路條件 fallbackOK 用它。契約批 stub.
func HasStrengthLexicon(text string) bool { return false }
