package fitness

import (
	"testing"
	"time"
)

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
		{"第二個，只跑了一下", nil, false},
		{"第二個，只做了一個", nil, false},
		{"第二個，麻煩記一下", nil, true},
		{"直接記運動", nil, true},
		{"記運動，thank you", nil, true},
		{"記運動😊", nil, true},
		{"兩個都記起來", nil, true},
		{"最早那天", nil, true},
		{"上面那個", nil, true},
		{"第二個才對", nil, true},
		{"第二個，感恩", nil, true},
		{"就昨天那一餐", nil, true},
		{"昨天那筆", nil, true},
		{"記運動，跑了兩個", nil, false},
		{"記運動，我要跑", nil, false},
		{"記運動，我才跑", nil, false},
		{"我要第二個", nil, true},
		{"就第二個那一個", nil, true},
		{"記運動，跑了2", nil, false},
		{"記運動，做了2", nil, false},
		{"記運動，就跑了兩", nil, false},
		{"第二個就可以了", nil, true},
		{"第二個就行", nil, true},
		{"只要第二個", nil, true},
		{"第二個，OK", nil, true},
		{"第二個，拜託", nil, true},
		{"當然是記運動", nil, true},
		{"我是說記運動", nil, true},
		{"第二個才是", nil, true},
		{"記運動❌", nil, false},
		{"記運動🚫", nil, false},
		{"記運動🙅", nil, false},
		{"記運動👎", nil, false},
		{"記運動？", nil, false},
		{"記運動❓", nil, false},
		{"記運動🛑", nil, false},
		{"兩個一起", nil, true},
		{"1跟2", nil, true},
		{"1跟5", nil, false},
		{"第二個，幫我記一下", nil, true},
		{"就第二個那一個", nil, true},
		{"兩個分開記", nil, true},
		{"記運動，11下", nil, false},
		{"記運動，不對", nil, false},
	} {
		if got := OnlyPicks("跑步 30分鐘", tt.answer, options, now, tt.picked); got != tt.want {
			t.Errorf("OnlyPicks(%q) = %v, want %v", tt.answer, got, tt.want)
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

func TestNegates(t *testing.T) {
	for answer, want := range map[string]bool{
		"記運動，不是40分鐘是30分鐘": true,
		"記運動，沒跑到40分鐘":     true,
		"記運動，40分鐘":        false,
		"記運動，沒錯，40分鐘":     false,
		"沒問題，記運動，40分鐘":    false,
		"不好意思，記運動，40分鐘":   false,
		"記運動，未滿40分鐘":      true,
		"記運動，差一點到40分鐘":    true,
		"記運動，差點40分鐘":      true,
		"記運動，別記40分鐘":      true,
		"記運動，勿記40分鐘":      true,
		"記運動，勿算那40分鐘":     true,
		"記運動40分鐘❌":        true,
		"記運動，40分鐘？":       true,
	} {
		if got := Negates(answer); got != want {
			t.Errorf("Negates(%q) = %v, want %v", answer, got, want)
		}
	}
}

// 叫我們不要記、或在反問的說法；餐點的補充不算.
func TestRefuses(t *testing.T) {
	for answer, want := range map[string]bool{
		"記第一個❌": true, "記第一個？": true, "記第一個❓": true, "記第一個，別記": true, "記第一個，先別幫我記": true,
		"記第一個，勿記": true, "記第一個，不要記錄": true, "記第一個，不用記了": true, "記第一個，先不記": true,
		"記第一個，取消": true, "取消40分鐘": true, "記第一個，不要": true, "先不要了，謝謝": true, "不用": true,
		"記第一個，不加辣": false, "記第一個，不要香菜": false, "兩個分別記": false, "沒問題，記第一個": false, "沒錯": false, "第一個": false,
	} {
		if got := Refuses(answer); got != want {
			t.Errorf("Refuses(%q) = %v, want %v", answer, got, want)
		}
	}
}

// 原句裡哪些數字算數值：日期與「第幾」不算.
func TestHasValue(t *testing.T) {
	for text, want := range map[string]bool{
		"游泳 8趟": true, "跑步半個鐘頭": true, "跑步 5分": true, "跑步 點5公里": true,
		"12/8 我去跑步": false, "3天前跑步": false, "第2次去跑步": false, "我剛剛去跑步了": false,
	} {
		if got := HasValue(text); got != want {
			t.Errorf("HasValue(%q) = %v, want %v", text, got, want)
		}
	}
}

// [F1226-40] 原句沒有運動量時，只補了量、日子、時段與運動名稱才算沒講別的.
func TestOnlyAddsAmount(t *testing.T) {
	now := time.Date(2026, 12, 24, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	options := []string{"記成一餐", "記成運動"}
	for want, answers := range map[bool][]string{
		true: {
			"40分鐘", "大概40分鐘左右", "快40分鐘", "有40分鐘", "跑了5k", "跑步5公里 30分鐘", "跑步機 30分鐘", "一個半小時", "半小時",
			"記運動，40分鐘", "第二個 40分鐘", "昨天跑的 40分鐘", "早上跑了40分鐘", "我自己跑30分鐘", "30min", "深蹲 3組10下", "臥推 60公斤 每組5下 3組",
		},
		false: {"是我表哥跑的，30分鐘", "學長 30分鐘", "30分鐘，心跳150", "在公園跑30分鐘", "30分鐘？", "明天跑30分鐘", "表哥做的臥推60公斤5下3組"},
	} {
		for _, answer := range answers {
			if got := OnlyAddsAmount(answer, options, now); got != want {
				t.Errorf("OnlyAddsAmount(%q) = %v, want %v", answer, got, want)
			}
		}
	}
}
