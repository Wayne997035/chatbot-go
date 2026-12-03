package fitness

import "chatbot-go/internal/storage/database/workout"

// StrengthReply [F1203-07] 重訓記錄回覆的材料.
//   - Estimate 為 nil = 不印「依組數估算」行（使用者寫了總時間）。
//   - Fallback=true = 依組數數的退路（印退路句、不列動作行、不印評價），此時 Estimate MUST 非 nil。
//   - 動作行來源一律是 Workout.Details.
type StrengthReply struct {
	Workout     *workout.Workout
	WeightKG    float64
	TodayBurned float64
	Estimate    *StrengthEstimate
	Fallback    bool
	Comment     string
}

// FormatStrengthReply [F1203-07] 重訓記錄回覆；契約批 stub，行為 = FormatRecorded.
func FormatStrengthReply(r StrengthReply) string {
	return FormatRecorded(r.Workout, r.WeightKG, r.TodayBurned, false)
}

// DescribeWithDetails [F1203-09] Describe 加上動作明細（問答用）；契約批 stub，行為 = Describe.
func DescribeWithDetails(w *workout.Workout) string { return Describe(w) }
