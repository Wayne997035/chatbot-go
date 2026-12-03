package fitness

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"testing"
)

// pinSig 在編譯期要求 f 的型別恰為 T；顯式型別參數讓簽名被釘住（簽名一變就編譯失敗）.
func pinSig[T any](T) {}

// [F1203-14] 釘住 fitness 重訓 API 的簽名、欄位與常數；不斷言任何 stub 的回傳行為（兩組一實作就會轉紅）.
func TestStrengthContractSignatures(t *testing.T) {
	pinSig[func(string) bool](LooksLikeStrength)
	pinSig[func(string) bool](NeedsStrengthAI)
	pinSig[func(string) bool](HasStrengthLexicon)
	pinSig[func(string) (SetCount, bool)](CountSetsRule)
	pinSig[func([]workout.Exercise) (StrengthEstimate, bool)](EstimateFromExercises)
	pinSig[func(SetCount) (StrengthEstimate, bool)](EstimateFromCount)
	pinSig[func(float64, float64) float64](StrengthCalories)
	pinSig[func(Completer) *StrengthParser](NewStrengthParser)
	pinSig[func(*StrengthParser, context.Context, string) (StrengthResult, bool)]((*StrengthParser).Parse)
	pinSig[func(StrengthReply) string](FormatStrengthReply)
	pinSig[func(*workout.Workout) string](DescribeWithDetails)
	pinSig[Completer]((*ai.Router)(nil))
	pinSig[float64](MinutesPerSet)

	_ = SetCount{Sets: 1, Seconds: 1.5}
	_ = StrengthEstimate{Sets: 1, Seconds: 1.5, DurationMin: 1.5}
	_ = StrengthResult{
		Kind: StrengthKindStrength, Exercises: []workout.Exercise{{Name: "深蹲"}},
		TotalMinutes: 1.5, Comment: "c", Provider: "p",
	}
	_ = StrengthReply{
		Workout: &workout.Workout{}, WeightKG: 60, TodayBurned: 1,
		Estimate: &StrengthEstimate{}, Fallback: true, Comment: "c",
	}

	if got := NewStrengthParser(nil); got != nil {
		t.Errorf("NewStrengthParser(nil) = %v, want nil", got)
	}
	if res, ok := (*StrengthParser)(nil).Parse(context.Background(), "x"); ok {
		t.Errorf("nil receiver Parse ok = true (%+v), want false", res)
	}
	for name, c := range map[string][2]string{
		"strength": {StrengthKindStrength, "strength"},
		"other":    {StrengthKindOther, "other"},
		"none":     {StrengthKindNone, "none"},
	} {
		if c[0] != c[1] {
			t.Errorf("kind %s = %q, want %q", name, c[0], c[1])
		}
	}
}
