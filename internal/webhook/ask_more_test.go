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
		run + " 再跑10公里會不會太多":       run,
		run + " 再跑 10公里會不會太多":      run,
		run + "，再跑１０公里可以？":         run,
		run + " 要不要加跑10公里":         run,
		run + " 太累了 再跑10公里會不會太多":   run,
		run + " 累了再跑10公里會不會太多":     run,
		run + " 再跑10公里 會不會太多":      run,
		run + " 再跑10公里，可以嗎":        run,
		run + " 再跑5公里可以嗎 10公里呢":    run,
		run + " 再跑10公里好嗎 還是5公里就好呢": run,
		run + " 再跑800公尺會不會太多":      run,
		run + " 再跑半馬可以嗎":           run,
		"今天深蹲3組 再做5組會不會太多":         "今天深蹲3組",
	} {
		if got, cut := workoutDone(text, now); got != want || !cut {
			t.Errorf("workoutDone(%q) = %q, %v; want %q", text, got, cut, want)
		}
	}
	for _, text := range []string{
		"今天跑步了 30分鐘可以燃脂嗎", run + " 又跑了10公里會不會太多", run + " 又跑了 10公里會不會太多", run + " 5公里夠嗎", run + " 5公里", run + " 可以燃脂嗎",
		run + " 大概5公里算快嗎", run + " 深蹲3組會不會太多", "今天深蹲3組 每組12下會不會太多", run + " 又跑10公里了會不會太多", run + " 又跑了 大概 10公里會不會太多",
		run + " 再跑了10公里會不會太多", run + " 再跑5公里 消耗多少", run + " 再跑5公里消耗多少", run + " 再跑5公里 晚餐吃什麼好", run + " 再跑10公里會不會太多 平常都跑5公里",
		run + " 然後再深蹲3組 太累了", run + " 再跑5公里 太累了", "今天先跑步30分鐘 再騎車20公里 這樣會不會太多", "今天先跑步30分鐘 再騎車20公里 會不會太多",
		run + " 然後再深蹲3組 會不會太多", run + " 再跑10公里了 會不會太多", run + " 再跑完10公里會不會太多", run + " 再深蹲3組後膝蓋痛怎麼辦",
		run + " 再也不想動 腿超痠 5公里算快嗎", run + " 再跑5公里幾卡", run + " 再跑5公里熱量夠嗎", run + " 再跑5公里可以燃脂嗎", run + " 再跑5公里 這樣可以嗎",
	} {
		if got, cut := workoutDone(text, now); got != text || cut {
			t.Errorf("workoutDone(%q) = %q, %v; want the whole text", text, got, cut)
		}
	}
	for text, want := range map[string]string{
		"今天吃了一個漢堡 再吃一個會不會太多":       "今天吃了一個漢堡",
		"今天吃了一個漢堡 再吃一個 會不會太多":      "今天吃了一個漢堡",
		"今天吃了漢堡 再吃一個會不會太多 還喝一杯奶茶":  "今天吃了漢堡 還喝一杯奶茶",
		"今天吃了漢堡 再吃一個會不會太多 剛剛喝了奶茶":  "今天吃了漢堡 剛剛喝了奶茶",
		"今天吃了漢堡 再吃一個可以嗎 再喝一杯可樂可以嗎": "今天吃了漢堡",
		"今天吃了一碗飯 再加一顆蛋 熱量多少":       "今天吃了一碗飯 再加一顆蛋 熱量多少",
		"今天吃了一碗飯 再加一顆蛋熱量多少":        "今天吃了一碗飯 再加一顆蛋熱量多少",
		"今天吃了一碗飯 再加一顆蛋會不會太多":       "今天吃了一碗飯 再加一顆蛋會不會太多",
		"今天吃了一碗飯 再吃了一顆蛋會不會太多":      "今天吃了一碗飯 再吃了一顆蛋會不會太多",
		"今天午餐吃了漢堡 再喝一杯奶茶 太多了":      "今天午餐吃了漢堡 再喝一杯奶茶 太多了",
		"今天先吃了漢堡 再喝一杯奶茶會不會太多":      "今天先吃了漢堡 再喝一杯奶茶會不會太多",
		"今天吃了漢堡 再喝一杯奶茶後肚子痛怎麼辦":     "今天吃了漢堡 再喝一杯奶茶後肚子痛怎麼辦",
		"今天吃了漢堡 薯條會不會太多":           "今天吃了漢堡 薯條會不會太多",
		"再加一顆蛋可以嗎":                 "再加一顆蛋可以嗎",
	} {
		if got, plan := mealDonePart(text, now); got != want || plan {
			t.Errorf("mealDonePart(%q) = %q, %v; want %q", text, got, plan, want)
		}
	}
	if got, cut := mealBeforeAsk("午餐 再吃一個可以嗎"); cut {
		t.Errorf("a meal word alone is not food that was eaten, got %q", got)
	}
}
