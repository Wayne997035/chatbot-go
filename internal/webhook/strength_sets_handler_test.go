package webhook

import (
	"chatbot-go/internal/conversation"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// wpStrengthState 目前使用者的對話狀態（沒有回 nil）.
func wpStrengthState(t *testing.T, f *strengthFixture) *conversation.State {
	t.Helper()
	st, err := f.h.convManager.Get(context.Background(), "U1")
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	return st
}

// wpStrengthWantAsked 斷言這句被回問組數：回覆是固定句、有三個快速回覆、狀態存了原句、沒寫入也沒叫 AI.
func wpStrengthWantAsked(t *testing.T, f *strengthFixture, reply, text string) {
	t.Helper()
	if reply != strengthSetsAskMessage {
		t.Errorf("reply = %q, want strengthSetsAskMessage", reply)
	}
	if got := quickReplyTexts(t, f.api); len(got) != 3 || got[0] != "3組10下" || got[1] != "5組5下" || got[2] != "不用了" {
		t.Errorf("quick replies = %v, want [3組10下 5組5下 不用了]", got)
	}
	st := wpStrengthState(t, f)
	if st == nil || st.Type != conversation.TypeStrengthSets || st.Strength == nil || st.Strength.Text != text {
		t.Errorf("state = %+v, want strength_sets holding %q", st, text)
	}
	if len(f.workouts.Items) != 0 || len(f.profiles.Items) != 0 || f.fake.callCount() != 0 || len(f.qa.asked) != 0 {
		t.Errorf("workouts=%d profiles=%d ai=%d qa=%d, want all 0", len(f.workouts.Items), len(f.profiles.Items), f.fake.callCount(), len(f.qa.asked))
	}
}

// wpStrengthWantNotAsked 斷言這句沒有被回問：沒有狀態、沒寫入.
func wpStrengthWantNotAsked(t *testing.T, f *strengthFixture, reply string) {
	t.Helper()
	if reply == strengthSetsAskMessage {
		t.Errorf("must not ask for sets: %q", reply)
	}
	if st := wpStrengthState(t, f); st != nil {
		t.Errorf("state = %+v, want nil", st)
	}
	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %+v, want none", f.workouts.Items)
	}
}

// [F1203-53] 動作加重量但完全沒有可數的東西：回問組數、設 5 分鐘狀態、不寫入（規格 M1 第一輪、M11、M14、Input table 13、36、42、43）.
func TestAskSetsFlow(t *testing.T) {
	t.Run("row13 sentence with weight only is asked", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "我今天深蹲60公斤"
		wpStrengthWantAsked(t, f, f.send(t, text), text)
	})
	t.Run("row36 gym sentence is asked", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "我健身房練深蹲 蹲了 100kg"
		wpStrengthWantAsked(t, f, f.send(t, text), text)
	})
	t.Run("row43 one-moment word is not one rep, asked", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "做一下深蹲 60公斤"
		wpStrengthWantAsked(t, f, f.send(t, text), text)
	})
	t.Run("row42 equipment only is not asked", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpStrengthWantNotAsked(t, f, f.send(t, "我買了 20公斤啞鈴"))
	})
	t.Run("M11 no state backend gives the one-shot hint", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.h.convManager = nil
		reply := f.send(t, "我今天深蹲60公斤")
		if reply != strengthSetsNoStateMessage {
			t.Errorf("reply = %q, want strengthSetsNoStateMessage", reply)
		}
		if len(f.workouts.Items) != 0 || f.fake.callCount() != 0 {
			t.Errorf("workouts=%d ai=%d, want 0/0", len(f.workouts.Items), f.fake.callCount())
		}
	})
	t.Run("M14 future plan is neither asked nor stated", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpStrengthWantNotAsked(t, f, f.send(t, "明天深蹲60公斤"))
		if f.fake.callCount() != 0 {
			t.Errorf("ai calls = %d, want 0", f.fake.callCount())
		}
	})
}

// [F1203-53] 狀態相容：舊狀態 JSON（沒有 strength 欄位）讀得進來；沒有待記重訓時序列化不帶 strength.
func TestStrengthStateBackCompat(t *testing.T) {
	t.Run("old state JSON without strength unmarshals with nil Strength", func(t *testing.T) {
		const old = `{"type":"meal_clarify","regions":null,"meal":{"text":"午餐吃了牛肉麵"}}`
		var st conversation.State
		if err := json.Unmarshal([]byte(old), &st); err != nil {
			t.Fatalf("unmarshal old state: %v", err)
		}
		if st.Strength != nil {
			t.Errorf("Strength = %+v, want nil", st.Strength)
		}
		if st.Meal == nil || st.Meal.Text != "午餐吃了牛肉麵" {
			t.Errorf("Meal = %+v, want it kept", st.Meal)
		}
	})
	t.Run("nil Strength is omitted when marshalled", func(t *testing.T) {
		raw, err := json.Marshal(conversation.State{Type: conversation.TypeMealClarify})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(raw), "strength") {
			t.Errorf("marshalled state = %s, must not contain \"strength\"", raw)
		}
	})
	t.Run("pending strength round-trips", func(t *testing.T) {
		raw, err := json.Marshal(conversation.State{Type: conversation.TypeStrengthSets, Strength: &conversation.PendingStrength{Text: "深蹲60公斤"}})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var st conversation.State
		if err := json.Unmarshal(raw, &st); err != nil || st.Strength == nil || st.Strength.Text != "深蹲60公斤" {
			t.Errorf("round trip = %+v, %v", st, err)
		}
	})
}
