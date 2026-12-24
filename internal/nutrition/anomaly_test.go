package nutrition

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"testing"
)

// captureAnomalyLog 把預設 logger 換成 buffer，測試結束還原.
func captureAnomalyLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

type anomalyLine struct {
	Msg     string `json:"msg"`
	Source  string `json:"source"`
	Dropped int    `json:"dropped_calories"`
	Zeroed  int    `json:"zeroed_grams"`
}

func anomalyLines(t *testing.T, out string) []anomalyLine {
	t.Helper()
	var lines []anomalyLine
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		var line anomalyLine
		if err := json.Unmarshal([]byte(l), &line); err != nil {
			t.Fatalf("log line %q: %v", l, err)
		}
		if line.Msg == "nutrition values rejected" {
			lines = append(lines, line)
		}
	}
	return lines
}

func anomalyFoodJSON(name string, kcal, protein, carbs, fat float64) string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	return `{"name":"` + name + `","portion":"SENTINELPORTION","calories":` + f(kcal) +
		`,"protein_g":` + f(protein) + `,"carbs_g":` + f(carbs) + `,"fat_g":` + f(fat) + `}`
}

func assertAnomalyLog(t *testing.T, out, source string, dropped, zeroed int) {
	t.Helper()
	lines := anomalyLines(t, out)
	if dropped == 0 && zeroed == 0 {
		if len(lines) != 0 {
			t.Fatalf("want no anomaly log, got:\n%s", out)
		}
		return
	}
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 anomaly log, got %d:\n%s", len(lines), out)
	}
	want := anomalyLine{Msg: "nutrition values rejected", Source: source, Dropped: dropped, Zeroed: zeroed}
	if lines[0] != want {
		t.Fatalf("anomaly log = %+v, want %+v", lines[0], want)
	}
	if strings.Contains(out, "SENTINEL") {
		t.Fatalf("anomaly log leaks model text:\n%s", out)
	}
}

// [F1225-31] 看圖：超範圍的品項數與欄位數記一行，清洗結果不變.
func TestFoodAnomaliesLogged(t *testing.T) {
	ok := anomalyFoodJSON("SENTINELOK", 100, 1, 1, 1)
	tests := []struct {
		name            string
		foods           []string
		kept            int // 0 = parseAnalysis 回 nil
		dropped, zeroed int
	}{
		{"all_legal", []string{ok, anomalyFoodJSON("SENTINELEDGE", 3000, 500, 0, 500)}, 2, 0, 0},
		{"calories_bounds", []string{
			anomalyFoodJSON("SENTINELA", 0, 1, 1, 1), anomalyFoodJSON("SENTINELB", 1, 1, 1, 1),
			anomalyFoodJSON("SENTINELC", 3000, 1, 1, 1), anomalyFoodJSON("SENTINELD", 3001, 1, 1, 1),
		}, 2, 2, 0},
		{"calories_rounded_first", []string{anomalyFoodJSON("SENTINELA", 0.4, 1, 1, 1), anomalyFoodJSON("SENTINELB", 3000.4, 1, 1, 1)}, 1, 1, 0},
		{"grams_bounds", []string{anomalyFoodJSON("SENTINELA", 100, -0.1, 500, 500.1)}, 1, 0, 2},
		{"dropped_item_grams_not_counted", []string{ok, anomalyFoodJSON("SENTINELA", 3001, 501, -1, 1)}, 1, 1, 0},
		{"name_dropped_item_grams_counted", []string{ok, anomalyFoodJSON("12345", 100, 501, 1, 1)}, 1, 0, 1},
		{"only_item_dropped", []string{anomalyFoodJSON("SENTINELA", 3001, 1, 1, 1)}, 0, 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureAnomalyLog(t)
			got := parseAnalysis(`{"kind":"food","foods":[` + strings.Join(tc.foods, ",") + `]}`)
			switch {
			case tc.kept == 0 && got != nil:
				t.Fatalf("want nil analysis, got %+v", got)
			case tc.kept > 0 && (got == nil || len(got.Foods) != tc.kept):
				t.Fatalf("want %d foods, got %+v", tc.kept, got)
			}
			assertAnomalyLog(t, buf.String(), "image", tc.dropped, tc.zeroed)
		})
	}
	t.Run("nan", func(t *testing.T) {
		nan := math.NaN()
		dropped, zeroed := foodAnomalies([]rawFood{{Calories: nan}, {Calories: 100, ProteinG: nan}})
		if dropped != 1 || zeroed != 1 {
			t.Fatalf("foodAnomalies(NaN) = %d, %d, want 1, 1", dropped, zeroed)
		}
	})
}

// [F1225-31] 文字：一次模型回答的所有餐加總記一行.
func TestTextAnomaliesLoggedOnce(t *testing.T) {
	ok := anomalyFoodJSON("SENTINELOK", 100, 1, 1, 1)
	big := anomalyFoodJSON("SENTINELBIG", 3001, 1, 1, 1)
	meals := func(a, b string) string {
		return `{"is_food":true,"meals":[{"meal_type":"lunch","foods":[` + a + `]},{"meal_type":"dinner","foods":[` + b + `]}]}`
	}
	tests := []struct {
		name            string
		answer          string
		wantNil         bool
		dropped, zeroed int
	}{
		{"two_meals_one_line", meals(ok+","+big, ok+","+big), false, 2, 0},
		{"grams_summed", meals(anomalyFoodJSON("SENTINELA", 100, 501, 1, 1), anomalyFoodJSON("SENTINELB", 100, 1, -1, 1)), false, 0, 2},
		{"top_level_format", `{"is_food":true,"foods":[` + ok + "," + big + `]}`, false, 1, 0},
		{"all_legal", meals(ok, ok), false, 0, 0},
		{"only_item_dropped", `{"is_food":true,"foods":[` + big + `]}`, true, 1, 0},
		{"not_food", `{"is_food":false,"foods":[` + big + `]}`, false, 0, 0},
		{"clarify", `{"is_food":true,"clarify":{"question":"幾碗","options":["一碗","兩碗"]},"foods":[` + big + `]}`, false, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureAnomalyLog(t)
			if got := parseTextEstimate(tc.answer, true); (got == nil) != tc.wantNil {
				t.Fatalf("estimate = %+v, wantNil %v", got, tc.wantNil)
			}
			assertAnomalyLog(t, buf.String(), "text", tc.dropped, tc.zeroed)
		})
	}
}

// [F1225-32] 網址規則會改清洗結果，快取版本要跟著加一.
func TestEstimateSchemaBumped(t *testing.T) {
	if estimateSchema != 2 {
		t.Fatalf("estimateSchema = %d, want 2", estimateSchema)
	}
}
