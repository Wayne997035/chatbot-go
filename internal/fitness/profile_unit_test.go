package fitness

import "testing"

// [F1225-73] 整句只有一個數字加公斤／公分才採用；目標、否定、別的東西的重量與看不清的一律不採用.
func TestUnitOnlyProfile(t *testing.T) {
	accepted := []struct {
		text string
		want ProfileUpdate
	}{
		{"我最近瘦到 65公斤", ProfileUpdate{WeightKG: 65}},
		{"瘦到六十五公斤", ProfileUpdate{WeightKG: 65}},
		{"65.5kg", ProfileUpdate{WeightKG: 65.5}},
		{"我長高到 175公分", ProfileUpdate{HeightCM: 175}},
		{"現在 65 公斤", ProfileUpdate{WeightKG: 65}},
		{"我現在是 65公斤", ProfileUpdate{WeightKG: 65}},
		{"我約 65公斤", ProfileUpdate{WeightKG: 65}},
		{"是 65公斤", ProfileUpdate{WeightKG: 65}},
	}
	for _, tc := range accepted {
		t.Run(tc.text, func(t *testing.T) {
			if got, ok := UnitOnlyProfile(tc.text); !ok || got != tc.want {
				t.Errorf("UnitOnlyProfile(%q) = %+v, %v, want %+v, true", tc.text, got, ok, tc.want)
			}
		})
	}
	for _, text := range []string{
		"一直瘦到65公斤", "瘦了 35公斤", "想瘦到 65公斤", "希望瘦到 65公斤", "目標瘦到 65公斤",
		"還沒瘦到 65公斤", "三天瘦到65公斤", "體重不是70公斤", "我瘦到 65公斤 身高 170公分", "65公斤 175公分",
		"1165公斤", "20公斤", "瘦到 65公斤?", "深蹲到 60公斤", "瘦到 65",
		"背包重 30公斤", "總重量 100公斤", "今天量 65公斤",
		"行李是 30公斤", "行李約 30公斤", "包裹為 30公斤", "米才 30公斤",
	} {
		t.Run(text, func(t *testing.T) {
			if got, ok := UnitOnlyProfile(text); ok || got != (ProfileUpdate{}) {
				t.Errorf("UnitOnlyProfile(%q) = %+v, %v, want zero, false", text, got, ok)
			}
		})
	}
}
