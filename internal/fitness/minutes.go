package fitness

import "math"

// FinalMinutes [F1203-41] 重訓紀錄最後記幾分鐘：使用者寫了總時間（res.TotalMinutes > 0）照寫、四捨五入到 0.1；
// 沒寫就用依組數估算（est.DurationMin）。純函式、不碰 IO；估算是否成立由呼叫端先判斷.
//
//nolint:gocritic // hugeParam：評測測試（strength_corpus_test.go、strength_live_eval_test.go）以傳值呼叫，改成指標會讓簽名分歧.
func FinalMinutes(res StrengthResult, est StrengthEstimate) float64 {
	if res.TotalMinutes > 0 {
		return math.Round(res.TotalMinutes*10) / 10
	}
	return est.DurationMin
}
