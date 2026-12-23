package webhook

import (
	"testing"
	"time"
)

// TestAskedAmountIsNotDone [F1223-30] 又做又問：問句裡還沒做的量、還沒吃的東西不送去記錄.
func TestAskedAmountIsNotDone(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	const run = "今天跑步30分鐘"
	for text, want := range map[string]string{
		run + " 再跑10公里會不會太多":     run,
		run + " 再跑 10公里會不會太多":    run,
		run + "，再跑１０公里可以？":       run,
		run + " 要不要加跑10公里":       run,
		run + " 太累了 再跑10公里會不會太多": run,
		"今天深蹲3組 再做5組會不會太多":       "今天深蹲3組",
	} {
		if got, cut := workoutDone(text, now); got != want || !cut {
			t.Errorf("workoutDone(%q) = %q, %v; want %q", text, got, cut, want)
		}
	}
	for _, text := range []string{
		"今天跑步了 30分鐘可以燃脂嗎", run + " 又跑了10公里會不會太多", run + " 又跑了 10公里會不會太多", run + " 5公里夠嗎", run + " 5公里", run + " 可以燃脂嗎",
	} {
		if got, cut := workoutDone(text, now); got != text || cut {
			t.Errorf("workoutDone(%q) = %q, %v; want the whole text", text, got, cut)
		}
	}
	for text, want := range map[string]string{
		"今天吃了一個漢堡 再吃一個會不會太多":  "今天吃了一個漢堡",
		"今天吃了一碗飯 再加一顆蛋 熱量多少":  "今天吃了一碗飯 再加一顆蛋 熱量多少",
		"今天吃了一碗飯 再吃了一顆蛋會不會太多": "今天吃了一碗飯 再吃了一顆蛋會不會太多",
		"再加一顆蛋可以嗎":            "再加一顆蛋可以嗎",
	} {
		if got, plan := mealDonePart(text, now); got != want || plan {
			t.Errorf("mealDonePart(%q) = %q, %v; want %q", text, got, plan, want)
		}
	}
}
