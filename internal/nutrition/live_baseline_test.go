//go:build liveeval

package nutrition

// 營養準確度真模型量測本體：把 testdata/nutrition_baseline.json 的官方值基準丟給正式的 Analyzer.EstimateText，
// 每句跑 baselineRuns 次取中位數，印出「每項營養素各差多少」的表（純函式與管線的單元測試在 baseline_score_test.go）.
// 平常的 go test 與 CI 不會編進來；手動執行（金鑰放在自己的憑證目錄，用 *_API_KEY_FILE 指過去，一把都沒有直接失敗）：
//   <供應商>_API_KEY_FILE=<金鑰檔> go test -tags liveeval ./internal/nutrition/ -run '^TestLiveNutritionBaseline$' -v -count=1
// 跑之前先看印出的預計呼叫次數與供應商順序：AI_PROVIDER_ORDER 含 claude 時是付費額度.

import (
	"chatbot-go/internal/ai"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// liveNutriMaxCalls 一輪預計呼叫次數的防呆上限（不是節流；節流是 livePace）.
const liveNutriMaxCalls = 500

func TestLiveNutritionBaseline(t *testing.T) {
	items, err := loadBaseline(filepath.Join("testdata", "nutrition_baseline.json"))
	if err != nil {
		t.Fatalf("載入基準檔: %v", err)
	}
	planned := plannedCalls(items, baselineRuns)
	gap := livePaceGap()
	t.Logf("預計呼叫 %d 次（每句 %d 次）；以 %v 間隔節流約 %.1f 分鐘", planned, baselineRuns, gap, float64(planned)*gap.Minutes())
	// 這行在讀金鑰之前執行，拿不到實際設定，所以傳 0 = 用 ai 預設的 MaxTotalAttempts.
	t.Logf("跨供應商 failover 最壞約 %d 個請求（以 ai 預設 MaxTotalAttempts %d 計；有另外設定以設定為準）",
		worstCaseRequests(planned, 0), ai.DefaultMaxTotalAttempts)
	if planned > liveNutriMaxCalls {
		t.Fatalf("預計呼叫 %d 次，超過防呆上限 %d", planned, liveNutriMaxCalls)
	}

	an := liveAnalyzer(t)
	if an.cache != nil {
		t.Fatal("量測不得掛估算快取：快取命中會讓 5 次變成同一個答案")
	}
	rec := &modelRecorder{inner: an.completer}
	an.completer = rec

	est := func(ctx context.Context, text string) (*TextEstimate, string, error) {
		rec.model = ""
		livePace() // 一輪幾百次不節流會被供應商 429 洗掉結果；放在 EstimateText 外面，不吃分析本身的時限.
		e, err := an.EstimateText(ctx, text, false)
		return e, rec.model, err
	}
	results := evaluateBaseline(context.Background(), items, est, baselineRuns)
	t.Log("\n" + formatReport(results, sumModels(results)))
	t.Log("\n" + formatAnomalies(rec.answers))
}

// formatAnomalies 每個品項一行清洗前數值與偏差，結尾是超範圍數與偏差分布.
func formatAnomalies(answers []string) string {
	var b strings.Builder
	var all []rawFood
	b.WriteString("== 清洗前數值（kcal / protein_g / carbs_g / fat_g / 偏差）==\n")
	for _, answer := range answers {
		items := rawFoodsOf(answer)
		for i := range items {
			f := &items[i]
			ratio, ok := deviation(f)
			if !ok {
				ratio = math.NaN()
			}
			fmt.Fprintf(&b, "%s: %g / %g / %g / %g / %s\n", f.Name, f.Calories, f.ProteinG, f.CarbsG, f.FatG, fmtNum(ratio, "%.3f"))
		}
		all = append(all, items...)
	}
	s := computeAnomalyStats(all)
	fmt.Fprintf(&b, "回答 %d 份、品項 %d 個；超範圍熱量 %d、超範圍營養素 %d\n", len(answers), len(all), s.DroppedCalories, s.ZeroedGrams)
	fmt.Fprintf(&b, "偏差分布（%d 個品項）：中位 %s、p90 %s、p95 %s、最大 %s\n",
		s.Deviations, fmtNum(s.Median, "%.3f"), fmtNum(s.P90, "%.3f"), fmtNum(s.P95, "%.3f"), fmtNum(s.Max, "%.3f"))
	return b.String()
}
