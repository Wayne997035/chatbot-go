package webhook

import (
	"chatbot-go/internal/ai"
	"context"
	"time"
)

// [F1204-23] AI 階段時限 seam：路由以 withAIStage 標記 ctx，AI 呼叫點以 aiStageTimeout 取時限，只套在 AI 呼叫的子 ctx.
// NEVER 以 context.WithTimeout 包整個 handler 的 ctx：LINE 回覆的 HTTP 請求吃傳進來的 ctx（internal/line/client.go post），
// 估算跑滿階段時限時，回覆會一起逾時，使用者收不到任何回覆. 回覆、寫入、輸入中動畫一律走原 ctx.

// aiStageKey ctx 裡「這則訊息走 AI 路徑、AI 階段要依剩餘時間排」旗標的 key.
type aiStageKey struct{}

// withAIStage 標記 ctx：之後的 AI 呼叫點（記餐估算、重訓解析）以 ai.StageTimeout 取時限.
func withAIStage(ctx context.Context) context.Context {
	return context.WithValue(ctx, aiStageKey{}, true)
}

// aiStageTimeout AI 呼叫點取時限：沒標記 = legacy 與非 AI 路徑，時限照舊（stageMax）；標記了依 AI 呼叫當下的 ctx 剩餘時間算，
// ok=false = 排完不到 minStageBudget，呼叫端走該階段既有失敗出口、不叫 AI.
// reserveAfter 恆為 0：記錄階段不替後面的問答保留時間，記完剩不到 20 秒由 composeAlsoAsk 回固定句.
func aiStageTimeout(ctx context.Context, stageMax time.Duration) (time.Duration, bool) {
	if marked, _ := ctx.Value(aiStageKey{}).(bool); !marked {
		return stageMax, true
	}
	return ai.StageTimeout(ctx, stageMax, 0)
}
