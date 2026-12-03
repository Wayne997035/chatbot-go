package fitness

import "testing"

const strengthSampleText = "五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式 30秒撐住"

const strengthNoSideText = "五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船兩組 10下\n\n棒式 30秒撐住"

// [F1203-02] 樣本句：2+3 + 2×2 = 9 組、30 秒.
func TestCountSetsRuleSample(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		want    SetCount
		wantOK  bool
		comment string
	}{
		{"樣本原句", strengthSampleText, SetCount{Sets: 9, Seconds: 30}, true, "第 2 行左右手 ×2"},
		{"第二行沒有左右", strengthNoSideText, SetCount{Sets: 7, Seconds: 30}, true, "2+3+2"},
		{"左右各 2 組", "划船 左右各2組", SetCount{Sets: 4}, true, "×2"},
		{"沒有組數只有秒數", "棒式 30秒撐住", SetCount{}, false, "無組數"},
		{"小數秒數", "深蹲 3組 休息 1.5秒", SetCount{Sets: 3, Seconds: 1.5}, true, "小數秒"},
		{"空字串", "", SetCount{}, false, "空"},
		{"左右在上一個N組之前不乘", "左右各2組 3組", SetCount{Sets: 7}, true, "只乘緊接著的片段"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CountSetsRule(tc.text)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("CountSetsRule(%q) = %+v, %v; want %+v, %v (%s)", tc.text, got, ok, tc.want, tc.wantOK, tc.comment)
			}
		})
	}
}

// [F1203-02] 中文數字轉換與模稜兩可的寫法.
func TestCountSetsRuleChineseNumbers(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		want   int
		wantOK bool
	}{
		{"十組", "深蹲 十組", 10, true},
		{"兩組加三組", "兩組 三組", 5, true},
		{"全形數字", "深蹲 ５組", 5, true},
		{"一百五組不猜", "一百五組", 0, false},
		{"零組", "0組", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CountSetsRule(tc.text)
			if ok != tc.wantOK || got.Sets != tc.want {
				t.Errorf("CountSetsRule(%q) = %+v, %v; want sets %d, %v", tc.text, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// [F1203-17] maxCountedSets 邊界：1000 組算、1001 組不算（略過但不中止、不影響 prev）.
func TestCountSetsRuleMaxCountedSetsBoundary(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		want   int
		wantOK bool
	}{
		{"17a 1001組不算", "深蹲 1001組", 0, false},
		{"17b 1000組算", "深蹲 1000組", 1000, true},
		{"17c 1001組略過後面照算", "深蹲 1001組 臥推 3組", 3, true},
		{"17d 略過分支仍更新 prev 不翻倍", "左右 1001組 深蹲 3組", 3, true},
		{"999組算", "深蹲 999組", 999, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CountSetsRule(tc.text)
			if ok != tc.wantOK || got.Sets != tc.want {
				t.Errorf("CountSetsRule(%q) = %+v, %v; want sets %d, %v", tc.text, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// [F1203-17] 1000 組過了 CountSetsRule，但總量由 EstimateFromCount 擋（>100 組 → ok=false）.
func TestCountSetsRuleThousandSetsRejectedByEstimate(t *testing.T) {
	c, ok := CountSetsRule("深蹲 1000組")
	if !ok {
		t.Fatalf("CountSetsRule(1000組) ok=false, want true")
	}
	if _, ok := EstimateFromCount(c); ok {
		t.Errorf("EstimateFromCount(%+v) ok=true, want false (總組數上限)", c)
	}
}

// [F1203-32] 「N組」後接「N秒」（非次數、非休息）是計時組：秒數乘組數、不加組數；其餘位置的秒數維持現行語意.
func TestCountSetsRuleTimedGroup(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		want   SetCount
		wantOK bool
	}{
		{"A11 棒式 3組 每組30秒", "棒式 3組 每組30秒", SetCount{Sets: 0, Seconds: 90}, true},
		{"A12 計次組加計時組", "深蹲 3組 棒式 3組 每組30秒", SetCount{Sets: 3, Seconds: 90}, true},
		{"秒數在前緊鄰", "棒式 30秒 3組", SetCount{Sets: 0, Seconds: 90}, true},
		{"左右各計時組", "單腳站立 左右各3組 每組30秒", SetCount{Sets: 0, Seconds: 180}, true},
		{"反例 秒數後面接撐住不緊鄰", "棒式 30秒撐住 深蹲 3組 10下", SetCount{Sets: 3, Seconds: 30}, true},
		{"反例 秒數在前但中間隔字", "跑步 30秒 衝刺 3組", SetCount{Sets: 3, Seconds: 30}, true},
		{"反例 休息秒數", "深蹲 3組 休息 30秒 臥推 3組", SetCount{Sets: 6, Seconds: 30}, true},
		{"反例 片段含下是次數句型", "深蹲 3組 10下 30秒", SetCount{Sets: 3, Seconds: 30}, true},
		{"反例 秒數前緊鄰休息", "休息30秒 3組", SetCount{Sets: 3, Seconds: 30}, true},
		{"R1-02 別的動作的秒數不算進這個動作的組數", "深蹲 3組 棒式 30秒", SetCount{Sets: 3, Seconds: 30}, true},
		{"R1-02 緊鄰每組秒數是計時組、後面的休息秒數另計", "棒式 3組 每組30秒 休息60秒", SetCount{Sets: 0, Seconds: 150}, true},
		{"R2-02 逗號後每組秒數", "棒式 3組，每組30秒", SetCount{Sets: 0, Seconds: 90}, true},
		{"R2-02 半形逗號加空白", "棒式 3組, 30秒", SetCount{Sets: 0, Seconds: 90}, true},
		{"R2-02 各30秒", "棒式 3組 各30秒", SetCount{Sets: 0, Seconds: 90}, true},
		{"R2-02 x30秒", "棒式 3組x30秒", SetCount{Sets: 0, Seconds: 90}, true},
		{"R2-02 反例 逗號後休息秒數不是計時組", "深蹲 3組，休息 30秒", SetCount{Sets: 3, Seconds: 30}, true},
		{"R2-02 反例 逗號後別的動作秒數不乘組數", "深蹲 3組，跑步 30秒", SetCount{Sets: 3, Seconds: 30}, true},
		{"R1-02 組與秒數之間沒有空白", "棒式3組30秒", SetCount{Sets: 0, Seconds: 90}, true},
		{"反例 秒數在上一行不跨行認領", "棒式 30秒\n深蹲 3組", SetCount{Sets: 3, Seconds: 30}, true},
		{"只有秒數沒有組數", "棒式 30秒撐住", SetCount{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CountSetsRule(tc.text)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("CountSetsRule(%q) = %+v, %v; want %+v, %v", tc.text, got, ok, tc.want, tc.wantOK)
			}
		})
	}
	// 只有計時組（0 組、有秒數）可估算；0 組 0 秒仍拒.
	if e, ok := EstimateFromCount(SetCount{Sets: 0, Seconds: 90}); !ok || e.DurationMin != 1.5 {
		t.Errorf("EstimateFromCount({0,90}) = %+v, %v; want 1.5 分 ok", e, ok)
	}
	if _, ok := EstimateFromCount(SetCount{}); ok {
		t.Error("EstimateFromCount({0,0}) ok = true, want false")
	}
	c, ok := CountSetsRule("棒式 3組 每組30秒")
	if est, eok := EstimateFromCount(c); !ok || !eok || est.DurationMin != 1.5 {
		t.Errorf("棒式 3組 每組30秒 estimate = %+v, %v, %v; want 1.5 分", est, ok, eok)
	}
}

// [F1203-52] 沒有「N組」時只有「動作詞加重量加 1下」記一組；只有次數（N 至少 2）仍不猜組數.
func TestCountSetsRuleOneRepOnly(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		want   SetCount
		wantOK bool
	}{
		{"硬舉 140kg 1下 記一組", "硬舉 140kg 1下", SetCount{Sets: 1}, true},
		{"深蹲 60公斤 1下 記一組", "深蹲 60公斤 1下", SetCount{Sets: 1}, true},
		{"槓鈴 20公斤 空槓 10下 不猜", "槓鈴 20公斤 空槓 10下", SetCount{}, false},
		{"深蹲 60公斤 5下 不猜", "深蹲 60公斤 5下", SetCount{}, false},
		{"沒有重量的 1下 不記", "深蹲 1下", SetCount{}, false},
		{"只有器材的 1下 不記", "啞鈴 20公斤 1下", SetCount{}, false},
		{"做一下深蹲 60公斤 不記", "做一下深蹲 60公斤", SetCount{}, false},
		{"有組數時以組數為準", "硬舉 140kg 3組 1下", SetCount{Sets: 3}, true},
		{"棒式 30秒撐住 仍 ok=false", "棒式 30秒撐住", SetCount{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CountSetsRule(tc.text)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("CountSetsRule(%q) = %+v, %v; want %+v, %v", tc.text, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
