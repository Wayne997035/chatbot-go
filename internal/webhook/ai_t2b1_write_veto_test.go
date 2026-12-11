package webhook

import (
	"slices"
	"testing"
)

// [F1204-20] 窄字集（決策 bff7edca-1）：七個字一字不差，且只對原文逐字比對。預期值用測試內字面表，不迭代產品變數.

// [F1204-20] 窄字集七字一字不差、句中任何位置命中.
func TestHasWriteVetoWord(t *testing.T) {
	want := []string{"？", "?", "嗎", "多少", "是不是", "為何", "怎麼"}

	t.Run("narrow", func(t *testing.T) {
		for _, w := range want {
			t.Run(w, func(t *testing.T) {
				if !hasWriteVetoWord("午餐吃了牛肉麵 " + w) {
					t.Errorf("hasWriteVetoWord must be true for the narrow word %q", w)
				}
			})
		}
	})

	t.Run("spec_example", func(t *testing.T) {
		if !hasWriteVetoWord("午餐吃了牛肉麵 是不是太油") {
			t.Error("the spec example must be vetoed")
		}
	})

	t.Run("outside_set", func(t *testing.T) {
		for _, text := range []string{"晚餐吃了便當 呢", "可以幫我記錄午餐", "哪一家的牛肉麵"} {
			if hasWriteVetoWord(text) {
				t.Errorf("%q has no narrow-set word; the AI is trusted for questions outside the set", text)
			}
		}
	})

	t.Run("set_exact", func(t *testing.T) {
		if len(writeVetoQuestionWords) != 7 || !slices.Equal(writeVetoQuestionWords, want) {
			t.Errorf("writeVetoQuestionWords = %q, want exactly %q", writeVetoQuestionWords, want)
		}
	})
}
