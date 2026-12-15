package webhook

import (
	"chatbot-go/internal/storage/database/profile"
	"strings"
	"testing"
)

// [F1214-59] third_person_veto.go 的 11 個簡體第三人詞逐一有測試：AI 開、手寫 args，profile 不變且回「不是你的」.
func TestLegacyThirdPersonVetoSimplifiedAll(t *testing.T) {
	for _, word := range []string{
		"同学", "妈妈", "儿子", "女儿", "客户", "老板", "老师", "我妈", "老妈", "阿嬷", "爷爷",
	} {
		t.Run(word, func(t *testing.T) {
			f := fur5Fixture(t, aiT3cProfileAnswer(`{"weight_kg":60}`))
			turn := f.send(t, word+"体重60公斤")
			if got := fur8Body(f); got != (profile.Profile{}) {
				t.Errorf("AI on %q: profile = %+v, want unchanged", word, got)
			}
			if !strings.Contains(fur8AllText(&turn), profileNotYoursMessage) {
				t.Errorf("AI on %q: replies = %+v, want the not-yours message", word, turn.Replies)
			}
		})
	}
}
