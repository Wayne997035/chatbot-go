package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/profile"
	"context"
	"testing"
)

// [F1225-70] 問句前帶原句前 20 字，只在 AI 路徑.
func TestAskAbout(t *testing.T) {
	const q = "是哪一種？"
	ai := withAIStage(context.Background())
	for _, tc := range []struct {
		name string
		ctx  context.Context
		text string
		want string
	}{
		{"not_ai_path", context.Background(), "午餐吃了便當", "是哪一種？"},
		{"short", ai, "午餐吃了便當", "「午餐吃了便當」是哪一種？"},
		{"exactly_20", ai, "一二三四五六七八九十甲乙丙丁戊己庚辛壬癸", "「一二三四五六七八九十甲乙丙丁戊己庚辛壬癸」是哪一種？"},
		{"25_runes", ai, "一二三四五六七八九十甲乙丙丁戊己庚辛壬癸子丑寅卯辰", "「一二三四五六七八九十甲乙丙丁戊己庚辛壬癸…」是哪一種？"},
		{"newline_and_spaces", ai, " 深蹲\n60公斤 \t　空槓\r\n", "「深蹲 60公斤 空槓」是哪一種？"},
		{"blank", ai, " \n　", "是哪一種？"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := askAbout(tc.ctx, tc.text, q); got != tc.want {
				t.Errorf("askAbout(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

// [F1225-71] 追問餐點的問句帶原句；沒有狀態後端的出口也帶.
func TestMealClarifyQuotesTheSentence(t *testing.T) {
	const text = "午餐吃了便當"
	for _, tc := range []struct {
		name      string
		aiOff     bool
		noBackend bool
		want      string
	}{
		{name: "asks_with_state", want: "「午餐吃了便當」便當差很多，是哪一種？"},
		{name: "no_state_backend", noBackend: true, want: "「午餐吃了便當」便當差很多，是哪一種？\n請直接打完整的描述，例如「午餐吃了雞腿便當」"},
		{name: "ai_off", aiOff: true, want: "便當差很多，是哪一種？"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3bFixture(t, intent.LogMeal, false, "")
			if tc.aiOff {
				f = aiT3bOffFixture(t, "")
			}
			f.estimate.answer = bentoClarify
			if tc.noBackend {
				f.h.convManager = &conversation.Manager{}
			}
			if got := aiT3bLastText(aiT3bSend(t, f, text)); got != tc.want {
				t.Errorf("reply = %q, want %q", got, tc.want)
			}
		})
	}
}

// [F1225-72] 追問組數的問句帶原句；回答之後又問一次的那則不在 AI 路徑，不帶.
func TestStrengthSetsQuotesTheSentence(t *testing.T) {
	const plain = "做了幾組、每組幾下呢？例如「3組10下」「5組」；不記請回「不用了」"
	const quoted = "「深蹲 60公斤」" + plain
	for _, tc := range []struct {
		name  string
		aiOff bool
		turns []string
		want  []string
	}{
		{name: "ai_on", turns: []string{"深蹲 60公斤"}, want: []string{quoted}},
		{name: "ai_off", aiOff: true, turns: []string{"深蹲 60公斤"}, want: []string{plain}},
		{name: "asked_again_has_no_quote", turns: []string{"深蹲 60公斤", "60公斤"}, want: []string{quoted, plain}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3bFixture(t, intent.LogWorkout, false, "")
			if tc.aiOff {
				f = aiT3bOffFixture(t, "")
			}
			for i, text := range tc.turns {
				if got := aiT3bLastText(f.send(t, text)); got != tc.want[i] {
					t.Errorf("turn %d reply = %q, want %q", i, got, tc.want[i])
				}
			}
		})
	}
}

// [F1225-73] 按「更新身體資料」看得懂只有一個數字加單位的原句；別人的、目標與看不清的不寫.
func TestUpdateProfileTapReadsUnitOnly(t *testing.T) {
	const notYours = "這句的數字看起來是別人的，沒有更新你的資料；要更新請直接傳，例如「體重 65」"
	const unclear = "我看不出要更新成多少，請直接傳，例如「體重 65」"
	for _, tc := range []struct {
		text      string
		want      profile.Profile
		wantReply string
	}{
		{"我最近瘦到 65公斤", profile.Profile{WeightKG: 65}, ""},
		{"我弟瘦到 65公斤", profile.Profile{}, notYours},
		{"想瘦到 65公斤", profile.Profile{}, unclear},
		{"我瘦到 65公斤 身高 170公分", profile.Profile{}, unclear},
	} {
		t.Run(tc.text, func(t *testing.T) {
			f := newAiT3eFix(t, aiT3eLow(intent.LogMeal, intent.UpdateProfile))
			aiT3eSetCard(t, f.h, tc.text, nil, intent.LogMeal, intent.UpdateProfile)
			f.tapButton("更新身體資料")
			if got := fur8Body(f.legacyGoldenFixture); got != tc.want {
				t.Errorf("profile = %+v, want %+v", got, tc.want)
			}
			if reply, _ := lastMessage(t, f.api)["text"].(string); tc.wantReply != "" && reply != tc.wantReply {
				t.Errorf("reply = %q, want %q", reply, tc.wantReply)
			}
			if len(f.qa.asked) != 0 || f.cls.count() != 0 {
				t.Errorf("qa=%d classifier=%d, want 0/0", len(f.qa.asked), f.cls.count())
			}
		})
	}
}
