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
