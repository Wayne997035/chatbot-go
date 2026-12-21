package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/profile"
	"testing"
)

// 回覆字照 user 定案原文逐字寫在測試裡，不引用產品常數取預期值（決策 42151119、1ea7564e）.
const (
	g1NotYoursReply = "這句的數字看起來是別人的，沒有更新你的資料；要更新請直接傳，例如「體重 65」"
	g1UnclearReply  = "我看不出要更新成多少，請直接傳，例如「體重 65」"
)

// TestClearProfileTapThirdPersonVeto [F1214-01][F1214-02][F1214-13] 反問卡按「更新身體資料」、模型沒給數值（args nil，走 ClearProfile）時，
// 別人的數值與沒被採用的性別不寫進傳訊者的資料。預期值來自需求（規格第 22-28 行、開工單驗收 4），不是看產品輸出寫的.
func TestClearProfileTapThirdPersonVeto(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       profile.Profile
		wantReply  string // 空 = 不檢查回覆
	}{
		{"friend_weight_left", "朋友體重65 午餐吃了牛肉麵", profile.Profile{}, g1NotYoursReply},
		{"friend_weight_right", "體重80公斤是我朋友 午餐吃了牛肉麵", profile.Profile{}, g1NotYoursReply},
		// [F1214-13] 原文寫法與模型/規則抽出的數字記號不同（中文數字、65.0）也要對得到.
		{"friend_weight_cjk_numeral", "朋友體重六十五 午餐吃了牛肉麵", profile.Profile{}, g1NotYoursReply},
		{"friend_weight_decimal_zero", "朋友體重65.0 午餐吃了牛肉麵", profile.Profile{}, g1NotYoursReply},
		// 兩個人的體重：看不清楚，不是第三人否決.
		{"two_weights_unclear", "我弟體重 50 我體重 65 午餐吃了牛肉麵", profile.Profile{}, g1UnclearReply},
		// 只有性別被否決、體重留下（規格第 86 行）.
		{"husband_sex_self_weight", "我老公性別男 我體重 50", profile.Profile{WeightKG: 50}, ""},
		// 對照：自述照寫（否決過寬時這列紅）.
		{"control_self_weight", "我體重65 午餐吃了牛肉麵", profile.Profile{WeightKG: 65}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAiT3eFix(t, aiT3eLow(intent.LogMeal, intent.UpdateProfile))
			aiT3eSetCard(t, f.h, tc.text, nil, intent.LogMeal, intent.UpdateProfile)
			f.tapButton("更新身體資料")
			if got := fur8Body(f.legacyGoldenFixture); got != tc.want {
				t.Errorf("profile = %+v, want %+v", got, tc.want)
			}
			if len(f.qa.asked) != 0 {
				t.Errorf("qa asked %d times, want 0", len(f.qa.asked))
			}
			if tc.wantReply != "" {
				if reply, _ := lastMessage(t, f.api)["text"].(string); reply != tc.wantReply {
					t.Errorf("reply = %q, want %q", reply, tc.wantReply)
				}
			}
		})
	}
}

// TestLegacyQuestionMarkNoWrite [F1214-06] 決策 6029f3bd ③：AI 關閉的退路，問號（含 ❓ ❔ ﹖）擋身體資料寫入；沒有問號照寫.
// 夾具沿用 TestLegacyThirdPersonVeto 的寫法（fur5Fixture 空答案 = AI 關閉）.
func TestLegacyQuestionMarkNoWrite(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       profile.Profile
	}{
		{"red_question", "體重65❓", profile.Profile{}},
		{"white_question", "體重65❔", profile.Profile{}},
		{"small_question", "體重65﹖", profile.Profile{}},
		{"ascii_question", "體重65?", profile.Profile{}},
		{"control_plain", "體重65", profile.Profile{WeightKG: 65}},
		{"control_thumbs_up", "體重65👍", profile.Profile{WeightKG: 65}},
		// [F1214-41] 決策 068a7f48：‽ ¿ ؟ 也是問號相容字形.
		{"interrobang_question", "體重65‽", profile.Profile{}},
		{"inverted_question", "體重65¿", profile.Profile{}},
		{"arabic_question", "體重65؟", profile.Profile{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fur5Fixture(t, "")
			f.send(t, tc.text)
			if got := fur8Body(f); got != tc.want {
				t.Errorf("AI off %q: profile = %+v, want %+v", tc.text, got, tc.want)
			}
		})
	}
}

// TestLegacyThirdPersonNumericMatch [F1214-13] AI 關閉的退路：原文寫「六十五」「65.0」也被第三人否決（數值比對 + 正規化後原文再判一次）.
func TestLegacyThirdPersonNumericMatch(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       profile.Profile
	}{
		{"friend_cjk_numeral", "朋友體重六十五", profile.Profile{}},
		{"friend_decimal_zero", "朋友體重65.0", profile.Profile{}},
		{"control_self_cjk_numeral", "我體重六十五", profile.Profile{WeightKG: 65}},
		{"control_self_decimal_zero", "我體重65.0", profile.Profile{WeightKG: 65}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fur5Fixture(t, "")
			f.send(t, tc.text)
			if got := fur8Body(f); got != tc.want {
				t.Errorf("AI off %q: profile = %+v, want %+v", tc.text, got, tc.want)
			}
		})
	}
}

// TestAIPathRightSideVeto [F1214-07][F1214-12][F1214-14] AI 開、模型高信心 update_profile 帶數值：
// 右側有第三人詞且數字左邊同一子句沒有自述的我 → 0 寫入、回固定句、問答 0 次（決策 1ea7564e）；數字左邊有「我」或逗號隔開 → 照寫（決策 9e21065f）.
// 已知代價（決策 1ea7564e）：「體重65公斤 我媽說太重」「體重65 他說我該減肥」會被擋，要再傳一次.
func TestAIPathRightSideVeto(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		args       map[string]string
		want       profile.Profile
	}{
		{"friend_right_is_friend", "體重80公斤是我朋友", map[string]string{"weight_kg": "80"}, profile.Profile{}},
		{"friend_right_says_i_am_fat", "體重80公斤 我朋友說我胖", map[string]string{"weight_kg": "80"}, profile.Profile{}},
		{"known_cost_mom_says_heavy", "體重65公斤 我媽說太重", map[string]string{"weight_kg": "65"}, profile.Profile{}},
		{"known_cost_he_says_diet", "體重65 他說我該減肥", map[string]string{"weight_kg": "65"}, profile.Profile{}},
		{"row41_bf_age_right", "體重 70 我男友 30歲", map[string]string{"weight_kg": "70"}, profile.Profile{}},
		// 對照：逗號是子句界線、左邊有自述的我 → 照寫.
		{"comma_clause_break", "體重 65，朋友說太重", map[string]string{"weight_kg": "65"}, profile.Profile{WeightKG: 65}},
		{"self_then_friend_number", "我體重80公斤 朋友75", map[string]string{"weight_kg": "80"}, profile.Profile{WeightKG: 80}},
		{"self_age_then_girlfriend_age", "我30歲 男朋友28歲", map[string]string{"age": "30"}, profile.Profile{Age: 30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, tc.args))
			f.send(t, tc.text)
			got := aiT3cProfile(f)
			if got.WeightKG != tc.want.WeightKG || got.HeightCM != tc.want.HeightCM || got.Age != tc.want.Age || got.Sex != tc.want.Sex {
				t.Errorf("profile = %+v, want %+v", got, tc.want)
			}
			if f.qa.count() != 0 {
				t.Errorf("qa calls = %d, want 0", f.qa.count())
			}
			if tc.want == (profile.Profile{}) {
				if reply, _ := lastMessage(t, f.api)["text"].(string); reply != g1NotYoursReply {
					t.Errorf("reply = %q, want %q", reply, g1NotYoursReply)
				}
			}
		})
	}
}

// TestLegacyRightSideSelfExemption [F1214-14] AI 關閉的退路與 AI 路徑共用同一個右側否決：自述的我豁免、第三人在右邊的 0 寫入.
// 「我30歲 男朋友28歲」ParseProfile 回 false（Lead 在 a9dd7b9 實測），AI 關閉不寫年齡，不在本表.
func TestLegacyRightSideSelfExemption(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       profile.Profile
	}{
		{"self_then_friend_number", "我體重80公斤 朋友75", profile.Profile{WeightKG: 80}},
		{"comma_clause_break", "體重 65，朋友說太重", profile.Profile{WeightKG: 65}},
		{"friend_right_is_friend", "體重80公斤是我朋友", profile.Profile{}},
		{"friend_right_says_i_am_fat", "體重80公斤 我朋友說我胖", profile.Profile{}},
		{"mom_says_heavy", "體重65公斤 我媽說太重", profile.Profile{}},
		{"he_says_diet", "體重65 他說我該減肥", profile.Profile{}},
		{"bf_age_right", "體重 70 我男友 30歲", profile.Profile{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fur5Fixture(t, "")
			f.send(t, tc.text)
			if got := fur8Body(f); got != tc.want {
				t.Errorf("AI off %q: profile = %+v, want %+v", tc.text, got, tc.want)
			}
		})
	}
}
