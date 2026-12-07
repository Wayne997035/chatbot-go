package fitness

import "testing"

// [F1203-01] 動作詞表命中與誤傷反例.
func TestLooksLikeStrengthLexicon(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"啞鈴肩推加組數", "啞鈴肩推 3組10下", true},
		{"伏地挺身", "伏地挺身 20下", true},
		{"英文混寫大小寫", "Deadlift 5x5 squat", true},
		{"全形數字句型", "做了３組", true},
		{"走馬瀨不是重訓", "走馬瀨", false},
		{"天氣句", "今天天氣好熱", false},
		{"飛鳥是鳥", "我想看飛鳥", false},
		{"下拉選單", "下拉選單", false},
		{"空字串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LooksLikeStrength(tc.text); got != tc.want {
				t.Errorf("LooksLikeStrength(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1203-01] 「N組」「N下」句型與它的排除.
func TestLooksLikeStrengthCountPattern(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"阿拉伯數字組", "做了3組", true},
		{"中文數字組", "兩組", true},
		{"一組加下", "一組10下", true},
		{"下後面是空白", "10下 休息", true},
		{"下後面接句尾", "做了20下", true},
		{"星期三下午", "星期三下午", false},
		{"等一下", "等一下", false},
		{"看一下菜單", "看一下菜單", false},
		{"只有一下", "1下", false},
		{"十下", "十下", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LooksLikeStrength(tc.text); got != tc.want {
				t.Errorf("LooksLikeStrength(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1203-01] 只看動作詞，不看句型.
func TestHasStrengthLexicon(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"深蹲加組數", "深蹲 3組", true},
		{"器材詞", "啞鈴", true},
		{"棒式加秒數", "棒式 30秒", true},
		{"英文含空白的詞", "Bench Press 5x5", true},
		{"只有句型買沙發", "我買了兩組沙發", false},
		{"只有句型做了3組", "做了3組", false},
		{"只有句型10下休息", "10下 休息", false},
		{"空字串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasStrengthLexicon(tc.text); got != tc.want {
				t.Errorf("HasStrengthLexicon(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1203-01] 交給 AI 的條件：句型 且（動作詞 或 活動為重訓/划船）.
func TestNeedsStrengthAI(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"重訓加動作詞加組數", "重訓1小時 深蹲5組 臥推4組", true},
		{"划船加組數", "划船 兩組10下 休息2分鐘", true},
		{"樣本原句", "五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式 30秒撐住", true},
		{"划船機沒有句型", "划船機 20 分鐘", false},
		{"跑步組數沒有動作詞", "跑了三組 每組400公尺", false},
		{"買沙發", "我買了兩組沙發", false},
		{"動作詞沒有句型", "深蹲", false},
		{"空字串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NeedsStrengthAI(tc.text); got != tc.want {
				t.Errorf("NeedsStrengthAI(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1203-38] TestHasRecordSignal 規格 A24：有「數字＋單位」才算紀錄訊號；沒有數字的運動句、「1下」「兩個啞鈴」「五公斤」「3點」都不算.
func TestHasRecordSignal(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"minutes", "30分鐘", true},
		{"hours", "1小時", true},
		{"half hour", "半小時", true},
		{"km", "5公里", true},
		{"sets", "2組", true},
		{"reps", "10下", true},
		{"seconds", "30秒", true},
		{"times in chinese numerals", "三次", true},
		{"calories", "200大卡", true},
		{"chinese minutes", "跑了三十分鐘", true},
		{"one rep is not a signal", "1下", false},
		{"[F1203-51] one rep with action word and weight is a signal", "硬舉 140kg 1下", true},
		{"[F1203-51] one rep with equipment only is not a signal", "啞鈴 20公斤 1下", false},
		{"afternoon is not reps", "3下午", false},
		{"two dumbbells has no unit", "兩個啞鈴", false},
		{"weight only", "五公斤", false},
		{"o'clock", "3點", false},
		{"sport word only", "運動", false},
		{"user chat sentence", "看來運動不夠多", false},
		{"lexicon without number", "今天練了深蹲", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasRecordSignal(tc.text); got != tc.want {
				t.Errorf("HasRecordSignal(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1203-51] 「1下」只在動作詞加重量時算數；其餘（等一下、看一下、只有器材、沒重量）照舊不算.
func TestOneRepGate(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"硬舉 140kg 1下", "硬舉 140kg 1下", true},
		{"深蹲 60公斤 1下", "深蹲 60公斤 1下", true},
		{"大寫 KG", "臥推 50KG 1下", true},
		{"數字與單位間有空白", "深蹲 80 公斤 1 下", true},
		{"全形數字", "深蹲 ６０公斤 １下", true},
		{"只有 1下", "1下", false},
		{"等一下", "等一下", false},
		{"做一下深蹲 60公斤", "做一下深蹲 60公斤", false},
		{"一下寫成中文", "硬舉 140kg 一下", false},
		{"只有器材 啞鈴 20公斤 1下", "啞鈴 20公斤 1下", false},
		{"看一下菜單", "看一下菜單", false},
		{"沒有重量", "深蹲 1下", false},
		{"沒有 1下", "深蹲 60公斤", false},
		{"1下午", "硬舉 140kg 1下午", false},
		{"11下不是 1下", "硬舉 140kg 11下", false},
		{"空字串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasOneRepWithWeight(tc.text); got != tc.want {
				t.Errorf("hasOneRepWithWeight(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
	// 三個對外閘門跟著放寬（只放寬 true 列）
	for _, text := range []string{"硬舉 140kg 1下", "深蹲 60公斤 1下"} {
		if !LooksLikeStrength(text) {
			t.Errorf("LooksLikeStrength(%q) = false, want true", text)
		}
		if !NeedsStrengthAI(text) {
			t.Errorf("NeedsStrengthAI(%q) = false, want true", text)
		}
		if !HasRecordSignal(text) {
			t.Errorf("HasRecordSignal(%q) = false, want true", text)
		}
	}
	for _, text := range []string{"啞鈴 20公斤 1下", "做一下深蹲 60公斤", "1下"} {
		if NeedsStrengthAI(text) {
			t.Errorf("NeedsStrengthAI(%q) = true, want false", text)
		}
		if HasRecordSignal(text) {
			t.Errorf("HasRecordSignal(%q) = true, want false", text)
		}
	}
}

// [F1203-51] 動作詞加重量但完全沒有可數的東西 → 該回問組數.
func TestNeedsSetsAnswer(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"我今天深蹲60公斤", "我今天深蹲60公斤", true},
		{"健身房蹲了 100kg", "我健身房練深蹲 蹲了 100kg", true},
		{"做一下深蹲 60公斤", "做一下深蹲 60公斤", true},
		{"硬舉 140kg 1下 已可數", "硬舉 140kg 1下", false},
		{"深蹲 60公斤 5下 有次數", "深蹲 60公斤 5下", false},
		{"深蹲 60公斤 3組 有組數", "深蹲 60公斤 3組", false},
		{"只有器材 我買了 20公斤啞鈴", "我買了 20公斤啞鈴", false},
		{"跑步 30分鐘", "跑步 30分鐘", false},
		{"沒有重量 今天練了深蹲", "今天練了深蹲", false},
		{"空字串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NeedsSetsAnswer(tc.text); got != tc.want {
				t.Errorf("NeedsSetsAnswer(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1203-51] 只有次數（N 至少 2）沒有組數：該回問組數，不猜一組.
func TestRepsOnlyNeedsSets(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"槓鈴 20公斤 空槓 10下", "槓鈴 20公斤 空槓 10下", true},
		{"深蹲 60公斤 5下", "深蹲 60公斤 5下", true},
		{"沒有重量 深蹲 10下", "深蹲 10下", false},
		{"有組數 深蹲 60公斤 3組10下", "深蹲 60公斤 3組10下", false},
		{"只有 1下 硬舉 140kg 1下", "硬舉 140kg 1下", false},
		{"計時 棒式 20公斤 30秒", "棒式 20公斤 30秒", false},
		{"重量與次數都沒有動作詞或器材", "我 60公斤 10下", false},
		{"空字串", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RepsOnlyNeedsSets(tc.text); got != tc.want {
				t.Errorf("RepsOnlyNeedsSets(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1204-33] 紀錄訊號、回問組數、只有次數：生活時段不算時間（決策 13cf6886、裁決 h#5）；真的運動時間照舊算.
func TestHasRecordSignalLifeTime(t *testing.T) {
	signal := []struct {
		text string
		want bool
	}{
		{"深蹲 睡了8小時", false},
		{"啞鈴 上班9小時", false},
		{"深蹲 60公斤 睡了8小時", false},
		{"深蹲 睡了七個半小時", false},   // 半小時樣式
		{"深蹲 2小時", true},        // 真的運動時間
		{"睡了8小時 深蹲 30分鐘", true}, // 拿掉生活時段後仍有時間
		{"上班前 深蹲 30分鐘", true},   // 動詞後不是時段
		{"深蹲 3組 睡了8小時", true},   // 組
		{"深蹲 20次 睡了8小時", true},  // 次
	}
	for _, tc := range signal {
		t.Run(tc.text, func(t *testing.T) {
			if got := HasRecordSignal(tc.text); got != tc.want {
				t.Errorf("HasRecordSignal(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}

	needsSets := []struct {
		text string
		want bool
	}{
		{"深蹲 60公斤 睡了8小時", true},
		{"深蹲 60公斤 30分鐘", false}, // 真的時間照舊是紀錄訊號
		{"深蹲 60公斤", true},       // 現況
	}
	for _, tc := range needsSets {
		t.Run("needs_sets/"+tc.text, func(t *testing.T) {
			if got := NeedsSetsAnswer(tc.text); got != tc.want {
				t.Errorf("NeedsSetsAnswer(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}

	repsOnly := []struct {
		text string
		want bool
	}{
		{"槓鈴 20公斤 10下 睡了8小時", true},
		{"槓鈴 20公斤 10下", true},       // 現況
		{"槓鈴 20公斤 10下 30分鐘", false}, // 真的時間照舊讓它不算只有次數
	}
	for _, tc := range repsOnly {
		t.Run("reps_only/"+tc.text, func(t *testing.T) {
			if got := RepsOnlyNeedsSets(tc.text); got != tc.want {
				t.Errorf("RepsOnlyNeedsSets(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}
