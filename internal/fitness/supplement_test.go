package fitness

import (
	"testing"
	"time"
)

func TestValuesDiffer(t *testing.T) {
	const run, body = "跑步 30分鐘", "我最近瘦到 65公斤"
	for _, tt := range []struct {
		original, answer string
		want             bool
	}{
		{run, "記運動，不過是40分鐘才對", true},
		{run, "記運動，不是30分鐘是45分鐘", true}, // 先講舊值再講新值
		{run, "記運動，是45才對", true},
		{run, "記運動，其實只跑了二十", true},
		{run, "第二個，跑了1小時", true},
		{run, "第二個，跑了半小時", true},
		{run, "記運動，大概5公里", true},
		{run, "記運動，就是那30分鐘", false},
		{run, "第二個", false},
		{run, "第2個", false},
		{run, "選2", false},
		{run, "12/8 那天", false},
		{run, "三天前那次", false},
		{run, "幫我記一下", false},
		{"深蹲 5組10下", "再做8組", true},
		{"深蹲 60公斤", "是70公斤", true},
		{"跑步", "記運動，40分鐘", false}, // 原句沒有數值：在補
		{body, "更新，不對是66公斤", true},
		{body, "更新，是六十六公斤", true},
		{body, "更新，少打了，是65點5", true},
		{body, "更新，65公斤沒錯", false},
		{body, "更新 順便說我很開心", false},
	} {
		if got := ValuesDiffer(tt.original, tt.answer); got != tt.want {
			t.Errorf("ValuesDiffer(%q, %q) = %v, want %v", tt.original, tt.answer, got, tt.want)
		}
	}
}

func TestOnlyPicks(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	options, yesterday := []string{"記成一餐", "記成運動"}, -1
	for _, tt := range []struct {
		answer string
		picked *int
		want   bool
	}{
		{"第二個", nil, true},
		{"2", nil, true},
		{"選2", nil, true},
		{"記運動 2", nil, true},
		{"記成運動", nil, true},
		{"兩個都記", nil, true},
		{"應該是第二個那天吧", nil, true},
		{"第二個，謝謝", nil, true},
		{"記運動，就是那30分鐘", nil, true},
		{"記運動，是昨天跑的", nil, true},
		{"第二個，是昨天", &yesterday, true},
		{"第二個，是前天", &yesterday, false},
		{"第二個，不是上週二是上週三", &yesterday, false},
		{"第二個，不是12/1是11/30", &yesterday, false},
		{"第二個，是上個月", &yesterday, false},
		{"第二個，不是那天", &yesterday, false},
		{"記運動，打錯了是3", nil, false},
		{"記運動，是5", nil, false}, // 卡上沒有第 5 個
		{"記運動，是30公里", nil, false},
		{"記運動，是30秒", nil, false},
		{"記運動，沒有30分鐘啦", nil, false},
		{"記運動，多了一倍", nil, false},
		{"記運動，跑了2", nil, false},
		{"記運動，做了2", nil, false},
		{"記運動，就跑了兩", nil, false},
		{"第二個就可以了", nil, true},
		{"第二個就行", nil, true},
		{"只要第二個", nil, true},
		{"第二個，OK", nil, true},
		{"第二個，拜託", nil, true},
		{"兩個一起", nil, true},
		{"1跟2", nil, true},
		{"1跟5", nil, false},
	} {
		if got := OnlyPicks("跑步 30分鐘", tt.answer, options, now, tt.picked); got != tt.want {
			t.Errorf("OnlyPicks(%q) = %v, want %v", tt.answer, got, tt.want)
		}
	}
}

func TestSaysNumber(t *testing.T) {
	for answer, want := range map[string]bool{
		"更新，不對，是一百二": true, "更新，身高不對，是一百七": true, "更新，打錯了是5": true, "更新，66才對": true,
		"第2個": false, "2": false, "更新 順便說我很開心": false,
	} {
		if got := SaysNumber(answer, []string{"更新身體資料", "只是問問"}); got != want {
			t.Errorf("SaysNumber(%q) = %v, want %v", answer, got, want)
		}
	}
}

func TestActivityDiffers(t *testing.T) {
	for _, tt := range []struct {
		original, answer string
		want             bool
	}{
		{"跑步 30分鐘", "記運動，不過我是騎車不是跑步", true},
		{"跑步 30分鐘", "第二個，不過是游泳", true},
		{"跑步 30分鐘", "記運動，跑步沒錯", false},
		{"跑步 30分鐘", "記運動", false},
		{"動了 30分鐘", "記運動，是游泳", false},
	} {
		if got := ActivityDiffers(tt.original, tt.answer); got != tt.want {
			t.Errorf("ActivityDiffers(%q, %q) = %v, want %v", tt.original, tt.answer, got, tt.want)
		}
	}
}

func TestMentionsFuture(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	for text, want := range map[string]bool{
		"第二個，明天再跑1小時": true,
		"第二個，明早再跑":    true,
		"第二個，後天還要跑":   true,
		"第二個，下週三跑5公里": true,
		"第二個 明天":      true,
		"第二個，昨天也跑了":   false,
		"應該是第二個那天吧":   false,
	} {
		if got := MentionsFuture(text, now); got != want {
			t.Errorf("MentionsFuture(%q) = %v, want %v", text, got, want)
		}
	}
}
