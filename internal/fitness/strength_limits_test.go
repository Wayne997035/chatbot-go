package fitness

import (
	"chatbot-go/internal/ai"
	"context"
	"testing"
)

// [F1204-25][F1204-26] 超限重訓句的偵測：第 1 層（AI 答了超限明細，StrengthResult.OutOfRange）與第 2 層（規則讀得到的字面，ExceedsStrengthLimits）.
// 本檔頂層 helper 一律以 overLimit 開頭，或重用 strength_ai_test.go 的 fakeCompleter、strengthAnswerJSON.

// overLimitSkipsAccept 不呼叫 Accept 的假 completer：模擬「completer 沒套用 Accept、直接把答案交回」.
type overLimitSkipsAccept struct{ answer string }

func (c overLimitSkipsAccept) Complete(_ context.Context, _ *ai.Request) ai.Result {
	return ai.Result{Text: c.answer, Provider: "fake"}
}

// overLimitSequence 比照 ai.Router 換模型：依序給答案、每個都過 Accept、第一個被收下就停.
type overLimitSequence struct{ answers []string }

func (c overLimitSequence) Complete(_ context.Context, req *ai.Request) ai.Result {
	for _, a := range c.answers {
		if req.Accept == nil || req.Accept(a) {
			return ai.Result{Text: a, Provider: "fake"}
		}
	}
	return ai.Result{}
}

func overLimitEx(name string, sets, reps, seconds int, weight float64) map[string]any {
	return map[string]any{"name": name, "sets": sets, "reps": reps, "seconds": seconds, "weight_kg": weight}
}

func overLimitMany(n int, ex map[string]any) []any {
	out := make([]any, 0, n)
	for range n {
		out = append(out, ex)
	}
	return out
}

func overLimitStrength(t *testing.T, exercises []any, totalMinutes float64) string {
	t.Helper()
	return strengthAnswerJSON(t, map[string]any{"kind": "strength", "exercises": exercises, "total_minutes": totalMinutes})
}

// [F1204-25] 超限 → OutOfRange；失敗不是超限；邊界合格；換模型行為不變.
func TestStrengthParserOutOfRange(t *testing.T) {
	squat := func(sets, reps int, weight float64) []any { return []any{overLimitEx("深蹲", sets, reps, 0, weight)} }
	cases := []struct {
		name      string
		answer    string
		wantOK    bool
		wantKind  string
		wantRange bool
	}{
		// 超限：結構合格、數值超出既有上限.
		{name: "sets_31", answer: overLimitStrength(t, squat(31, 10, 0), 0), wantRange: true},
		{name: "reps_501", answer: overLimitStrength(t, squat(3, 501, 0), 0), wantRange: true},
		{name: "seconds_3601", answer: overLimitStrength(t, []any{overLimitEx("棒式", 1, 0, 3601, 0)}, 0), wantRange: true},
		{name: "weight_501", answer: overLimitStrength(t, squat(3, 5, 501), 0), wantRange: true},
		{name: "exercises_21", answer: overLimitStrength(t, overLimitMany(21, overLimitEx("深蹲", 1, 5, 0, 0)), 0), wantRange: true},
		{name: "total_sets_104", answer: overLimitStrength(t, overLimitMany(4, overLimitEx("深蹲", 26, 10, 0, 0)), 0), wantRange: true},
		{name: "minutes_360", answer: overLimitStrength(t, overLimitMany(6, overLimitEx("棒式", 1, 0, 3600, 0)), 0), wantRange: true},
		{name: "total_minutes_301", answer: overLimitStrength(t, squat(3, 10, 0), 301), wantRange: true},
		// 失敗不是超限.
		{name: "not_json", answer: "我不知道"},
		{name: "unknown_kind", answer: strengthAnswerJSON(t, map[string]any{"kind": "yoga", "exercises": squat(31, 10, 0)})},
		{name: "empty_exercises", answer: overLimitStrength(t, []any{}, 0)},
		{name: "negative_sets", answer: overLimitStrength(t, squat(-1, 10, 0), 0)},
		{name: "fractional_sets", answer: strengthAnswerJSON(t, map[string]any{"kind": "strength", "exercises": []any{map[string]any{"name": "深蹲", "sets": 2.5}}})},
		{name: "negative_total_minutes", answer: overLimitStrength(t, squat(3, 10, 0), -1)},
		{name: "all_zero", answer: overLimitStrength(t, squat(0, 0, 0), 0)},
		{name: "negative_weight_with_over_sets", answer: overLimitStrength(t, squat(31, 10, -5), 0)},
		// 邊界合格（等於上限照收）.
		{name: "sets_30", answer: overLimitStrength(t, squat(30, 10, 0), 0), wantOK: true, wantKind: StrengthKindStrength},
		{name: "reps_500", answer: overLimitStrength(t, squat(3, 500, 0), 0), wantOK: true, wantKind: StrengthKindStrength},
		{name: "seconds_3600", answer: overLimitStrength(t, []any{overLimitEx("棒式", 1, 0, 3600, 0)}, 0), wantOK: true, wantKind: StrengthKindStrength},
		{name: "weight_500", answer: overLimitStrength(t, squat(3, 5, 500), 0), wantOK: true, wantKind: StrengthKindStrength},
		{name: "exercises_20", answer: overLimitStrength(t, overLimitMany(20, overLimitEx("深蹲", 1, 5, 0, 0)), 0), wantOK: true, wantKind: StrengthKindStrength},
		{name: "total_minutes_300", answer: overLimitStrength(t, squat(3, 10, 0), 300), wantOK: true, wantKind: StrengthKindStrength},
		{name: "kind_other", answer: strengthAnswerJSON(t, map[string]any{"kind": "other"}), wantKind: StrengthKindOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewStrengthParser(&fakeCompleter{answer: tc.answer, provider: "fake"})
			r, ok := p.Parse(context.Background(), "深蹲 3組")
			if ok != tc.wantOK || r.Kind != tc.wantKind || r.OutOfRange != tc.wantRange {
				t.Errorf("ok=%v kind=%q OutOfRange=%v, want ok=%v kind=%q OutOfRange=%v",
					ok, r.Kind, r.OutOfRange, tc.wantOK, tc.wantKind, tc.wantRange)
			}
		})
	}

	over := overLimitStrength(t, squat(31, 10, 0), 0)
	good := overLimitStrength(t, squat(3, 10, 0), 0)
	t.Run("skips_accept", func(t *testing.T) {
		r, ok := NewStrengthParser(overLimitSkipsAccept{answer: over}).Parse(context.Background(), "深蹲 3組")
		if ok || r.Kind != "" || !r.OutOfRange {
			t.Errorf("ok=%v kind=%q OutOfRange=%v, want false, empty, true", ok, r.Kind, r.OutOfRange)
		}
	})
	t.Run("failover_over_then_good", func(t *testing.T) {
		r, ok := NewStrengthParser(overLimitSequence{answers: []string{over, good}}).Parse(context.Background(), "深蹲 3組")
		if !ok || r.Kind != StrengthKindStrength || r.OutOfRange {
			t.Errorf("ok=%v kind=%q OutOfRange=%v, want true, strength, false", ok, r.Kind, r.OutOfRange)
		}
	})
	t.Run("failover_over_then_not_json", func(t *testing.T) {
		r, ok := NewStrengthParser(overLimitSequence{answers: []string{over, "我不知道"}}).Parse(context.Background(), "深蹲 3組")
		if ok || r.Kind != "" || !r.OutOfRange {
			t.Errorf("ok=%v kind=%q OutOfRange=%v, want false, empty, true", ok, r.Kind, r.OutOfRange)
		}
	})
}

// [F1204-26] 規則讀得到的字面超出同一組上限；helper 本身不看重訓訊號（那由 webhook 的 fallbackOK 決定）.
func TestExceedsStrengthLimits(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		// 超限.
		{"肩推舉 2小時", true},
		{"深蹲 31組", true},
		{"伏地挺身 1組 501下", true},
		{"棒式 3601秒", true},
		{"做了40組", true},
		{"深蹲 999組 每組10下", true},
		{"硬舉 1組5下 1000公斤", true},
		{"棒式 2小時", true},
		{"硬舉 600kg 1下", true},
		{"棒式 2組 每組2小時", true}, // [F1204-31] 決策 542908f9：P 條（原本是合法區的 false）
		// 合法.
		{"深蹲 硬舉 臥推 共2小時", false},
		{"棒式 1小時", false},
		{"深蹲 30組", false},
		{"棒式 1分30秒", false},
		{"棒式 45秒 共10分鐘", false},
		{"硬舉 140kg 1下", false},
		{"硬舉 1組5下 500公斤", false},
		{"伏地挺身 1組 500下", false},
		{"棒式 3600秒", false},
		{"棒式 45秒 共90分鐘", false},
		{"重訓 棒式 2小時", false},
		{"今天天氣很好", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			if got := ExceedsStrengthLimits(tc.text); got != tc.want {
				t.Errorf("ExceedsStrengthLimits(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1204-31] T3f 漏網的三種規則讀不到的超限（決策 542908f9）：每組時間（P1 / P2）、總時間（D）、器材詞單一計時組（T 放寬）.
// 每個 false 案例都是恰在上限或不該被擋的邊界，守「不誤擋合法句」.
func TestExceedsStrengthLimitsGaps(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"棒式 2組 每組90分鐘", true},      // P1
		{"棒式 6組 每組1小時", true},       // P2：6 × 60 = 360 > 300
		{"深蹲 3組 共400分鐘", true},      // D
		{"深蹲 3組 共5小時1分", true},      // D：301 分鐘
		{"重訓 深蹲 3組 共400分鐘", true},   // D：活動為重訓
		{"深蹲 硬舉 臥推 共6小時", true},     // D：360 分鐘
		{"單槓懸吊 2小時", true},          // T 放寬：器材詞
		{"壺鈴擺盪 2小時", true},          // T 放寬：器材詞
		{"棒式 2組 每組60分鐘", false},     // P1 邊界：3600 秒
		{"棒式 5組 每組1小時", false},      // P2 邊界：300 分鐘
		{"深蹲 3組10下 每組休息2分鐘", false}, // 休息不是每組時間
		{"深蹲 3組 共300分鐘", false},     // D 邊界
		{"跑步 400分鐘 深蹲 3組", false},   // D 活動限制：時間屬於跑步
		{"單槓懸吊 1小時", false},         // T 邊界
		{"重訓 啞鈴 2小時", false},        // 有活動名
		{"散步 2小時", false},
		{"啞鈴 30分鐘", false},
		{"做了三組瑜珈 每組十分鐘", false}, // 語料 C57：P2 = 30 分鐘
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			if got := ExceedsStrengthLimits(tc.text); got != tc.want {
				t.Errorf("ExceedsStrengthLimits(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1204-33] 緊接在生活動詞後面的時段不算重訓總時間 / 單一計時（決策 fb64133e、13cf6886）；運動時間照擋.
func TestExceedsStrengthLimitsLifeTime(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		// 生活時段不算（D 條與 T 條）.
		{"深蹲 3組 睡了8小時", false},
		{"臥推 3組 上班9小時", false},
		{"深蹲 3組 睡覺8小時", false},
		{"深蹲 3組 睡了八小時", false},   // 中文數字
		{"深蹲 3組 睡了８小時", false},   // 全形數字
		{"深蹲 3組 睡了七個半小時", false}, // 半小時樣式，450 分鐘
		{"深蹲 3組 開車6小時", false},
		{"深蹲 3組 通勤400分鐘", false}, // 分鐘樣式
		{"深蹲 3組 工作10小時", false},
		{"深蹲 3組 坐了7小時", false},
		{"深蹲 3組 讀書6小時", false},
		{"深蹲 3組 每組2分鐘 睡了8小時", false}, // 與每組時間並存
		{"深蹲 睡了8小時", false},          // T 條
		{"啞鈴 上班9小時", false},          // T 條器材詞
		{"深蹲 60公斤 睡了8小時", false},     // T 條
		{"深蹲 20次 睡了8小時", false},      // T 條，紀錄訊號仍為真
		// 正對照：運動時間照擋.
		{"深蹲 3組 共400分鐘", true},
		{"深蹲 3組 400分鐘", true},
		{"深蹲 3組 總共400分鐘", true},
		{"深蹲 3組 花了400分鐘", true},
		{"深蹲 3組 共四百分鐘", true},
		{"深蹲 3組 共400分鐘 睡了8小時", true}, // 運動總時間照擋
		{"睡了1小時 深蹲 3組 共400分鐘", true}, // 副作用：拿掉生活時段後改讀 400 分鐘（裁決 h#1）
		{"上班前 深蹲 3組 共400分鐘", true},   // 動詞後不是時段
		{"深蹲 仰臥起坐 400分鐘", true},      // 運動詞的「坐」前面緊接仰臥起
		{"深蹲 3組 坐7小時", true},         // 單字坐不收：沒有了 / 著的「坐」照舊當運動時間
		{"深蹲 3組 仰臥起坐了400分鐘", true},   // 運動詞加「了」，守衛不讓「坐了」吃掉運動時間
		{"棒式 2組 每組2小時", true},        // P 條
		{"單槓懸吊 2小時", true},           // T 條
		{"練啞鈴 2小時", true},            // T 條（g#1）
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			if got := ExceedsStrengthLimits(tc.text); got != tc.want {
				t.Errorf("ExceedsStrengthLimits(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// [F1204-33] Lead 走查 23 句：除「深蹲 3組 睡了8小時」外與 Lead 探針（3f0e280 實跑）相同；internal/fitness 在 3f0e280 到 e0f82d0 之間沒有改動.
func TestExceedsStrengthLimitsWalkthrough(t *testing.T) {
	cases := []struct {
		text string
		want bool
		why  string
	}{
		{"棒式 2組 每組2小時", true, "P1，決策 542908f9 ①"},
		{"深蹲 3組 共400分鐘", true, "D，決策 542908f9 ②"},
		{"單槓懸吊 2小時", true, "T 放寬，決策 542908f9 ④、g#1"},
		{"練啞鈴 2小時", true, "g#1 已接受的行為改變"},
		{"深蹲 600公斤", true, "重量 > 500，決策 506208d7"},
		{"棒式 1小時", false, "T 邊界 3600 秒"},
		{"深蹲 硬舉 臥推 共2小時", false, "120 分鐘；多動作不是單一計時組"},
		{"深蹲 60公斤", false, "重量合格"},
		{"散步 2小時", false, "有活動名"},
		{"跑步 400分鐘 深蹲 3組", false, "g#2：D 條遇非重訓活動名不套"},
		{"重訓 1小時", false, "活動為重訓，總時間 <= 300"},
		{"重訓 2小時", false, "活動為重訓，總時間 <= 300"},
		{"健身 3小時", false, "活動為重訓，總時間 <= 300"},
		{"去健身房 2小時", false, "活動為重訓，總時間 <= 300"},
		{"練胸 2小時", false, "活動為重訓，總時間 <= 300"},
		{"練背 1個半小時", false, "活動為重訓，總時間 <= 300"},
		{"深蹲 3組 睡了8小時", false, "本單，決策 fb64133e"},
		{"今天練腿 深蹲 5組 花了一個半小時", false, "90 分鐘"},
		{"臥推 50公斤 5下", false, "合格"},
		{"硬舉 140kg 1下", false, "合格"},
		{"啞鈴 每邊20公斤 10下 3組", false, "合格"},
		{"棒式 3組 每組1分鐘", false, "合格"},
		{"跑步30分鐘", false, "合格"},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			if got := ExceedsStrengthLimits(tc.text); got != tc.want {
				t.Errorf("ExceedsStrengthLimits(%q) = %v, want %v (%s)", tc.text, got, tc.want, tc.why)
			}
		})
	}
}
