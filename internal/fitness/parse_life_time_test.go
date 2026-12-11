package fitness

import "testing"

// TestParseLifeTime [F1204-33] 緊接在生活動詞後面的時段不算運動時間；活動、距離、熱量照讀原句（決策 2acdaa11）.
// 預期值出處：決策 2acdaa11、fb64133e 與開工單的判準；本檔其餘頂層識別字一律以 parseLifeTime 開頭.
func TestParseLifeTime(t *testing.T) {
	cases := []struct {
		text     string
		activity string // 空 = 沒有活動名
		minutes  float64
		km       float64
	}{
		// 改變的列（基線讀到生活時段）.
		{"跑步30分鐘 睡了8小時", ActivityRunning, 30, 0},
		{"睡了8小時 跑步30分鐘", ActivityRunning, 30, 0},
		{"睡了8小時 重訓1小時", "重訓", 60, 0},
		{"重訓 睡了8小時", "重訓", 0, 0},
		{"跑步 睡了8小時", ActivityRunning, 0, 0},
		{"睡了七個半小時 散步30分鐘", ActivityWalking, 30, 0},
		{"深蹲 3組 睡了8小時", "", 0, 0},
		{"跑步改成 30 分鐘 睡了8小時", ActivityRunning, 30, 0},
		{"跑步5公里 睡了8小時", ActivityRunning, 0, 5},
		{"一起開會2小時", "", 0, 0}, // 「一起」以「起」結尾，但前面不是「仰臥起」，守衛不放過
		// 不變的列（正對照）.
		{"跑步 30分鐘", ActivityRunning, 30, 0},
		{"重訓1小時 睡了8小時", "重訓", 60, 0},
		{"仰臥起坐了30分鐘", "", 30, 0},
		{"上班前跑步30分鐘", ActivityRunning, 30, 0},
		{"深蹲 3組 共400分鐘", "", 400, 0},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			p := Parse(tc.text)
			name := ""
			if p.Activity != nil {
				name = p.Activity.Name
			}
			if name != tc.activity || p.DurationMin != tc.minutes || p.DistanceKM != tc.km {
				t.Errorf("Parse(%q) = activity %q, %v min, %v km; want %q, %v min, %v km",
					tc.text, name, p.DurationMin, p.DistanceKM, tc.activity, tc.minutes, tc.km)
			}
		})
	}

	// SplitMixedSport 的 mixed：拆出的運動句沒有真時間就不算可記的運動句.
	splitCases := []struct {
		text string
		want bool
	}{
		{"跑步 睡了8小時 體重70", false},
		{"跑步30分鐘 睡了8小時 體重70", true},
	}
	for _, tc := range splitCases {
		t.Run("split/"+tc.text, func(t *testing.T) {
			if _, _, mixed := SplitMixedSport(tc.text); mixed != tc.want {
				t.Errorf("SplitMixedSport(%q) mixed = %v, want %v", tc.text, mixed, tc.want)
			}
		})
	}
}
