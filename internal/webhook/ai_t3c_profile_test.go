package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/profile"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

// aiT3cClassifier 依固定 Decision 回答的假分類器（不經 Parse），記下被叫的次數.
type aiT3cClassifier struct {
	mu    sync.Mutex
	calls int
	res   intent.Decision
}

func (c *aiT3cClassifier) Classify(context.Context, string, intent.Hints) (intent.Decision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.res, nil
}

func (c *aiT3cClassifier) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func aiT3cDecision(name, confidence string, args map[string]string) intent.Decision {
	if args == nil {
		args = map[string]string{}
	}
	return intent.Decision{Intent: name, Confidence: confidence, Args: args}
}

// aiT3cDecisionRef 同 aiT3cDecision，回指標給夾具用（Decision 96 bytes，傳值會觸發 hugeParam）.
func aiT3cDecisionRef(name, confidence string, args map[string]string) *intent.Decision {
	d := aiT3cDecision(name, confidence, args)
	return &d
}

// aiT3cFixture 黃金檔夾具 + 固定回答的分類器.
func aiT3cFixture(t *testing.T, res *intent.Decision) (*legacyGoldenFixture, *aiT3cClassifier) {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	c := &aiT3cClassifier{res: *res}
	f.h.WithIntent(c)
	return f, c
}

// aiT3cMessage 路由層直呼用的訊息.
func aiT3cMessage(text string) *textMessage {
	return &textMessage{userID: fromUser["userId"], text: text, replyToken: "tok"}
}

// aiT3cProfile 傳訊者目前的身體資料（沒有就是零值）.
func aiT3cProfile(f *legacyGoldenFixture) profile.Profile {
	return f.profiles.Items[fromUser["userId"]]
}

// aiT3cRawReplies 夾具到目前為止所有 reply 的原始 JSON（比對「同一則回覆」用）.
func aiT3cRawReplies(t *testing.T, f *legacyGoldenFixture) []string {
	t.Helper()
	out := make([]string, 0, len(f.api.replies))
	for _, r := range f.api.replies {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal reply: %v", err)
		}
		out = append(out, string(raw))
	}
	return out
}

// [F1204-14] 語料 C15-19、C21-25、C40、C41：AI 判 update_profile high，身體資料逐欄等於 weight-profile-spec 的 Should 欄，問答 0 次；
// C26、C39、C20 的 AI 結果不是 high 的 update_profile，身體資料 0 寫入；args_only：只寫 AI 給的欄位.
func TestUpdateProfileRouteCorpus(t *testing.T) {
	writes := []struct {
		id, text string
		args     map[string]string
		want     profile.Profile
	}{
		{"C15", "體重 70", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}},
		{"C16", "體重70公斤", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}},
		{"C17", "我現在 65公斤", map[string]string{"weight_kg": "65"}, profile.Profile{WeightKG: 65}},
		{"C18", "我65公斤", map[string]string{"weight_kg": "65"}, profile.Profile{WeightKG: 65}},
		{"C19", "65kg", map[string]string{"weight_kg": "65"}, profile.Profile{WeightKG: 65}},
		{"C21", "身高 175", map[string]string{"height_cm": "175"}, profile.Profile{HeightCM: 175}},
		{"C22", "175公分", map[string]string{"height_cm": "175"}, profile.Profile{HeightCM: 175}},
		{"C23", "我30歲", map[string]string{"age": "30"}, profile.Profile{Age: 30}},
		{"C24", "我 30歲 男", map[string]string{"age": "30", "sex": "male"}, profile.Profile{Age: 30, Sex: profile.SexMale}},
		{"C25", "性別 女", map[string]string{"sex": "female"}, profile.Profile{Sex: profile.SexFemale}},
		{"C40", "我 65公斤 175公分", map[string]string{"weight_kg": "65", "height_cm": "175"}, profile.Profile{WeightKG: 65, HeightCM: 175}},
		// [F1214-07] 決策 1ea7564e：右側有「我男友」、左邊沒有自述的我 → 0 寫入、回固定句（原預期寫 70）.
		{"C41", "體重 70 我男友 30歲", map[string]string{"weight_kg": "70"}, profile.Profile{}},
		{"args_only", "我 65公斤 175公分", map[string]string{"weight_kg": "65"}, profile.Profile{WeightKG: 65}},
	}
	for _, tc := range writes {
		t.Run(tc.id, func(t *testing.T) {
			if isFixedCommand(tc.text) {
				t.Fatalf("%q is a fixed command and never reaches the classifier", tc.text)
			}
			f, c := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, tc.args))
			f.send(t, tc.text)

			got := aiT3cProfile(f)
			if got.WeightKG != tc.want.WeightKG || got.HeightCM != tc.want.HeightCM || got.Age != tc.want.Age || got.Sex != tc.want.Sex {
				t.Errorf("profile = %+v, want %+v", got, tc.want)
			}
			if c.count() != 1 || f.qa.count() != 0 {
				t.Errorf("classifier calls = %d (want 1), assistant calls = %d (want 0)", c.count(), f.qa.count())
			}
		})
	}

	noWrite := []struct {
		name, text string
		res        intent.Decision
	}{
		{"C26_bare_sex_none", "男", aiT3cDecision(intent.None, intent.ConfidenceHigh, nil)},
		{"C39_described_weight_chitchat", "我最近瘦到 65公斤", aiT3cDecision(intent.Chitchat, intent.ConfidenceHigh, nil)},
		{"C39_described_weight_low", "我最近瘦到 65公斤", aiT3cDecision(intent.UpdateProfile, intent.ConfidenceLow, map[string]string{"weight_kg": "65"})},
		{"C20_mixed_log_workout", "體重 70 公斤 今天臥推 50公斤 5下", aiT3cDecision(intent.LogWorkout, intent.ConfidenceHigh, nil)},
	}
	for _, tc := range noWrite {
		t.Run(tc.name, func(t *testing.T) {
			if isFixedCommand(tc.text) {
				t.Fatalf("%q is a fixed command and never reaches the classifier", tc.text)
			}
			f, c := aiT3cFixture(t, &tc.res)
			f.send(t, tc.text)

			if got := aiT3cProfile(f); got != (profile.Profile{}) {
				t.Errorf("profile must stay empty, got %+v", got)
			}
			if c.count() != 1 {
				t.Errorf("classifier calls = %d, want 1", c.count())
			}
		})
	}
}

// aiT3cParseFixture 真 Parse（intent.New 加回固定 JSON 的 completer）的夾具；answer 空 = 不接分類器（AI 停用）.
func aiT3cParseFixture(t *testing.T, answer string) *legacyGoldenFixture {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	if answer != "" {
		f.h.WithIntent(intent.New(&legacyGoldenCompleter{answer: answer}))
	}
	return f
}

func aiT3cProfileAnswer(args string) string {
	return `{"intent":"update_profile","confidence":"high","alt":"","also_ask":false,"args":` + args + `}`
}

// [F1204-14] 裁決 c-L3：數字不在原文或超範圍 → Parse 整筆作廢 → 退路（與 AI 停用同一句結果相同）；捏造的數字不寫入.
func TestUpdateProfileArgsVerified(t *testing.T) {
	uid := fromUser["userId"]
	t.Run("number_not_in_text", func(t *testing.T) {
		const text = "我 65公斤 175公分"
		f := aiT3cParseFixture(t, aiT3cProfileAnswer(`{"weight_kg":60}`))
		turn := f.send(t, text)
		off := aiT3cParseFixture(t, "")
		offTurn := off.send(t, text)

		if got := f.profiles.Items[uid].WeightKG; got == 60 {
			t.Errorf("fabricated weight 60 was written")
		}
		if len(turn.Replies) != 1 || len(offTurn.Replies) != 1 || turn.Replies[0][0].Text != offTurn.Replies[0][0].Text {
			t.Errorf("reply differs from the AI-off reply: %+v vs %+v", turn.Replies, offTurn.Replies)
		}
	})
	t.Run("out_of_range", func(t *testing.T) {
		const text = "我 400公斤"
		f := aiT3cParseFixture(t, aiT3cProfileAnswer(`{"weight_kg":400}`))
		turn := f.send(t, text)
		off := aiT3cParseFixture(t, "")
		offTurn := off.send(t, text)

		if got := f.profiles.Items[uid].WeightKG; got == 400 {
			t.Errorf("out-of-range weight 400 was written")
		}
		if len(turn.Replies) != 1 || len(offTurn.Replies) != 1 || turn.Replies[0][0].Text != offTurn.Replies[0][0].Text {
			t.Errorf("reply differs from the AI-off reply: %+v vs %+v", turn.Replies, offTurn.Replies)
		}
	})
	t.Run("in_text_in_range", func(t *testing.T) {
		f := aiT3cParseFixture(t, aiT3cProfileAnswer(`{"weight_kg":65}`))
		f.send(t, "我 65公斤 175公分")

		got := f.profiles.Items[uid]
		if got.WeightKG != 65 || got.HeightCM != 0 {
			t.Errorf("profile = %+v, want weight 65 and height 0 (only the AI-given field)", got)
		}
	})
}

// [F1204-14] 前置不成立或防呆：一律問答或固定句，0 寫入.
func TestUpdateProfileRouteGuards(t *testing.T) {
	route := intentRoutes[intent.UpdateProfile].Handle

	t.Run("empty_args_declined", func(t *testing.T) {
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, nil))
		d := aiT3cDecision(intent.UpdateProfile, intent.ConfidenceHigh, nil)
		if got := route(f.h, context.Background(), aiT3cMessage("體重 70"), &d); got != routeDeclined {
			t.Errorf("route = %v, want routeDeclined", got)
		}
		f.send(t, "體重 70")
		if aiT3cProfile(f) != (profile.Profile{}) {
			t.Errorf("profile written: %+v", aiT3cProfile(f))
		}
		if f.qa.count() != 1 {
			t.Errorf("assistant calls = %d, want 1", f.qa.count())
		}
	})
	t.Run("non_numeric_declined", func(t *testing.T) {
		args := map[string]string{"weight_kg": "abc"}
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, args))
		d := aiT3cDecision(intent.UpdateProfile, intent.ConfidenceHigh, args)
		if got := route(f.h, context.Background(), aiT3cMessage("體重 70"), &d); got != routeDeclined {
			t.Errorf("route = %v, want routeDeclined", got)
		}
		f.send(t, "體重 70")
		if aiT3cProfile(f) != (profile.Profile{}) {
			t.Errorf("profile written: %+v", aiT3cProfile(f))
		}
		if f.qa.count() != 1 {
			t.Errorf("assistant calls = %d, want 1", f.qa.count())
		}
	})
	t.Run("profile_repo_nil", func(t *testing.T) {
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, map[string]string{"weight_kg": "70"}))
		f.h.profileRepo = nil
		turn := f.send(t, "體重 70")

		if len(turn.Replies) != 1 || !strings.Contains(turn.Replies[0][0].Text, "功能目前未啟用") {
			t.Errorf("want the not-enabled reply, got %+v", turn.Replies)
		}
		if f.qa.count() != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("assistant calls = %d, profiles = %v; want 0 and none", f.qa.count(), f.profiles.Items)
		}
	})
	t.Run("erased_before_processing", func(t *testing.T) {
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, nil))
		markErased(t, f.h.erased, context.Background(), fromUser["userId"])
		d := aiT3cDecision(intent.UpdateProfile, intent.ConfidenceHigh, map[string]string{"weight_kg": "70"})

		got := route(f.h, sentMinuteAgo(), aiT3cMessage("體重 70"), &d)

		if got != routeHandled {
			t.Errorf("route = %v, want routeHandled", got)
		}
		mustContain(t, f.api.lastReply(t), erasedMessage)
		if len(f.profiles.Items) != 0 {
			t.Errorf("profile written after erasure: %v", f.profiles.Items)
		}
	})
	t.Run("low_confidence_declined", func(t *testing.T) {
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceLow, nil))
		d := aiT3cDecision(intent.UpdateProfile, intent.ConfidenceLow, map[string]string{"weight_kg": "65"})

		got := route(f.h, context.Background(), aiT3cMessage("我最近瘦到 65公斤"), &d)

		if got != routeDeclined {
			t.Errorf("route = %v, want routeDeclined", got)
		}
		if len(f.profiles.Items) != 0 || len(f.api.replies) != 0 {
			t.Errorf("low confidence must not write or reply: profiles=%v replies=%d", f.profiles.Items, len(f.api.replies))
		}
	})
}
