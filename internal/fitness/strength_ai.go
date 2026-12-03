package fitness

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/storage/database/workout"
	"context"
)

// Completer [F1203-14] 重訓解析用的 AI 呼叫介面（ai.Router 滿足它）.
type Completer interface {
	Complete(ctx context.Context, req *ai.Request) ai.Result
}

// StrengthKind* [F1203-14] StrengthResult.Kind 的三個值；解析失敗時 Kind 為空字串.
const (
	StrengthKindStrength = "strength"
	StrengthKindOther    = "other"
	StrengthKindNone     = "none"
)

// StrengthResult [F1203-14] AI 解析重訓句的結果.
//   - Exercises 已清洗（名稱 ≤20 字、含網址改名），這是解析端的責任；Exercises[i].Sets 是使用者寫的組數，
//     單邊動作 EachSide=true 且 Sets 填每側組數（不乘 2）；只寫次數沒寫組數時解析端把 Sets 補成 1。
//   - TotalMinutes 是使用者明寫的整次總時間（休息不算），沒寫為 0。
//   - Kind 只會是三個 StrengthKind* 常數之一，或在失敗時為空字串。
//   - Comment 是已清洗的 AI 評價（可為空）；Provider 是回答的供應商名稱.
type StrengthResult struct {
	Kind         string
	Exercises    []workout.Exercise
	TotalMinutes float64
	Comment      string
	Provider     string
}

// StrengthParser [F1203-14] 叫 AI 一次把重訓句拆成動作明細.
type StrengthParser struct {
	completer Completer
}

// NewStrengthParser [F1203-14] completer 為 nil 時回 nil（AI 停用）；nil 接收者的 Parse 安全.
func NewStrengthParser(c Completer) *StrengthParser {
	if c == nil {
		return nil
	}
	return &StrengthParser{completer: c}
}

// Parse [F1203-14] ok==true 若且唯若 AI 回答可用且 Kind==StrengthKindStrength。
// 回答可解析但 Kind 為 other / none 時回 ok==false 且 Kind 帶該值；
// 呼叫失敗、逾時、額度用完、JSON 壞、範圍不合、nil 接收者一律 ok==false 且 Kind==""。
// 契約批 stub，一律回 ok==false.
func (p *StrengthParser) Parse(ctx context.Context, text string) (StrengthResult, bool) {
	return StrengthResult{}, false
}
