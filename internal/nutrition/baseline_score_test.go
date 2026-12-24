package nutrition

// 營養準確度基準量測：基準檔載入驗證、誤差與聚合的純函式、注入假估算器的管線、回答模型記錄器的單元測試.
// 沒有 build tag，一般 go test 與 CI 都會編譯與執行；打真模型的本體在 live_baseline_test.go（liveeval tag）.
// 基準檔 testdata/nutrition_baseline.json 是唯一正本（GTD:50c572b9 的官方值基準）.

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/storage/database/meal"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ---- 測試輔助 ----

func fp(v float64) *float64 { return &v }

func scoredItem(id string) baselineItem {
	return baselineItem{
		ID: id, Category: "手搖飲", Text: "txt-" + id, TextPinned: "pin-" + id, Portion: "大杯700mL",
		Kcal: fp(100), ProteinG: fp(10), FatG: fp(20), CarbG: fp(30),
		Per100g:   &baselinePer100{Kcal: fp(50), ProteinG: fp(5), FatG: fp(10), CarbG: fp(15)},
		SourceURL: "https://example.test/" + id,
	}
}

func unscoredItem(id string) baselineItem {
	return baselineItem{ID: id, Category: "便當/主食", Text: "txt-" + id}
}

// scoredWith / unscoredWith 以基底項為起點、套上一個只改單一欄位的變形.
func scoredWith(id string, mut func(*baselineItem)) baselineItem {
	it := scoredItem(id)
	mut(&it)
	return it
}

func unscoredWith(id string, mut func(*baselineItem)) baselineItem {
	it := unscoredItem(id)
	mut(&it)
	return it
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// sameFloat 兩個都是 NaN 也算相同.
func sameFloat(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return approx(a, b)
}

// aggOf 5 次全有效、每個位置中位數 / 最小 / 最大都是給定值的聚合結果.
func aggOf(vals ...float64) runAgg {
	return runAgg{Medians: vals, Mins: vals, Maxs: vals, ValidRuns: 5, Models: map[string]int{}}
}

func noDataAgg() runAgg {
	nan := math.NaN()
	return runAgg{
		Medians: []float64{nan, nan, nan, nan}, Mins: []float64{nan, nan, nan, nan}, Maxs: []float64{nan, nan, nan, nan},
		ErrRuns: 5, NoData: true, Models: map[string]int{},
	}
}

func findRow(rows []summaryRow, mode, group, nutrient string) (summaryRow, bool) {
	for _, r := range rows {
		if r.Mode == mode && r.Group == group && r.Nutrient == nutrient {
			return r, true
		}
	}
	return summaryRow{}, false
}

// ---- [F1208-43] 基準檔載入與驗證 ----

func TestBaselineFileLoads(t *testing.T) {
	items, err := loadBaseline(filepath.Join("testdata", "nutrition_baseline.json"))
	if err != nil {
		t.Fatalf("loadBaseline: %v", err)
	}
	ids := map[string]bool{}
	scored, unscored := 0, 0
	for i := range items {
		it := &items[i]
		ids[it.ID] = true
		if it.Kcal == nil {
			unscored++
			continue
		}
		scored++
		if strings.TrimSpace(it.SourceURL) == "" {
			t.Errorf("%s: 有官方值卻沒有 source_url", it.ID)
		}
	}
	// 下限 30 句出處：GTD:50c572b9 標題「先建立基準：30~50 句台灣常見餐點對照官方營養值」.
	if scored < 30 {
		t.Errorf("有官方值項 %d 筆，至少要 30 筆", scored)
	}
	if unscored < 1 {
		t.Errorf("無官方值項 %d 筆，至少要 1 筆", unscored)
	}
	// [F1208-47] 分組表的題號都得存在於檔內，否則分組會靜默漏掉.
	for id := range promptRefIDs {
		if !ids[id] {
			t.Errorf("promptRefIDs 的題號 %s 不在基準檔內", id)
		}
	}
}

func TestLoadBaselineErrors(t *testing.T) {
	dir := t.TempDir()
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalid, []byte(`[{"id":"","text":""}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
	}{
		{"missing_file", filepath.Join(dir, "nope.json")},
		{"malformed_json", badJSON},
		{"fails_validation", invalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if items, err := loadBaseline(tc.path); err == nil {
				t.Fatalf("要回錯誤，卻得到 %d 項", len(items))
			}
		})
	}
}

func TestValidateBaseline(t *testing.T) {
	tests := []struct {
		name  string
		items []baselineItem
		want  []string // 錯誤字串必須各含其一；空 = 不應有錯.
	}{
		{"minimal_valid", []baselineItem{scoredItem("S1"), unscoredItem("N1")}, nil},
		{"empty_slice", []baselineItem{}, []string{"no items"}},
		{"duplicate_id", []baselineItem{scoredItem("S1"), scoredItem("S1")}, []string{"duplicate id: S1"}},
		{"empty_id", []baselineItem{scoredWith("S1", func(i *baselineItem) { i.ID = "" })}, []string{"empty id at index 0"}},
		{"empty_text", []baselineItem{scoredWith("S1", func(i *baselineItem) { i.Text = "" })}, []string{"empty text: S1"}},
		{
			"scored_missing_protein",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.ProteinG = nil })},
			[]string{"scored item missing protein_g: S1"},
		},
		{
			"scored_nan_kcal",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.Kcal = fp(math.NaN()) })},
			[]string{"scored item invalid kcal: S1"},
		},
		{
			"scored_negative_fat",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.FatG = fp(-1) })},
			[]string{"scored item invalid fat_g: S1"},
		},
		{
			"scored_empty_source_url",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.SourceURL = "" })},
			[]string{"scored item without source_url: S1"},
		},
		{
			"scored_blank_source_url",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.SourceURL = "  \t" })},
			[]string{"scored item without source_url: S1"},
		},
		{
			"scored_missing_text_pinned",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.TextPinned = "" })},
			[]string{"scored item without text_pinned: S1"},
		},
		{
			"scored_missing_per100g",
			[]baselineItem{scoredWith("S1", func(i *baselineItem) { i.Per100g = nil })},
			[]string{"scored item without per100g.kcal: S1"},
		},
		{
			"unscored_hand_filled_protein",
			[]baselineItem{unscoredWith("N1", func(i *baselineItem) { i.ProteinG = fp(12) })},
			[]string{"unscored item has hand-filled value: N1"},
		},
		{"unscored_hand_filled_per100g", []baselineItem{unscoredWith("N1", func(i *baselineItem) {
			i.Per100g = &baselinePer100{Kcal: fp(100)}
		})}, []string{"unscored item has hand-filled value: N1"}},
		{"two_problems_two_lines", []baselineItem{
			scoredWith("S1", func(i *baselineItem) { i.SourceURL = "" }),
			scoredWith("S2", func(i *baselineItem) { i.CarbG = nil }),
		}, []string{"scored item without source_url: S1", "scored item missing carb_g: S2"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBaseline(tc.items)
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatalf("不應有錯，得到: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("要回錯誤 %v，卻是 nil", tc.want)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("錯誤 %q 應含 %q", err.Error(), w)
				}
			}
			if lines := strings.Count(err.Error(), "\n") + 1; lines != len(tc.want) {
				t.Errorf("每個問題一行：要 %d 行，得到 %d 行：%q", len(tc.want), lines, err.Error())
			}
		})
	}
}

// ---- [F1208-44] 單項誤差 ----

func TestScoreValue(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	tests := []struct {
		name            string
		model, official float64
		abs, ape        float64
		valid, apeOK    bool
	}{
		{"identical", 100, 100, 0, 0, true, true},
		{"model_double", 200, 100, 100, 100, true, true},
		{"model_half", 50, 100, 50, 50, true, true},
		{"zero_zero_no_nan", 0, 0, 0, 0, true, false},
		{"official_zero_model_five", 5, 0, 5, 0, true, false},
		{"official_below_base", 10, 7.2, 2.8, 0, true, false},
		{"official_exactly_base", 15, 10, 5, 50, true, true},
		{"model_nan", nan, 100, 0, 0, false, false},
		{"official_nan", 100, nan, 0, 0, false, false},
		{"model_negative", -1, 100, 0, 0, false, false},
		{"model_inf", inf, 100, 0, 0, false, false},
		{"official_negative", 100, -5, 0, 0, false, false},
		{"official_inf", 100, inf, 0, 0, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := scoreValue(tc.model, tc.official)
			if got.Valid != tc.valid || got.APEOK != tc.apeOK || !approx(got.Abs, tc.abs) || !approx(got.APE, tc.ape) {
				t.Errorf("scoreValue(%v, %v) = %+v，期望 Abs=%v APE=%v Valid=%v APEOK=%v",
					tc.model, tc.official, got, tc.abs, tc.ape, tc.valid, tc.apeOK)
			}
		})
	}
}

// ---- [F1208-45] 中位數 ----

func TestMedianOf(t *testing.T) {
	nan := math.NaN()
	tests := []struct {
		name string
		in   []float64
		med  float64
		n    int
	}{
		{"empty_slice", []float64{}, 0, 0},
		{"nil_slice", nil, 0, 0},
		{"single", []float64{7}, 7, 1},
		{"odd_three", []float64{3, 1, 2}, 2, 3},
		{"odd_five_unsorted", []float64{9, 1, 5, 3, 7}, 5, 5},
		{"even_four_mean_of_middle_two", []float64{4, 1, 3, 2}, 2.5, 4},
		{"even_two", []float64{10, 20}, 15, 2},
		{"contains_nan_filtered", []float64{1, nan, 3}, 2, 2},
		{"all_nan", []float64{nan, nan}, 0, 0},
		{"contains_negative_filtered", []float64{-5, 2, 4}, 3, 2},
		{"contains_inf_filtered", []float64{1, math.Inf(1), 3}, 2, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			med, n := medianOf(tc.in)
			if !approx(med, tc.med) || n != tc.n {
				t.Errorf("medianOf(%v) = (%v, %d)，期望 (%v, %d)", tc.in, med, n, tc.med, tc.n)
			}
		})
	}
	t.Run("input_order_unchanged", func(t *testing.T) {
		in := []float64{3, 1, 2, 5, 4}
		medianOf(in)
		want := []float64{3, 1, 2, 5, 4}
		for i := range in {
			if in[i] != want[i] {
				t.Fatalf("輸入被改動：%v", in)
			}
		}
	})
}

// ---- [F1208-46] 5 次聚合 ----

func runOK(model string, v ...float64) runOutcome { return runOutcome{Vals: v, Model: model} }

func TestAggregateRuns(t *testing.T) {
	boom := errors.New("boom")
	nan := math.NaN()
	tests := []struct {
		name  string
		runs  []runOutcome
		width int
		check func(t *testing.T, a runAgg)
	}{
		{
			"five_valid",
			[]runOutcome{runOK("m", 3), runOK("m", 1), runOK("m", 5), runOK("m", 2), runOK("m", 4)},
			1,
			func(t *testing.T, a runAgg) {
				if a.ValidRuns != 5 || a.ErrRuns != 0 || a.NoData || !approx(a.Medians[0], 3) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"four_valid_one_err_even_median",
			[]runOutcome{runOK("m", 10), runOK("m", 20), {Vals: []float64{999}, Err: boom}, runOK("m", 30), runOK("m", 40)},
			1,
			func(t *testing.T, a runAgg) {
				if a.ValidRuns != 4 || a.ErrRuns != 1 || !approx(a.Medians[0], 25) {
					t.Errorf("得到 %+v（錯誤次的 999 不得入中位數）", a)
				}
			},
		},
		{
			"three_valid_two_err",
			[]runOutcome{runOK("m", 10), {Err: boom}, runOK("m", 20), {Err: boom}, runOK("m", 30)},
			1,
			func(t *testing.T, a runAgg) {
				if a.ValidRuns != 3 || a.ErrRuns != 2 || !approx(a.Medians[0], 20) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"all_five_err_is_no_data",
			[]runOutcome{{Err: boom}, {Err: boom}, {Err: boom}, {Err: boom}, {Err: boom}},
			2,
			func(t *testing.T, a runAgg) {
				if !a.NoData || a.ErrRuns != 5 || a.ValidRuns != 0 {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"only_one_valid",
			[]runOutcome{{Err: boom}, runOK("m", 42), {Err: boom}},
			1,
			func(t *testing.T, a runAgg) {
				if a.ValidRuns != 1 || a.NoData || !approx(a.Medians[0], 42) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"mode_b_all_no_gram",
			[]runOutcome{{NoGram: true}, {NoGram: true}, {NoGram: true}, {NoGram: true}, {NoGram: true}},
			1,
			func(t *testing.T, a runAgg) {
				if !a.NoData || a.NoGramRuns != 5 || a.ErrRuns != 0 {
					t.Errorf("得到 %+v（取不到克數不算錯）", a)
				}
			},
		},
		{
			"err_and_no_gram_mixed",
			[]runOutcome{runOK("m", 4), {Err: boom}, {NoGram: true}, runOK("m", 6), {NoGram: true}},
			1,
			func(t *testing.T, a runAgg) {
				if a.ValidRuns != 2 || a.ErrRuns != 1 || a.NoGramRuns != 2 || !approx(a.Medians[0], 5) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"nan_in_one_position_only_that_position_loses_a_sample",
			[]runOutcome{
				runOK("m", 10, 1), runOK("m", 20, 2), runOK("m", 30, nan), runOK("m", 40, 4), runOK("m", 50, 5),
			},
			2,
			func(t *testing.T, a runAgg) {
				// 位置 0 五個樣本中位數 30；位置 1 四個樣本 {1,2,4,5} 中位數 3.
				if !approx(a.Medians[0], 30) || !approx(a.Medians[1], 3) || !approx(a.Mins[1], 1) || !approx(a.Maxs[1], 5) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"negative_value_gives_nan_median",
			[]runOutcome{runOK("m", 100, 10, 20, -1), runOK("m", 110, 11, 21, -1)},
			4,
			func(t *testing.T, a runAgg) {
				// 記錄現況：成功次回負值 → 該位置中位數 NaN，整筆仍是有資料（NaN 由 summarize 計入無資料）.
				if a.ValidRuns != 2 || a.NoData || !math.IsNaN(a.Medians[3]) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
		{
			"models_counted_empty_not_counted",
			[]runOutcome{runOK("m1", 1), runOK("m1", 2), runOK("m2", 3), runOK("", 4)},
			1,
			func(t *testing.T, a runAgg) {
				if len(a.Models) != 2 || a.Models["m1"] != 2 || a.Models["m2"] != 1 {
					t.Errorf("Models = %v", a.Models)
				}
			},
		},
		{
			"mins_and_maxs",
			[]runOutcome{runOK("m", 7), runOK("m", 3), runOK("m", 9), runOK("m", 5), runOK("m", 1)},
			1,
			func(t *testing.T, a runAgg) {
				if !approx(a.Mins[0], 1) || !approx(a.Maxs[0], 9) || !approx(a.Medians[0], 5) {
					t.Errorf("得到 %+v", a)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, aggregateRuns(tc.runs, tc.width))
		})
	}
}

// ---- [F1208-47] 分組與彙總 ----

func TestGroupOf(t *testing.T) {
	tests := []struct {
		name string
		it   baselineItem
		want string
	}{
		{"B01_prompt_ref", scoredItem("B01"), groupPromptRef},
		{"B02_prompt_ref", scoredItem("B02"), groupPromptRef},
		{"B03_prompt_ref", scoredItem("B03"), groupPromptRef},
		{"S05_prompt_ref", scoredItem("S05"), groupPromptRef},
		{"N04_in_table_but_unscored", unscoredItem("N04"), groupUnscored},
		{"N06_in_table_but_unscored", unscoredItem("N06"), groupUnscored},
		{"E01_independent", scoredItem("E01"), groupIndependent},
		{"unknown_id_with_official_is_independent", scoredItem("ZZ99"), groupIndependent},
		{"N01_unscored", unscoredItem("N01"), groupUnscored},
		{"B01_without_kcal_is_unscored", scoredWith("B01", func(i *baselineItem) { i.Kcal = nil }), groupUnscored},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := groupOf(tc.it); got != tc.want {
				t.Errorf("groupOf(%s) = %q，期望 %q", tc.it.ID, got, tc.want)
			}
		})
	}
}

func TestSummarize(t *testing.T) {
	nan := math.NaN()
	// official 100 / 10 / 20 / 30（scoredItem）；模型中位數依案例給.
	tests := []struct {
		name    string
		results []itemResult
		check   func(t *testing.T, rows []summaryRow)
	}{
		{"empty_slice", []itemResult{}, func(t *testing.T, rows []summaryRow) {
			if len(rows) != 0 {
				t.Errorf("空輸入應回空，得到 %d 列", len(rows))
			}
		}},
		{"nil_input", nil, func(t *testing.T, rows []summaryRow) {
			if len(rows) != 0 {
				t.Errorf("nil 輸入應回空，得到 %d 列", len(rows))
			}
		}},
		{"single_item", []itemResult{{Item: scoredItem("E01"), A: aggOf(150, 15, 30, 45)}}, func(t *testing.T, rows []summaryRow) {
			r, ok := findRow(rows, modeA, groupIndependent, "kcal")
			if !ok || r.N != 1 || r.APECount != 1 || !approx(r.MAPE, 50) || !approx(r.MedianAbsErr, 50) || r.NoDataCount != 0 {
				t.Errorf("得到 %+v ok=%v", r, ok)
			}
			if len(rows) < 4 {
				t.Errorf("四營養素各一列，得到 %d 列", len(rows))
			}
		}},
		{"two_items_average", []itemResult{
			{Item: scoredItem("E01"), A: aggOf(150, 15, 30, 45)},
			{Item: scoredWith("E02", func(i *baselineItem) { i.Kcal = fp(200) }), A: aggOf(200, 10, 20, 30)},
		}, func(t *testing.T, rows []summaryRow) {
			r, _ := findRow(rows, modeA, groupIndependent, "kcal")
			// APE: 50 與 0 → MAPE 25；Abs: 50 與 0 → 中位數 25.
			if r.N != 2 || r.APECount != 2 || !approx(r.MAPE, 25) || !approx(r.MedianAbsErr, 25) {
				t.Errorf("得到 %+v", r)
			}
		}},
		{"official_zero_only_in_abs_not_mape", []itemResult{
			{Item: scoredWith("E01", func(i *baselineItem) { i.ProteinG = fp(0) }), A: aggOf(100, 5, 20, 30)},
			{Item: scoredItem("E02"), A: aggOf(100, 15, 20, 30)},
		}, func(t *testing.T, rows []summaryRow) {
			r, _ := findRow(rows, modeA, groupIndependent, "protein_g")
			// 官方 0 → Abs 5 不入 MAPE；官方 10 模型 15 → APE 50、Abs 5；Abs 中位數 5.
			if r.N != 2 || r.APECount != 1 || !approx(r.MAPE, 50) || !approx(r.MedianAbsErr, 5) {
				t.Errorf("得到 %+v", r)
			}
		}},
		{"all_official_below_ten_mape_is_nan", []itemResult{
			{Item: scoredWith("E01", func(i *baselineItem) { i.Kcal = fp(8) }), A: aggOf(12, 10, 20, 30)},
		}, func(t *testing.T, rows []summaryRow) {
			r, _ := findRow(rows, modeA, groupIndependent, "kcal")
			if r.N != 1 || r.APECount != 0 || !math.IsNaN(r.MAPE) || !approx(r.MedianAbsErr, 4) {
				t.Errorf("得到 %+v", r)
			}
		}},
		{"unscored_never_listed", []itemResult{
			{Item: unscoredItem("N01"), B: aggOf(1.2)},
			{Item: unscoredItem("N04"), B: aggOf(0.9)},
		}, func(t *testing.T, rows []summaryRow) {
			if len(rows) != 0 {
				t.Errorf("無官方值項不得入列，得到 %+v", rows)
			}
		}},
		{"prompt_ref_and_independent_separate_rows", []itemResult{
			{Item: scoredItem("B01"), A: aggOf(200, 10, 20, 30)},
			{Item: scoredItem("E01"), A: aggOf(150, 10, 20, 30)},
		}, func(t *testing.T, rows []summaryRow) {
			p, ok1 := findRow(rows, modeA, groupPromptRef, "kcal")
			i, ok2 := findRow(rows, modeA, groupIndependent, "kcal")
			if !ok1 || !ok2 || !approx(p.MAPE, 100) || !approx(i.MAPE, 50) || p.N != 1 || i.N != 1 {
				t.Errorf("prompt_ref=%+v independent=%+v", p, i)
			}
		}},
		{"category_split", []itemResult{
			{Item: scoredItem("E01"), A: aggOf(150, 10, 20, 30)},
			{Item: scoredWith("E02", func(i *baselineItem) { i.Category = "小吃" }), A: aggOf(100, 10, 20, 30)},
		}, func(t *testing.T, rows []summaryRow) {
			a, ok1 := findRow(rows, modeA, "category:手搖飲", "kcal")
			b, ok2 := findRow(rows, modeA, "category:小吃", "kcal")
			if !ok1 || !ok2 || !approx(a.MAPE, 50) || !approx(b.MAPE, 0) {
				t.Errorf("手搖飲=%+v 小吃=%+v", a, b)
			}
		}},
		{"no_data_item_not_in_denominator", []itemResult{
			{Item: scoredItem("E01"), A: aggOf(150, 10, 20, 30)},
			{Item: scoredItem("E02"), A: noDataAgg()},
		}, func(t *testing.T, rows []summaryRow) {
			r, _ := findRow(rows, modeA, groupIndependent, "kcal")
			if r.N != 1 || r.NoDataCount != 1 || !approx(r.MAPE, 50) {
				t.Errorf("NoData 項不得進分母（也不得當 0 或 100%%）：%+v", r)
			}
		}},
		// [F1208-51] 模型值無效的項計入 NoDataCount、不進 N.
		{"model_nan_counts_as_no_data", []itemResult{
			{Item: scoredItem("E01"), A: aggOf(100, 10, 20, nan)},
		}, func(t *testing.T, rows []summaryRow) {
			carb, ok1 := findRow(rows, modeA, groupIndependent, "carb_g")
			kcal, ok2 := findRow(rows, modeA, groupIndependent, "kcal")
			if !ok1 || !ok2 || carb.N != 0 || carb.NoDataCount != 1 || kcal.N != 1 || kcal.NoDataCount != 0 {
				t.Errorf("模型值無效的項要計入無資料、不進分母：carb=%+v kcal=%+v", carb, kcal)
			}
		}},
		{"all_no_data_is_nan_not_zero", []itemResult{{Item: scoredItem("E01"), A: noDataAgg()}}, func(t *testing.T, rows []summaryRow) {
			r, ok := findRow(rows, modeA, groupIndependent, "kcal")
			if !ok || r.N != 0 || r.NoDataCount != 1 || !sameFloat(r.MAPE, nan) {
				t.Errorf("得到 %+v ok=%v", r, ok)
			}
		}},
		{"mode_b_density_scaled_to_per_100g", []itemResult{
			// per100g kcal = 50 → 官方 0.5 kcal/g；模型 1.0 kcal/g → 以 kcal/100g 計：官方 50、模型 100、APE 100、Abs 50.
			{Item: scoredItem("E01"), A: aggOf(100, 10, 20, 30), B: aggOf(1.0)},
		}, func(t *testing.T, rows []summaryRow) {
			r, ok := findRow(rows, modeB, groupIndependent, "kcal_per_100g")
			if !ok || r.N != 1 || r.APECount != 1 || !approx(r.MAPE, 100) || !approx(r.MedianAbsErr, 50) {
				t.Errorf("得到 %+v ok=%v", r, ok)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, summarize(tc.results))
		})
	}
}

// ---- [F1208-48] 模式 B：份量字串解析與單位熱量 ----

func TestParsePortionGrams(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		grams float64
		ok    bool
	}{
		{"space_gongke", "200 公克", 200, true},
		{"no_space_gongke", "200公克", 200, true},
		{"ke", "200 克", 200, true},
		{"g_lower", "200g", 200, true},
		{"g_upper", "200 G", 200, true},
		{"ml_lower", "700ml", 700, true},
		{"ml_upper", "700ML", 700, true},
		{"haosheng", "700 毫升", 700, true},
		{"ml_mixed", "350 mL", 350, true},
		{"approx_prefix", "約 250 公克", 250, true},
		{"bowl_with_grams", "一碗(約 200 公克)", 200, true},
		{"range_dash_midpoint", "200-250 公克", 225, true},
		{"range_tilde_midpoint", "200~250g", 225, true},
		{"decimal", "12.5g", 12.5, true},
		{"bowl_only", "一碗", 0, false},
		{"empty_string", "", 0, false},
		{"kilogram_unsupported", "1.5公斤", 0, false},
		{"zero_grams", "0 公克", 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, ok := parsePortionGrams(tc.in)
			if ok != tc.ok || !approx(g, tc.grams) {
				t.Errorf("parsePortionGrams(%q) = (%v, %v)，期望 (%v, %v)", tc.in, g, ok, tc.grams, tc.ok)
			}
		})
	}
}

func food(portion string, kcal float64) meal.FoodItem {
	return meal.FoodItem{Name: "x", Portion: portion, Nutrients: meal.Nutrients{Calories: kcal}}
}

func TestMealDensity(t *testing.T) {
	tests := []struct {
		name  string
		foods []meal.FoodItem
		want  float64
		ok    bool
	}{
		{"single_food", []meal.FoodItem{food("200 公克", 300)}, 1.5, true},
		{"two_foods_both_with_grams", []meal.FoodItem{food("100g", 100), food("50 g", 50)}, 1.0, true},
		{"one_food_without_grams", []meal.FoodItem{food("100g", 100), food("一碗", 50)}, 0, false},
		{"empty_foods", nil, 0, false},
		{"zero_total_grams", []meal.FoodItem{food("0 公克", 100)}, 0, false},
		{"zero_kcal_with_grams", []meal.FoodItem{food("100g", 0)}, 0, true},
		{"milliliters_count_as_grams", []meal.FoodItem{food("700 ml", 658)}, 0.94, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := mealDensity(tc.foods)
			if ok != tc.ok || !approx(got, tc.want) {
				t.Errorf("mealDensity = (%v, %v)，期望 (%v, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

// ---- [F1208-49] 管線、預計次數、報告、固定 5 次 ----

// fakeEstimator 記下收到的每一句話與呼叫次數；fn 依「該句第幾次呼叫」決定回什麼.
type fakeEstimator struct {
	texts   []string
	perText map[string]int
	fn      func(text string, n int) (*TextEstimate, string, error)
}

func (f *fakeEstimator) estimate(_ context.Context, text string) (*TextEstimate, string, error) {
	if f.perText == nil {
		f.perText = map[string]int{}
	}
	n := f.perText[text]
	f.perText[text]++
	f.texts = append(f.texts, text)
	return f.fn(text, n)
}

func (f *fakeEstimator) count(text string) int { return f.perText[text] }

// scaledNutrients 與 scoredItem 的官方值（100 / 10 / 20 / 30）成比例.
func scaledNutrients(scale float64) meal.Nutrients {
	return meal.Nutrients{Calories: 100 * scale, ProteinG: 10 * scale, FatG: 20 * scale, CarbsG: 30 * scale}
}

// foodEstimate 一餐一樣食物；Total 與 Foods 一致.
func foodEstimate(portion string, scale float64) *TextEstimate {
	n := scaledNutrients(scale)
	return &TextEstimate{IsFood: true, Meals: []MealEstimate{{
		Foods: []meal.FoodItem{{Name: "x", Portion: portion, Nutrients: n}},
		Total: n,
	}}}
}

func TestEvaluateBaseline(t *testing.T) {
	items := []baselineItem{scoredItem("S1"), unscoredItem("N1")}
	const runs = 5
	scaleFn := func(scale float64) func(string, int) (*TextEstimate, string, error) {
		return func(string, int) (*TextEstimate, string, error) { return foodEstimate("200g", scale), "m1", nil }
	}
	tests := []struct {
		name  string
		fn    func(text string, n int) (*TextEstimate, string, error)
		check func(t *testing.T, res []itemResult, f *fakeEstimator)
	}{
		{"exact_match_zero_error", scaleFn(1), func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			for _, r := range summarize(res) {
				if r.N != 1 || !approx(r.MedianAbsErr, 0) || (r.APECount > 0 && !approx(r.MAPE, 0)) {
					t.Errorf("完全等於官方值時誤差應為 0：%+v", r)
				}
			}
		}},
		{"model_always_double_mape_100", scaleFn(2), func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			rows := summarize(res)
			for _, n := range []string{"kcal", "protein_g", "fat_g", "carb_g"} {
				r, ok := findRow(rows, modeA, groupIndependent, n)
				if !ok || !approx(r.MAPE, 100) {
					t.Errorf("%s: %+v ok=%v", n, r, ok)
				}
			}
			if r, ok := findRow(rows, modeB, groupIndependent, "kcal_per_100g"); !ok || !approx(r.MAPE, 100) {
				t.Errorf("模式 B: %+v ok=%v", r, ok)
			}
		}},
		{"two_of_five_err_median_of_remaining", func(text string, n int) (*TextEstimate, string, error) {
			if text == "pin-S1" && (n == 1 || n == 3) {
				return nil, "", errors.New("unavailable")
			}
			// 模式 A 剩下 3 次（n=0,2,4）縮放 0.9 / 1.0 / 1.1 → kcal 90 / 100 / 110，中位數 100.
			return foodEstimate("200g", 0.9+0.05*float64(n)), "m1", nil
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			a := res[0].A
			if a.ErrRuns != 2 || a.ValidRuns != 3 || a.NoData || !approx(a.Medians[0], 100) {
				t.Errorf("得到 %+v", a)
			}
		}},
		{"all_five_err_no_data_not_zero_or_hundred", func(string, int) (*TextEstimate, string, error) {
			return nil, "", errors.New("unavailable")
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			if !res[0].A.NoData || res[0].A.ErrRuns != runs {
				t.Fatalf("得到 %+v", res[0].A)
			}
			r, ok := findRow(summarize(res), modeA, groupIndependent, "kcal")
			if !ok || r.N != 0 || r.NoDataCount != 1 || !math.IsNaN(r.MAPE) {
				t.Errorf("全失敗不得被當成誤差 0 或 100%%：%+v", r)
			}
		}},
		{"clarify_counts_as_error", func(string, int) (*TextEstimate, string, error) {
			e := foodEstimate("200g", 1)
			e.Clarify = &Clarify{}
			return e, "m1", nil
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			if res[0].A.ErrRuns != runs || !res[0].A.NoData {
				t.Errorf("得到 %+v", res[0].A)
			}
		}},
		{"not_food_counts_as_error", func(string, int) (*TextEstimate, string, error) {
			e := foodEstimate("200g", 1)
			e.IsFood = false
			return e, "m1", nil
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			if res[0].A.ErrRuns != runs || res[0].B.ErrRuns != runs {
				t.Errorf("A=%+v B=%+v", res[0].A, res[0].B)
			}
		}},
		{"no_meals_counts_as_error", func(string, int) (*TextEstimate, string, error) {
			return &TextEstimate{IsFood: true}, "m1", nil
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			if res[0].A.ErrRuns != runs {
				t.Errorf("得到 %+v", res[0].A)
			}
		}},
		{"unscored_item_only_mode_b", scaleFn(1), func(t *testing.T, res []itemResult, f *fakeEstimator) {
			n1 := res[1]
			if n1.A.ValidRuns+n1.A.ErrRuns+n1.A.NoGramRuns != 0 || n1.B.ValidRuns != runs {
				t.Errorf("A=%+v B=%+v", n1.A, n1.B)
			}
			if f.count("txt-N1") != runs || f.count("pin-N1") != 0 {
				t.Errorf("N1 txt=%d pin=%d", f.count("txt-N1"), f.count("pin-N1"))
			}
		}},
		{"mode_a_sends_pinned_mode_b_sends_text", scaleFn(1), func(t *testing.T, res []itemResult, f *fakeEstimator) {
			if f.count("pin-S1") != runs || f.count("txt-S1") != runs {
				t.Errorf("pin-S1=%d txt-S1=%d；所有句子 %v", f.count("pin-S1"), f.count("txt-S1"), f.texts)
			}
		}},
		{"two_meals_are_summed", func(string, int) (*TextEstimate, string, error) {
			half := scaledNutrients(0.5)
			m := MealEstimate{Foods: []meal.FoodItem{{Name: "x", Portion: "100g", Nutrients: half}}, Total: half}
			return &TextEstimate{IsFood: true, Meals: []MealEstimate{m, m}}, "m1", nil
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			a, b := res[0].A, res[0].B
			// 兩餐各 50 大卡 → 合計 100；Foods 併成 200 g、100 大卡 → 0.5 kcal/g.
			if !approx(a.Medians[0], 100) || !approx(a.Medians[1], 10) || !approx(a.Medians[2], 20) || !approx(a.Medians[3], 30) {
				t.Errorf("模式 A 應取兩餐 Total 加總：%v", a.Medians)
			}
			if !approx(b.Medians[0], 0.5) {
				t.Errorf("模式 B 應把兩餐 Foods 併起來算：%v", b.Medians)
			}
		}},
		{"unparseable_portion_is_no_gram_not_error", func(string, int) (*TextEstimate, string, error) {
			return foodEstimate("一碗", 1), "m1", nil
		}, func(t *testing.T, res []itemResult, _ *fakeEstimator) {
			if res[0].B.NoGramRuns != runs || res[0].B.ErrRuns != 0 || !res[0].B.NoData || res[0].A.ValidRuns != runs {
				t.Errorf("A=%+v B=%+v", res[0].A, res[0].B)
			}
		}},
		{"total_calls_equal_planned_and_models_counted", scaleFn(1), func(t *testing.T, res []itemResult, f *fakeEstimator) {
			if want := plannedCalls(items, runs); len(f.texts) != want || want != 15 {
				t.Errorf("呼叫 %d 次，plannedCalls=%d（期望 15）", len(f.texts), want)
			}
			if got := sumModels(res)["m1"]; got != 15 {
				t.Errorf("sumModels[m1] = %d，期望 15", got)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeEstimator{fn: tc.fn}
			res := evaluateBaseline(context.Background(), items, f.estimate, runs)
			if len(res) != len(items) || res[0].Item.ID != "S1" || res[1].Item.ID != "N1" {
				t.Fatalf("結果要保留輸入順序，得到 %d 項", len(res))
			}
			tc.check(t, res, f)
		})
	}
}

func TestPlannedCalls(t *testing.T) {
	tests := []struct {
		name  string
		items []baselineItem
		runs  int
		want  int
	}{
		{"empty", nil, 5, 0},
		{"one_scored_two_modes", []baselineItem{scoredItem("S1")}, 5, 10},
		{"one_unscored_mode_b_only", []baselineItem{unscoredItem("N1")}, 5, 5},
		{"mixed", []baselineItem{scoredItem("S1"), scoredItem("S2"), unscoredItem("N1")}, 5, 25},
		{"zero_runs", []baselineItem{scoredItem("S1"), unscoredItem("N1")}, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := plannedCalls(tc.items, tc.runs); got != tc.want {
				t.Errorf("plannedCalls = %d，期望 %d", got, tc.want)
			}
		})
	}
}

// [F1208-52] TestWorstCaseRequests 守最壞請求數算式（估算次數 × MaxTotalAttempts，未設 = 3）.
func TestWorstCaseRequests(t *testing.T) {
	tests := []struct {
		name              string
		planned, attempts int
		want              int
	}{
		{"default_attempts_when_unset", 430, 0, 1290}, // [F1225-33].
		{"explicit_attempts", 430, 2, 860},
		{"zero_planned", 0, 0, 0},
		{"single_attempt", 5, 1, 5},
		{"negative_attempts_use_default", 10, -1, 30},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := worstCaseRequests(tc.planned, tc.attempts); got != tc.want {
				t.Errorf("worstCaseRequests(%d, %d) = %d，期望 %d", tc.planned, tc.attempts, got, tc.want)
			}
		})
	}
}

func reportFixture() []itemResult {
	return []itemResult{
		{Item: scoredItem("B01"), A: aggOf(200, 20, 40, 60), B: aggOf(1.0)},
		{Item: scoredWith("E01", func(i *baselineItem) { i.Category = "小吃" }), A: aggOf(150, 15, 30, 45), B: aggOf(0.75)},
		{Item: unscoredItem("N01"), B: aggOf(1.2)},
	}
}

func TestFormatReport(t *testing.T) {
	smallOfficial := scoredWith("S9", func(i *baselineItem) {
		i.Kcal, i.ProteinG, i.FatG, i.CarbG = fp(5), fp(1), fp(1), fp(1)
	})
	tests := []struct {
		name    string
		results []itemResult
		models  map[string]int
		match   []string // 正規表達式，每個都要命中.
		contain []string
	}{
		{
			"prompt_ref_and_independent_each_have_numbers", reportFixture(), nil,
			[]string{`(?m)prompt_ref\s+kcal\s.*MAPE=100\.0%`, `(?m)independent\s+kcal\s.*MAPE=50\.0%`},
			[]string{"模式 A", "模式 B"},
		},
		{"unscored_marked_not_scored", reportFixture(), nil, nil, []string{"無官方值項 · 不計分 · 只列模型中位數與最小–最大", "N01"}},
		{"ape_count_zero_prints_na", []itemResult{{Item: smallOfficial, A: aggOf(6, 2, 2, 2)}}, nil, []string{`(?m)MAPE=n/a`}, nil},
		{"never_nan_or_inf_with_no_data", []itemResult{
			{Item: scoredItem("S2"), A: noDataAgg(), B: noDataAgg()},
			{Item: unscoredItem("N02"), B: noDataAgg()},
		}, nil, nil, []string{"n/a"}},
		{"empty_results_no_panic", nil, nil, nil, []string{"模式 A"}},
		{
			"models_table_present", reportFixture(),
			map[string]int{"m-a": 3, "m-b": 7},
			[]string{`m-a\D+3`, `m-b\D+7`},
			[]string{"回答模型次數", "取不到克數 / 失敗次數", "最小–最大"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := formatReport(tc.results, tc.models)
			for _, re := range tc.match {
				if !regexp.MustCompile(re).MatchString(out) {
					t.Errorf("報告應符合 %s：\n%s", re, out)
				}
			}
			for _, s := range tc.contain {
				if !strings.Contains(out, s) {
					t.Errorf("報告應含 %q：\n%s", s, out)
				}
			}
			for _, bad := range []string{"NaN", "Inf"} {
				if strings.Contains(out, bad) {
					t.Errorf("報告不得含 %q：\n%s", bad, out)
				}
			}
		})
	}
}

func TestBaselineRunsIsFive(t *testing.T) {
	got := baselineRuns
	if got != 5 {
		t.Errorf("baselineRuns = %d，user 要求每句跑 5 次取中位數", got)
	}
}

// ---- [F1208-50] 記錄回答模型的 Completer 包裝 ----

type stubCompleter struct {
	results []ai.Result
	calls   int
}

func (f *stubCompleter) Complete(_ context.Context, _ *ai.Request) ai.Result {
	r := f.results[f.calls]
	f.calls++
	return r
}

func TestModelRecorder(t *testing.T) {
	tests := []struct {
		name    string
		results []ai.Result
		want    string
	}{
		{"records_inner_model", []ai.Result{{Text: "ok", Provider: "p-x", Model: "m-y"}}, "m-y"},
		{"second_call_overwrites_first", []ai.Result{
			{Text: "a", Provider: "p-x", Model: "m-y"},
			{Text: "b", Provider: "p-x", Model: "m-z"},
		}, "m-z"},
		{"failed_result_has_empty_model", []ai.Result{{Provider: "p-x", Model: ""}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &modelRecorder{inner: &stubCompleter{results: tc.results}}
			var last ai.Result
			for range tc.results {
				last = rec.Complete(context.Background(), &ai.Request{})
			}
			if rec.model != tc.want {
				t.Errorf("model = %q，期望 %q", rec.model, tc.want)
			}
			if want := tc.results[len(tc.results)-1]; last.Text != want.Text || last.Provider != want.Provider {
				t.Errorf("要原樣回傳 inner 的結果：%+v", last)
			}
		})
	}
}

// acceptingCompleter 依序把每份回答交給 Accept，模仿路由退掉一份後換下一個模型.
type acceptingCompleter []string

func (c acceptingCompleter) Complete(_ context.Context, req *ai.Request) ai.Result {
	for _, text := range c {
		if req.Accept(text) {
			return ai.Result{Text: text}
		}
	}
	return ai.Result{}
}

// [F1225-34] 偏差 = |kcal-(4P+4C+9F)|/kcal，kcal 為 0 的品項不計；p90、p95 取最近秩.
func TestBaselineAnomalyStats(t *testing.T) {
	ranked := make([]rawFood, 0, 20)
	for i := 20; i >= 1; i-- { // 倒序放入，偏差依序是 0.01 到 0.20.
		ranked = append(ranked, rawFood{Calories: 100, ProteinG: float64(100-i) / 4})
	}
	tests := []struct {
		name  string
		items []rawFood
		want  anomalyStats
	}{
		{"three_by_hand_and_zero_kcal", []rawFood{
			{Calories: 100, ProteinG: 10, CarbsG: 10},           // 80 → 0.20
			{Calories: 200, ProteinG: 10, CarbsG: 10, FatG: 10}, // 170 → 0.15
			{Calories: 100, ProteinG: 10, CarbsG: 10, FatG: 10}, // 170 → 0.70
			{Calories: 0, ProteinG: 501},
		}, anomalyStats{DroppedCalories: 1, Deviations: 3, Median: 0.2, P90: 0.7, P95: 0.7, Max: 0.7}},
		{"nearest_rank", ranked, anomalyStats{Deviations: 20, Median: 0.105, P90: 0.18, P95: 0.19, Max: 0.2}},
		{"zeroed_grams", []rawFood{{Calories: 100, ProteinG: 501}}, anomalyStats{ZeroedGrams: 1, Deviations: 1, Median: 19.04, P90: 19.04, P95: 19.04, Max: 19.04}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeAnomalyStats(tc.items)
			if got.DroppedCalories != tc.want.DroppedCalories || got.ZeroedGrams != tc.want.ZeroedGrams || got.Deviations != tc.want.Deviations {
				t.Errorf("counts = %+v, want %+v", got, tc.want)
			}
			if !approx(got.Median, tc.want.Median) || !approx(got.P90, tc.want.P90) || !approx(got.P95, tc.want.P95) || !approx(got.Max, tc.want.Max) {
				t.Errorf("distribution = %+v, want %+v", got, tc.want)
			}
		})
	}
	t.Run("recorder_keeps_rejected_answers", func(t *testing.T) {
		rec := &modelRecorder{inner: acceptingCompleter{"bad", "good"}}
		var seen []string
		rec.Complete(context.Background(), &ai.Request{Accept: func(text string) bool {
			seen = append(seen, text)
			return text == "good"
		}})
		if strings.Join(rec.answers, ",") != "bad,good" || strings.Join(seen, ",") != "bad,good" {
			t.Errorf("answers = %v, accept saw %v", rec.answers, seen)
		}
	})
	t.Run("raw_foods_of_both_formats", func(t *testing.T) {
		nested := rawFoodsOf(`x {"meals":[{"foods":[{"calories":3001}]},{"foods":[{"calories":1}]}]} y`)
		flat := rawFoodsOf(`{"kind":"food","foods":[{"calories":2}]}`)
		if len(nested) != 2 || nested[0].Calories != 3001 || len(flat) != 1 || len(rawFoodsOf("no json")) != 0 {
			t.Errorf("rawFoodsOf = %+v / %+v", nested, flat)
		}
	})
}

// ================================================================
// 以下是量測用的純函式（放在測試檔裡：不進正式 binary，也不匯出任何東西）.
// ================================================================

// [F1208-43] 基準檔的一筆；可為 null 的營養素用指標，null 的字串欄位解成空字串.
type baselineItem struct {
	ID         string          `json:"id"`
	Category   string          `json:"category"`
	Text       string          `json:"text"`
	TextPinned string          `json:"text_pinned"`
	Portion    string          `json:"portion"`
	Kcal       *float64        `json:"kcal"`
	ProteinG   *float64        `json:"protein_g"`
	FatG       *float64        `json:"fat_g"`
	CarbG      *float64        `json:"carb_g"`
	Per100g    *baselinePer100 `json:"per100g"`
	SourceURL  string          `json:"source_url"`
}

type baselinePer100 struct {
	Kcal     *float64 `json:"kcal"`
	ProteinG *float64 `json:"protein_g"`
	FatG     *float64 `json:"fat_g"`
	CarbG    *float64 `json:"carb_g"`
}

// nutrientNames 四項營養素的固定順序（聚合結果的位置、報告的列都照這個順序）.
var nutrientNames = []string{"kcal", "protein_g", "fat_g", "carb_g"}

// officialValues 有官方值項的四項營養素（順序同 nutrientNames）；沒有官方值回 nil.
func officialValues(it *baselineItem) []float64 {
	if it.Kcal == nil || it.ProteinG == nil || it.FatG == nil || it.CarbG == nil {
		return nil
	}
	return []float64{*it.Kcal, *it.ProteinG, *it.FatG, *it.CarbG}
}

func finiteNonNegative(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

// loadBaseline 讀基準檔、解析並驗證.
func loadBaseline(path string) ([]baselineItem, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read baseline: %w", err)
	}
	var items []baselineItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("parse baseline: %w", err)
	}
	if err := validateBaseline(items); err != nil {
		return nil, fmt.Errorf("validate baseline: %w", err)
	}
	return items, nil
}

// validateBaseline 回全部問題（errors.Join，一個問題一行）.
// 鐵則：有官方值的項必須四項營養素、text_pinned、source_url、per100g.kcal 齊全；無官方值的項一個數字都不准有（查不到就空，不自己估）.
func validateBaseline(items []baselineItem) error {
	var reasons []string
	if len(items) == 0 {
		reasons = append(reasons, "no items")
	}
	seen := map[string]bool{}
	for i := range items {
		it := &items[i]
		if it.ID == "" {
			reasons = append(reasons, fmt.Sprintf("empty id at index %d", i))
		} else if seen[it.ID] {
			reasons = append(reasons, "duplicate id: "+it.ID)
		}
		seen[it.ID] = true
		if strings.TrimSpace(it.Text) == "" {
			reasons = append(reasons, "empty text: "+it.ID)
		}
		if it.Kcal == nil {
			if it.ProteinG != nil || it.FatG != nil || it.CarbG != nil || it.Per100g != nil {
				reasons = append(reasons, "unscored item has hand-filled value: "+it.ID)
			}
			continue
		}
		fields := []*float64{it.Kcal, it.ProteinG, it.FatG, it.CarbG}
		for k, f := range fields {
			switch {
			case f == nil:
				reasons = append(reasons, "scored item missing "+nutrientNames[k]+": "+it.ID)
			case !finiteNonNegative(*f):
				reasons = append(reasons, "scored item invalid "+nutrientNames[k]+": "+it.ID)
			}
		}
		if strings.TrimSpace(it.TextPinned) == "" {
			reasons = append(reasons, "scored item without text_pinned: "+it.ID)
		}
		if strings.TrimSpace(it.SourceURL) == "" {
			reasons = append(reasons, "scored item without source_url: "+it.ID)
		}
		if it.Per100g == nil || it.Per100g.Kcal == nil || !finiteNonNegative(*it.Per100g.Kcal) {
			reasons = append(reasons, "scored item without per100g.kcal: "+it.ID)
		}
	}
	errs := make([]error, 0, len(reasons))
	for _, r := range reasons {
		errs = append(errs, errors.New(r))
	}
	return errors.Join(errs...)
}

// [F1208-44] 官方值小於這個數只報絕對誤差、不入 MAPE（分母太小會把百分比放大成雜訊）.
const minAPEBase = 10.0

type valueScore struct {
	Abs, APE     float64
	Valid, APEOK bool
}

// scoreValue 單項誤差：任一為 NaN / Inf / 負 → 無效；官方值夠大才算 APE.
func scoreValue(model, official float64) valueScore {
	if !finiteNonNegative(model) || !finiteNonNegative(official) {
		return valueScore{}
	}
	s := valueScore{Abs: math.Abs(model - official), Valid: true}
	if official >= minAPEBase {
		s.APEOK = true
		s.APE = s.Abs / official * 100
	}
	return s
}

// [F1208-45] medianOf 濾掉 NaN / Inf / 負值後取中位數（偶數個取中間兩個平均）；n 是剩下幾個；不改動傳入的 slice.
func medianOf(vals []float64) (median float64, n int) {
	s := make([]float64, 0, len(vals))
	for _, v := range vals {
		if finiteNonNegative(v) {
			s = append(s, v)
		}
	}
	n = len(s)
	if n == 0 {
		return 0, 0
	}
	sort.Float64s(s)
	if n%2 == 1 {
		return s[n/2], n
	}
	return (s[n/2-1] + s[n/2]) / 2, n
}

// [F1208-46] runOutcome 一次呼叫的結果；Vals 是該次的各位置數值（模式 A 四項營養素、模式 B 一個單位熱量）.
type runOutcome struct {
	Vals   []float64
	Err    error
	NoGram bool // 模式 B 取不到克數：不算錯，但也不入中位數.
	Model  string
}

// runAgg 同一句話多次呼叫的聚合.
type runAgg struct {
	Medians, Mins, Maxs []float64
	ValidRuns, ErrRuns  int
	NoGramRuns          int
	NoData              bool
	Models              map[string]int
}

// aggregateRuns 錯誤次與取不到克數的那次整次不入中位數；其餘每個位置各自取中位數與最小 / 最大；沒有任何有效次 = NoData.
func aggregateRuns(runs []runOutcome, width int) runAgg {
	res := runAgg{Models: map[string]int{}}
	var valid [][]float64
	for i := range runs {
		r := &runs[i]
		if r.Model != "" {
			res.Models[r.Model]++
		}
		if r.Err != nil {
			res.ErrRuns++
			continue
		}
		if r.NoGram {
			res.NoGramRuns++
			continue
		}
		res.ValidRuns++
		valid = append(valid, r.Vals)
	}
	res.NoData = res.ValidRuns == 0
	nan := math.NaN()
	for pos := 0; pos < width; pos++ {
		var col []float64
		for _, v := range valid {
			if pos < len(v) && finiteNonNegative(v[pos]) {
				col = append(col, v[pos])
			}
		}
		med, n := medianOf(col)
		if n == 0 {
			res.Medians = append(res.Medians, nan)
			res.Mins = append(res.Mins, nan)
			res.Maxs = append(res.Maxs, nan)
			continue
		}
		lo, hi := col[0], col[0]
		for _, v := range col {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
		res.Medians = append(res.Medians, med)
		res.Mins = append(res.Mins, lo)
		res.Maxs = append(res.Maxs, hi)
	}
	return res
}

// [F1208-47] 分組：提示詞內嵌參考值的題與其餘分開統計（內嵌的題模型是「看過答案」，不能和獨立題混算）.
const (
	groupUnscored    = "unscored"
	groupPromptRef   = "prompt_ref"
	groupIndependent = "independent"
)

var promptRefIDs = map[string]bool{"B01": true, "B02": true, "B03": true, "S05": true, "N04": true, "N06": true}

// groupOf 無官方值優先於其他判定.
func groupOf(it baselineItem) string { //nolint:gocritic // hugeParam: 開工單函式契約寫死以值傳入，測試與呼叫端都照這個簽名
	switch {
	case it.Kcal == nil:
		return groupUnscored
	case promptRefIDs[it.ID]:
		return groupPromptRef
	default:
		return groupIndependent
	}
}

const (
	modeA = "A" // text_pinned，份量鎖進句子，比四項營養素.
	modeB = "B" // 自然句，只比單位熱量.

	nutrientDensity = "kcal_per_100g"
)

// itemResult 一筆基準項的兩種模式結果.
type itemResult struct {
	Item baselineItem
	A, B runAgg
}

type summaryRow struct {
	Mode, Group, Nutrient string
	N, APECount           int // N：有資料的項數；APECount：其中官方值夠大、進 MAPE 的項數.
	MAPE, MedianAbsErr    float64
	NoDataCount           int
}

type summaryAcc struct {
	n, apeN, noData int
	apeSum          float64
	abs             []float64
}

func (a *summaryAcc) add(model, official float64) {
	if !finiteNonNegative(official) {
		return // 官方值缺失由 summarize 的 officialValues 先擋；這裡只是 NaN 防禦.
	}
	s := scoreValue(model, official)
	if !s.Valid {
		a.noData++ // [F1208-51] 模型值無效（全部成功次都是負值或 NaN）= 無資料，不從分母消失
		return
	}
	a.n++
	a.abs = append(a.abs, s.Abs)
	if s.APEOK {
		a.apeN++
		a.apeSum += s.APE
	}
}

func (a *summaryAcc) row(mode, group, nutrient string) summaryRow {
	r := summaryRow{
		Mode: mode, Group: group, Nutrient: nutrient, N: a.n, APECount: a.apeN, NoDataCount: a.noData,
		MAPE: math.NaN(), MedianAbsErr: math.NaN(),
	}
	if a.apeN > 0 {
		r.MAPE = a.apeSum / float64(a.apeN)
	}
	if med, n := medianOf(a.abs); n > 0 {
		r.MedianAbsErr = med
	}
	return r
}

// summarize 只統計有官方值的項；NoData 的項不入分子分母、只記 NoDataCount.
// 模式 B 的單位熱量（kcal/g）乘 100 換成 kcal/100g 再比：kcal/g 約 0.3~5，全部低於 minAPEBase，不換算的話 MAPE 永遠是 n/a.
func summarize(results []itemResult) []summaryRow {
	type key struct{ mode, group, nutrient string }
	accs := map[key]*summaryAcc{}
	acc := func(k key) *summaryAcc {
		if accs[k] == nil {
			accs[k] = &summaryAcc{}
		}
		return accs[k]
	}
	categories := map[string]bool{}
	for i := range results {
		it := &results[i].Item
		group := groupOf(*it)
		off := officialValues(it)
		if group == groupUnscored || off == nil {
			continue
		}
		categories[it.Category] = true
		groups := []string{group, "category:" + it.Category}
		for _, g := range groups {
			for k, name := range nutrientNames {
				a := acc(key{modeA, g, name})
				if results[i].A.NoData {
					a.noData++
					continue
				}
				if k < len(results[i].A.Medians) {
					a.add(results[i].A.Medians[k], off[k])
				}
			}
		}
		// 模式 B 只分 prompt_ref / independent，且需要官方單位熱量.
		if it.Per100g == nil || it.Per100g.Kcal == nil {
			continue
		}
		a := acc(key{modeB, group, nutrientDensity})
		switch {
		case results[i].B.NoData:
			a.noData++
		case len(results[i].B.Medians) > 0:
			a.add(results[i].B.Medians[0]*100, *it.Per100g.Kcal)
		}
	}
	cats := make([]string, 0, len(categories))
	for c := range categories {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	groupOrder := []string{groupPromptRef, groupIndependent}
	for _, c := range cats {
		groupOrder = append(groupOrder, "category:"+c)
	}
	rows := []summaryRow{}
	for _, g := range groupOrder {
		for _, name := range nutrientNames {
			if a := accs[key{modeA, g, name}]; a != nil {
				rows = append(rows, a.row(modeA, g, name))
			}
		}
	}
	for _, g := range []string{groupPromptRef, groupIndependent} {
		if a := accs[key{modeB, g, nutrientDensity}]; a != nil {
			rows = append(rows, a.row(modeB, g, nutrientDensity))
		}
	}
	return rows
}

// [F1208-48] portionGramRE 份量字串裡的「數字 + 單位」；可帶區間（取中點）.
var portionGramRE = regexp.MustCompile(`(\d+(?:\.\d+)?)(?:\s*[-~～－]\s*(\d+(?:\.\d+)?))?\s*(公克|克|毫升|ml|mL|ML|g|G)`)

// parsePortionGrams 1 mL = 1 g（基準 .md 第 4 節的假設，未驗證；乳類偏差約個位數百分比）.
func parsePortionGrams(portion string) (grams float64, ok bool) {
	m := portionGramRE.FindStringSubmatch(portion)
	if m == nil {
		return 0, false
	}
	lo, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	grams = lo
	if m[2] != "" {
		hi, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			return 0, false
		}
		grams = (lo + hi) / 2
	}
	if grams <= 0 {
		return 0, false
	}
	return grams, true
}

// mealDensity 一餐的單位熱量（kcal/g）：每一樣食物的份量都解析得出克數、總克數大於 0 才算.
func mealDensity(foods []meal.FoodItem) (kcalPerG float64, ok bool) {
	var kcal, grams float64
	for i := range foods {
		g, gok := parsePortionGrams(foods[i].Portion)
		if !gok {
			return 0, false
		}
		kcal += foods[i].Calories
		grams += g
	}
	if grams <= 0 {
		return 0, false
	}
	return kcal / grams, true
}

// [F1208-49] 每句固定跑 5 次取中位數（user 要求；不做成環境變數，避免不同人跑出不同 N 而不可比）.
const baselineRuns = 5

// estimateFunc 一次估算：回估算結果與實際回答的模型名（取不到時為空字串）.
type estimateFunc func(ctx context.Context, text string) (est *TextEstimate, model string, err error)

var (
	errNotFoodEstimate = errors.New("estimate is not food")
	errClarifyEstimate = errors.New("estimate asks to clarify")
	errNoMealEstimate  = errors.New("estimate has no meals")
)

// runEstimate 呼叫一次並轉成 runOutcome；asB = 模式 B（取單位熱量），否則模式 A（取四項營養素的 Total 加總）.
// 算「錯」的條件：err、非食物、要追問、沒有任何一餐.
func runEstimate(ctx context.Context, est estimateFunc, text string, asB bool) runOutcome {
	e, model, err := est(ctx, text)
	out := runOutcome{Model: model}
	switch {
	case err != nil:
		out.Err = err
	case e == nil || !e.IsFood:
		out.Err = errNotFoodEstimate
	case e.Clarify != nil:
		out.Err = errClarifyEstimate
	case len(e.Meals) == 0:
		out.Err = errNoMealEstimate
	case asB:
		var foods []meal.FoodItem
		for i := range e.Meals {
			foods = append(foods, e.Meals[i].Foods...)
		}
		if d, ok := mealDensity(foods); ok {
			out.Vals = []float64{d}
		} else {
			out.NoGram = true
		}
	default:
		var total meal.Nutrients
		for i := range e.Meals {
			total.Add(&e.Meals[i].Total)
		}
		out.Vals = []float64{total.Calories, total.ProteinG, total.FatG, total.CarbsG}
	}
	return out
}

// evaluateBaseline 有官方值的項跑模式 A（text_pinned）與模式 B（text）；無官方值的項只跑模式 B（只存模型輸出、不比）.
func evaluateBaseline(ctx context.Context, items []baselineItem, est estimateFunc, runs int) []itemResult {
	results := make([]itemResult, 0, len(items))
	for i := range items {
		it := items[i]
		res := itemResult{Item: it}
		if it.Kcal != nil {
			outs := make([]runOutcome, 0, runs)
			for r := 0; r < runs; r++ {
				outs = append(outs, runEstimate(ctx, est, it.TextPinned, false))
			}
			res.A = aggregateRuns(outs, len(nutrientNames))
		}
		outs := make([]runOutcome, 0, runs)
		for r := 0; r < runs; r++ {
			outs = append(outs, runEstimate(ctx, est, it.Text, true))
		}
		res.B = aggregateRuns(outs, 1)
		results = append(results, res)
	}
	return results
}

// plannedCalls 預計呼叫次數：有官方值項 × runs（模式 A）+ 全部項 × runs（模式 B）.
func plannedCalls(items []baselineItem, runs int) int {
	if runs <= 0 {
		return 0
	}
	scored := 0
	for i := range items {
		if items[i].Kcal != nil {
			scored++
		}
	}
	return (scored + len(items)) * runs
}

// [F1208-52] worstCaseRequests 跨供應商 failover 的最壞請求數 = 估算次數 × MaxTotalAttempts；maxTotalAttempts <= 0 視為未設，用 ai 預設值.
func worstCaseRequests(planned, maxTotalAttempts int) int {
	if maxTotalAttempts <= 0 {
		maxTotalAttempts = ai.DefaultMaxTotalAttempts
	}
	return planned * maxTotalAttempts
}

// anomalyStats [F1225-34] 清洗前的超範圍數與 4/4/9 偏差分布；Deviations 是算得出偏差的品項數.
type anomalyStats struct {
	DroppedCalories, ZeroedGrams, Deviations int
	Median, P90, P95, Max                    float64
}

// deviation 熱量為 0 或負值的品項沒有分母，ok 為 false.
func deviation(f *rawFood) (ratio float64, ok bool) {
	if f.Calories <= 0 {
		return 0, false
	}
	return math.Abs(f.Calories-(4*f.ProteinG+4*f.CarbsG+9*f.FatG)) / f.Calories, true
}

// nearestRank 最近秩法：排序後第 ceil(pct% × n) 個；sorted 不可為空.
func nearestRank(sorted []float64, pct int) float64 {
	return sorted[(pct*len(sorted)+99)/100-1]
}

func computeAnomalyStats(items []rawFood) anomalyStats {
	var s anomalyStats
	s.DroppedCalories, s.ZeroedGrams = foodAnomalies(items)
	ratios := make([]float64, 0, len(items))
	for i := range items {
		if r, ok := deviation(&items[i]); ok {
			ratios = append(ratios, r)
		}
	}
	s.Deviations = len(ratios)
	if s.Deviations == 0 {
		s.Median, s.P90, s.P95, s.Max = math.NaN(), math.NaN(), math.NaN(), math.NaN()
		return s
	}
	sort.Float64s(ratios)
	s.Median, _ = medianOf(ratios)
	s.P90, s.P95, s.Max = nearestRank(ratios, 90), nearestRank(ratios, 95), ratios[len(ratios)-1]
	return s
}

// rawFoodsOf 取出回答原文裡清洗前的品項；meals 與頂層 foods 兩種格式都認.
func rawFoodsOf(answer string) []rawFood {
	start, end := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if start < 0 || end <= start {
		return nil
	}
	var raw rawText
	if json.Unmarshal([]byte(answer[start:end+1]), &raw) != nil {
		return nil
	}
	if len(raw.Meals) == 0 {
		return raw.Foods
	}
	var out []rawFood
	for i := range raw.Meals {
		out = append(out, raw.Meals[i].Foods...)
	}
	return out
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

// sumModels 把所有項、兩種模式的回答模型次數加總.
func sumModels(results []itemResult) map[string]int {
	out := map[string]int{}
	for i := range results {
		for m, n := range results[i].A.Models {
			out[m] += n
		}
		for m, n := range results[i].B.Models {
			out[m] += n
		}
	}
	return out
}

// fmtNum 無效值（NaN / Inf）一律印 n/a，報告裡不出現 NaN 與 Inf 字樣.
func fmtNum(v float64, format string) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "n/a"
	}
	return fmt.Sprintf(format, v)
}

func at(s []float64, i int) float64 {
	if i < 0 || i >= len(s) {
		return math.NaN()
	}
	return s[i]
}

// span 「中位數 [最小–最大]」.
func span(a *runAgg, i int, format string) string {
	return fmtNum(at(a.Medians, i), format) + " [" + fmtNum(at(a.Mins, i), format) + "–" + fmtNum(at(a.Maxs, i), format) + "]"
}

func writeSummary(b *strings.Builder, rows []summaryRow, mode string) {
	for _, r := range rows {
		if r.Mode != mode {
			continue
		}
		fmt.Fprintf(b, "%-22s %-14s N=%d APE數=%d MAPE=%s 絕對誤差中位數=%s 無資料=%d\n", r.Group, r.Nutrient, r.N, r.APECount,
			fmtNum(r.MAPE, "%.1f%%"), fmtNum(r.MedianAbsErr, "%.2f"), r.NoDataCount)
	}
}

// formatReport 純文字報告；只輸出基準檔內的句子與數字，不輸出金鑰或環境變數.
func formatReport(results []itemResult, models map[string]int) string {
	var b strings.Builder
	rows := summarize(results)
	scored, unscored := 0, 0
	for i := range results {
		if results[i].Item.Kcal == nil {
			unscored++
		} else {
			scored++
		}
	}
	fmt.Fprintf(&b, "== 營養準確度基準量測：%d 項有官方值、%d 項無官方值；每句 %d 次取中位數 ==\n", scored, unscored, baselineRuns)
	b.WriteString("\n== 模式 A（text_pinned，份量鎖進句子；官方值 <10 只報絕對誤差、不入 MAPE）==\n")
	b.WriteString("prompt_ref = 提示詞內嵌參考值的題（與 independent 分開統計）；category:* = 各分類\n")
	writeSummary(&b, rows, modeA)
	b.WriteString("\n== 模式 B（自然句，只比單位熱量 kcal/100g；1 mL = 1 g 為未驗證假設）==\n")
	writeSummary(&b, rows, modeB)

	b.WriteString("\n== 每項最小–最大 / 中位數（量模型自身的變異；模式 A：kcal / protein_g / fat_g / carb_g）==\n")
	for i := range results {
		r := &results[i]
		if r.Item.Kcal == nil {
			continue
		}
		fmt.Fprintf(&b, "%s [%s] 官方 %s | A:", r.Item.ID, groupOf(r.Item), fmtNum(*r.Item.Kcal, "%.0f"))
		if r.A.NoData {
			b.WriteString(" n/a（無有效次）")
		}
		for k := range nutrientNames {
			if !r.A.NoData {
				fmt.Fprintf(&b, " %s=%s", nutrientNames[k], span(&r.A, k, "%.1f"))
			}
		}
		b.WriteString("\n")
	}

	b.WriteString("\n== 無官方值項 · 不計分 · 只列模型中位數與最小–最大（量得到穩不穩、量不到準不準；單位 kcal/g）==\n")
	for i := range results {
		r := &results[i]
		if r.Item.Kcal != nil {
			continue
		}
		fmt.Fprintf(&b, "%s %s | B: %s\n", r.Item.ID, r.Item.Text, span(&r.B, 0, "%.2f"))
	}

	b.WriteString("\n== 取不到克數 / 失敗次數（A 失敗 / B 失敗 / B 取不到克數）==\n")
	for i := range results {
		r := &results[i]
		fmt.Fprintf(&b, "%s A失敗=%d B失敗=%d B取不到克數=%d\n", r.Item.ID, r.A.ErrRuns, r.B.ErrRuns, r.B.NoGramRuns)
	}

	b.WriteString("\n== 回答模型次數 ==\n")
	names := make([]string, 0, len(models))
	for m := range models {
		names = append(names, m)
	}
	sort.Strings(names)
	for _, m := range names {
		fmt.Fprintf(&b, "%s: %d\n", m, models[m])
	}
	return b.String()
}

// [F1208-50] modelRecorder 包住 Completer，記下最近一次呼叫回答的模型：EstimateText 本身不回傳 Model，
// 又不能另寫一條估算路徑，所以掛在 completer 上歸因 failover 換了哪個模型.
type modelRecorder struct {
	inner Completer
	model string
	// answers [F1225-34] 每一份回答原文，含被 Accept 退掉的（超範圍的值最常出現在那裡）.
	answers []string
}

func (r *modelRecorder) Complete(ctx context.Context, req *ai.Request) ai.Result {
	if accept := req.Accept; accept != nil {
		recording := *req
		recording.Accept = func(text string) bool {
			r.answers = append(r.answers, text)
			return accept(text)
		}
		req = &recording
	}
	res := r.inner.Complete(ctx, req)
	r.model = res.Model
	return res
}
