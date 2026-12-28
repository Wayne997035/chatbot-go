package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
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

// wpStrengthQuoted AI 路徑的回問組數全文：「原句前 20 字」加固定句.
func wpStrengthQuoted(text string) string {
	quote := []rune(strings.Join(strings.Fields(text), " "))
	if len(quote) > 20 {
		return "「" + string(quote[:20]) + "…」" + strengthSetsAskMessage
	}
	return "「" + string(quote) + "」" + strengthSetsAskMessage
}

// wpStrengthWantAsked 斷言 AI 路徑的這句被回問組數：回覆是帶原句的固定句，其餘同 wpStrengthWantAskedPlain.
func wpStrengthWantAsked(t *testing.T, f *strengthFixture, reply, text string) {
	t.Helper()
	wpStrengthWantAskedReply(t, f, reply, wpStrengthQuoted(text), text)
}

// wpStrengthWantAskedPlain 斷言 AI 停用時這句被回問組數：回覆是固定句原文.
func wpStrengthWantAskedPlain(t *testing.T, f *strengthFixture, reply, text string) {
	t.Helper()
	wpStrengthWantAskedReply(t, f, reply, strengthSetsAskMessage, text)
}

// wpStrengthWantAskedReply 回覆等於 want、有三個快速回覆、狀態存了原句、沒寫入也沒叫 AI.
func wpStrengthWantAskedReply(t *testing.T, f *strengthFixture, reply, want, text string) {
	t.Helper()
	if reply != want {
		t.Errorf("reply = %q, want %q", reply, want)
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
		wpStrengthWantAskedPlain(t, f, f.send(t, text), text)
	})
	t.Run("row36 gym sentence is asked", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "我健身房練深蹲 蹲了 100kg"
		wpStrengthWantAskedPlain(t, f, f.send(t, text), text)
	})
	t.Run("row43 one-moment word is not one rep, asked", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "做一下深蹲 60公斤"
		wpStrengthWantAskedPlain(t, f, f.send(t, text), text)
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
	wpStrengthAnswerCases(t)
}

// wpStrengthSquatAnswer 重訓 AI 的合法回答：深蹲 60 公斤 5 組 5 下.
const wpStrengthSquatAnswer = `{"kind":"strength","exercises":[{"name":"深蹲","sets":5,"reps":5,"weight_kg":60}],"total_minutes":0,"comment":"深蹲練得很穩。"}`

// wpStrengthWantNoPending 斷言沒有進行中的狀態.
func wpStrengthWantNoPending(t *testing.T, f *strengthFixture) {
	t.Helper()
	if st := wpStrengthState(t, f); st != nil {
		t.Errorf("state = %+v, want nil", st)
	}
}

// wpStrengthAnswerCases [F1203-58] 回問之後的第二輪：接答案、取消、換話題、過期、改日期（規格 M1-M10、M13、M21、M22）.
func wpStrengthAnswerCases(t *testing.T) {
	const ask = "我今天深蹲60公斤"
	t.Run("M1 answer is recorded from the combined sentence", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpStrengthWantAskedPlain(t, f, f.send(t, ask), ask)
		f.send(t, "5組5下")
		w := f.oneWorkout(t)
		if w.Activity != "重訓" || w.DurationMin != 5 || w.Source != workout.SourceText {
			t.Errorf("workout = %+v, want 重訓 5 min Source=text", w)
		}
		wpStrengthWantNoPending(t, f)
		if len(f.profiles.Items) != 0 {
			t.Errorf("profile written: %+v", f.profiles.Items)
		}
	})
	t.Run("M2 answer is parsed by the AI when it works", func(t *testing.T) {
		f := newStrengthFixture(t, wpStrengthSquatAnswer)
		f.send(t, ask)
		if f.fake.callCount() != 0 {
			t.Fatalf("the ask must not call the AI, calls = %d", f.fake.callCount())
		}
		f.send(t, "5組5下")
		w := f.oneWorkout(t)
		if w.Source != "ai" || len(w.Details) != 1 || w.Details[0].WeightKG != 60 {
			t.Errorf("workout = %+v, want Source=ai with a 60 kg detail", w)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M3 sets only", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		f.send(t, "3組")
		if w := f.oneWorkout(t); w.DurationMin != 3 {
			t.Errorf("workout = %+v, want 3 min", w)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M4 reps-only answer with the AI failing asks again", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		reply := f.send(t, "5下")
		if reply != strengthSetsAskMessage || len(f.workouts.Items) != 0 {
			t.Errorf("reply=%q workouts=%d, want the ask again and no write (never guess one set)", reply, len(f.workouts.Items))
		}
		if st := wpStrengthState(t, f); st == nil || st.Type != conversation.TypeStrengthSets {
			t.Errorf("state = %+v, want strength_sets again", st)
		}
	})
	t.Run("M4-ai-ok reps-only answer is recorded per the AI", func(t *testing.T) {
		f := newStrengthFixture(t, wpStrengthSquatAnswer)
		f.send(t, ask)
		f.send(t, "5下")
		if w := f.oneWorkout(t); w.Source != "ai" {
			t.Errorf("workout = %+v, want Source=ai", w)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M5 cancel word", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		if reply := f.send(t, "不用了"); reply != strengthSetsCancelMessage {
			t.Errorf("reply = %q, want strengthSetsCancelMessage", reply)
		}
		wpStrengthWantNoPending(t, f)
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
	})
	t.Run("M6 a question is a fresh message", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		reply := f.send(t, "今天天氣如何")
		if reply == strengthSetsCancelMessage || reply == strengthSetsAskMessage {
			t.Errorf("reply = %q, must be handled as a fresh message", reply)
		}
		wpStrengthWantNoPending(t, f)
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
	})
	t.Run("M7 body data is a fresh message", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		f.send(t, "體重 70")
		wpStrengthWantNoPending(t, f)
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
		if p := f.profiles.Items["U1"]; p.WeightKG != 70 {
			t.Errorf("profile = %+v, want weight 70", p)
		}
	})
	t.Run("M8 yesterday keeps its day", func(t *testing.T) {
		f := newStrengthFixture(t)
		const yesterday = "昨天深蹲60公斤"
		wpStrengthWantAskedPlain(t, f, f.send(t, yesterday), yesterday)
		reply := f.send(t, "5組5下")
		w := f.oneWorkout(t)
		want := f.now.AddDate(0, 0, -1)
		if w.DoneAt.Year() != want.Year() || w.DoneAt.YearDay() != want.YearDay() {
			t.Errorf("DoneAt = %v, want the day %v", w.DoneAt, want)
		}
		mustContainAll(t, reply, "12/2 的") // [F1214-17] 回覆標籤寫日期（夾具時鐘 12/3）
	})
	t.Run("M9 chinese numerals answer", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		f.send(t, "五組五下")
		f.oneWorkout(t)
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M10 answer after the state is gone is a fresh message", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.send(t, ask)
		if err := f.h.convManager.Delete(context.Background(), "U1"); err != nil {
			t.Fatalf("delete state: %v", err)
		}
		f.send(t, "5組5下")
		wpStrengthWantNoPending(t, f)
		if len(f.workouts.Items) != 0 || len(f.qa.asked) != 1 {
			t.Errorf("workouts=%d qa=%d, want 0/1", len(f.workouts.Items), len(f.qa.asked))
		}
	})
	t.Run("M13 the same lift sentence again asks again", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpStrengthWantAskedPlain(t, f, f.send(t, ask), ask)
		wpStrengthWantAskedPlain(t, f, f.send(t, ask), ask)
	})
	t.Run("M21 answer after five minutes is a fresh message", func(t *testing.T) {
		f := newStrengthFixture(t)
		// [F1203-58] 快取的維護 goroutine 會讀時鐘，測試 goroutine 撥快時鐘要上鎖（同 strengthFixture 的 f.mu 慣例）.
		var clockMu sync.Mutex
		now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
		f.h.convManager = conversation.NewMemoryManagerWithClock(func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		})
		f.send(t, ask)
		clockMu.Lock()
		now = now.Add(6 * time.Minute)
		clockMu.Unlock()
		f.send(t, "5組5下")
		wpStrengthWantNoPending(t, f)
		if len(f.workouts.Items) != 0 || len(f.qa.asked) != 1 {
			t.Errorf("workouts=%d qa=%d, want 0/1", len(f.workouts.Items), len(f.qa.asked))
		}
	})
	t.Run("M26 [F1203-58] the combined sentence stays within the input limit", func(t *testing.T) {
		f := newStrengthFixture(t)
		long := ask + strings.Repeat("。", maxInputRunes-utf8.RuneCountInString(ask)-1)
		if n := utf8.RuneCountInString(long); n >= maxInputRunes {
			t.Fatalf("setup: the ask sentence has %d runes, want just under %d", n, maxInputRunes)
		}
		wpStrengthWantAskedPlain(t, f, f.send(t, long), long)
		f.send(t, "5下") // 只有次數，AI 失敗：再問，合併句存回狀態
		st := wpStrengthState(t, f)
		if st == nil || st.Strength == nil {
			t.Fatalf("state = %+v, want strength_sets asked again", st)
		}
		if n := utf8.RuneCountInString(st.Strength.Text); n > maxInputRunes {
			t.Errorf("stored sentence has %d runes, want <= %d", n, maxInputRunes)
		}
		if !strings.Contains(st.Strength.Text, "5下") {
			t.Errorf("the answer was cut off the stored sentence")
		}
	})
	t.Run("M25 [F1203-53] an ask after data erasure writes no state", func(t *testing.T) {
		fake := newHookRedis()
		f := newStrengthFixture(t)
		f.h.convManager = conversation.NewManager(fake.client(t))
		markErased(t, f.h.erased, context.Background(), "U1")

		f.h.handleTextMessage(sentMinuteAgo(), "U1", ask, "tok")

		if reply := replyTextOf(t, f.api.lastReply(t)); !strings.Contains(reply, erasedMessage) {
			t.Errorf("reply = %s, want erasedMessage", reply)
		}
		if n := fake.convSets(); n != 0 || fake.has("conv:U1") {
			t.Errorf("SET conv:* count = %d, conv:U1 present = %v, want 0/false (the pre-check must stop the write)", n, fake.has("conv:U1"))
		}
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
	})
	t.Run("M24 [F1203-58] a bare weight answer neither changes the profile nor drops the pending lift", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpStrengthWantAskedPlain(t, f, f.send(t, ask), ask)
		wpProfileSeedWeight(t, f)
		reply := f.send(t, "60公斤")
		wpProfileUntouched(t, f, "60公斤")
		if reply != strengthSetsAskMessage || len(f.workouts.Items) != 0 {
			t.Errorf("reply=%q workouts=%d, want the ask again and no write", reply, len(f.workouts.Items))
		}
		if st := wpStrengthState(t, f); st == nil || st.Type != conversation.TypeStrengthSets || st.Strength == nil || st.Strength.Text != ask {
			t.Errorf("state = %+v, want strength_sets still holding the original sentence", st)
		}
		f.send(t, "3組5下")
		f.oneWorkout(t)
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M23 [F1203-58] an answer the AI calls not-strength falls through to the assistant", func(t *testing.T) {
		f := newStrengthFixture(t, `{"kind":"other"}`)
		const lift = "我今天臥推60公斤"
		wpStrengthWantAskedPlain(t, f, f.send(t, lift), lift)
		before := len(f.api.replies)
		f.send(t, "5組5下")
		if got := len(f.api.replies) - before; got != 1 {
			t.Errorf("replies to the answer = %d, want exactly 1", got)
		}
		wpStrengthWantNoPending(t, f)
		if len(f.workouts.Items) != 0 || len(f.qa.asked) != 1 {
			t.Errorf("workouts=%d qa=%d, want 0/1 (the unhandled answer reaches the assistant, not silence)", len(f.workouts.Items), len(f.qa.asked))
		}
	})
	t.Run("M12 [F1203-58] keyword sentence asked then answered keeps the reminder", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "深蹲60公斤 體重 70"
		wpStrengthWantAskedPlain(t, f, f.send(t, text), text)
		reply := f.send(t, "5組5下")
		f.oneWorkout(t)
		mustContainAll(t, reply, strings.TrimPrefix(profileNotUpdatedNote, "\n"))
		if len(f.profiles.Items) != 0 {
			t.Errorf("profile written: %+v", f.profiles.Items)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M22 answering 1下 records one set", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpStrengthWantAskedPlain(t, f, f.send(t, ask), ask)
		reply := f.send(t, "1下")
		if reply == strengthSetsAskMessage {
			t.Fatalf("asked a second time: %q", reply)
		}
		w := f.oneWorkout(t)
		est, ok := fitness.EstimateFromCount(fitness.SetCount{Sets: 1})
		if !ok || w.Source != workout.SourceText || w.DurationMin != est.DurationMin {
			t.Errorf("workout = %+v, want Source=text with the one-set duration %v", w, est.DurationMin)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("M15 reps-only asks, then sets answer records via the rule", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "槓鈴 20公斤 空槓 10下"
		if reply := f.send(t, text); reply != strengthSetsAskMessage || len(f.workouts.Items) != 0 {
			t.Fatalf("turn 1: reply=%q workouts=%d, want the ask and no write", reply, len(f.workouts.Items))
		}
		if reply := f.send(t, "3組"); reply == strengthSetsAskMessage {
			t.Errorf("asked a second time: %q", reply)
		}
		if w := f.oneWorkout(t); w.DurationMin != 3 || w.Source != workout.SourceText {
			t.Errorf("workout = %+v, want 3 min Source=text", w)
		}
		wpStrengthWantNoPending(t, f)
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
	t.Run("nil Strength is omitted when marshaled", func(t *testing.T) {
		raw, err := json.Marshal(conversation.State{Type: conversation.TypeMealClarify})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(raw), "strength") {
			t.Errorf("marshaled state = %s, must not contain \"strength\"", raw)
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

// wpStrengthBarbellAnswer 重訓 AI 對「槓鈴 20公斤 空槓 10下」的合法回答.
const wpStrengthBarbellAnswer = `{"kind":"strength","exercises":[{"name":"空槓","sets":1,"reps":10,"weight_kg":20}],"total_minutes":0,"comment":"空槓熱身。"}`

// [F1203-54] 只有次數沒有組數：AI 成功照 AI；AI 失敗回問、不猜一組.「1下」加動作詞加重量照記（規格 Input table 33、34、M16）.
func TestOneRepAndRepsOnly(t *testing.T) {
	t.Run("row33 AI fails asks for sets and writes nothing", func(t *testing.T) {
		f := newStrengthFixture(t)
		const text = "槓鈴 20公斤 空槓 10下"
		reply := f.send(t, text)
		if reply != strengthSetsAskMessage {
			t.Errorf("reply = %q, want strengthSetsAskMessage", reply)
		}
		st := wpStrengthState(t, f)
		if st == nil || st.Type != conversation.TypeStrengthSets || st.Strength == nil || st.Strength.Text != text {
			t.Errorf("state = %+v, want strength_sets holding the sentence", st)
		}
		if len(f.workouts.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("workouts=%+v profiles=%+v, want none (no one-set guess)", f.workouts.Items, f.profiles.Items)
		}
		if f.fake.callCount() != 1 {
			t.Errorf("ai calls = %d, want 1 (tried before asking)", f.fake.callCount())
		}
	})
	t.Run("M16 row33 AI works records per the AI without asking", func(t *testing.T) {
		f := newStrengthFixture(t, wpStrengthBarbellAnswer)
		reply := f.send(t, "槓鈴 20公斤 空槓 10下")
		w := f.oneWorkout(t)
		if w.Source != "ai" || len(w.Details) != 1 || w.Details[0].WeightKG != 20 {
			t.Errorf("workout = %+v, want Source=ai with a 20 kg detail", w)
		}
		if reply == strengthSetsAskMessage {
			t.Errorf("asked although the AI answered: %q", reply)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("row34 AI fails records one set of one rep", func(t *testing.T) {
		f := newStrengthFixture(t)
		reply := f.send(t, "硬舉 140kg 1下")
		w := f.oneWorkout(t)
		est, ok := fitness.EstimateFromCount(fitness.SetCount{Sets: 1})
		if !ok || w.Source != workout.SourceText || w.DurationMin != est.DurationMin {
			t.Errorf("workout = %+v, want Source=text with the one-set duration %v", w, est.DurationMin)
		}
		mustNotContainAny(t, reply, "身體資料", "已更新")
		if len(f.profiles.Items) != 0 {
			t.Errorf("profile written: %+v", f.profiles.Items)
		}
		wpStrengthWantNoPending(t, f)
	})
	t.Run("row34 AI works records per the AI", func(t *testing.T) {
		f := newStrengthFixture(t, `{"kind":"strength","exercises":[{"name":"硬舉","sets":1,"reps":1,"weight_kg":140}],"total_minutes":0,"comment":"單下很重。"}`)
		f.send(t, "硬舉 140kg 1下")
		if w := f.oneWorkout(t); w.Source != "ai" || len(w.Details) != 1 || w.Details[0].WeightKG != 140 {
			t.Errorf("workout = %+v, want Source=ai with a 140 kg detail", w)
		}
	})
	t.Run("reps-only without weight keeps the old path", func(t *testing.T) {
		f := newStrengthFixture(t)
		reply := f.send(t, "深蹲 10下")
		if reply == strengthSetsAskMessage || len(f.workouts.Items) != 0 || wpStrengthState(t, f) != nil {
			t.Errorf("reply=%q workouts=%d state=%+v, want no ask, no write, no state", reply, len(f.workouts.Items), wpStrengthState(t, f))
		}
	})
}

// wpStrengthIntentFixture 重訓 fixture 加上固定結果的意圖分類器（只有分類器是假的，其餘照真實路由）.
func wpStrengthIntentFixture(t *testing.T, res *intent.Decision, answers ...string) (*strengthFixture, *fakeClassifier) {
	t.Helper()
	f := newStrengthFixture(t, answers...)
	fc := &fakeClassifier{res: *res}
	f.h.WithIntent(fc)
	return f, fc
}

// wpStrengthLogWorkout 分類器判成「記運動、高信心」.
var wpStrengthLogWorkout = &intent.Decision{Intent: intent.LogWorkout, Confidence: intent.ConfidenceHigh}

// [F1203-57] 含時段字的重訓句：意圖判成記運動時走重訓路徑；含問句字且 also_ask 為真的句子（W47）記一筆並回答；餐點句與未來計畫不記成重訓，修改句改由 edit_record 決策處理、不會被記成新紀錄.
func TestTimeOfDayLiftViaIntent(t *testing.T) {
	const lift = "今天下午臥推 50公斤 5下"
	t.Run("row45 log_workout records via the lift path", func(t *testing.T) {
		f, fc := wpStrengthIntentFixture(t, wpStrengthLogWorkout, wpStrengthSquatAnswer)
		f.send(t, lift)
		if w := f.oneWorkout(t); w.Source != "ai" || w.Activity != "重訓" {
			t.Errorf("workout = %+v, want a 重訓 record from the AI", w)
		}
		if len(fc.remaining) != 1 || len(f.profiles.Items) != 0 {
			t.Errorf("intent calls=%d profiles=%+v, want 1 call and no profile", len(fc.remaining), f.profiles.Items)
		}
	})
	t.Run("M20 intent none falls to the assistant", func(t *testing.T) {
		f, fc := wpStrengthIntentFixture(t, &intent.Decision{Intent: intent.None, Confidence: intent.ConfidenceHigh}, wpStrengthSquatAnswer)
		f.send(t, lift)
		if len(f.workouts.Items) != 0 || len(f.profiles.Items) != 0 || len(f.qa.asked) != 1 || f.fake.callCount() != 0 || len(fc.remaining) != 1 {
			t.Errorf("workouts=%d profiles=%d qa=%d strengthAI=%d intent=%d, want 0/0/1/0/1",
				len(f.workouts.Items), len(f.profiles.Items), len(f.qa.asked), f.fake.callCount(), len(fc.remaining))
		}
	})
	t.Run("row46 meal sentence is not recorded as a lift", func(t *testing.T) {
		f, _ := wpStrengthIntentFixture(t, wpStrengthLogWorkout, wpStrengthSquatAnswer)
		f.send(t, "晚上吃了雞胸肉 深蹲 3組")
		wpStrengthNothingRecorded(t, f)
	})
	t.Run("row47 W47 question with also_ask records one lift and answers", func(t *testing.T) {
		f, _ := wpStrengthIntentFixture(t, &intent.Decision{Intent: intent.LogWorkout, Confidence: intent.ConfidenceHigh, AlsoAsk: true}, wpStrengthSquatAnswer)
		f.send(t, "下午臥推 50公斤 5下 熱量多少？")
		f.oneWorkout(t)
		if len(f.qa.asked) != 1 {
			t.Errorf("qa=%d, want 1 answer", len(f.qa.asked))
		}
	})
	t.Run("row49 tomorrow plan is rejected", func(t *testing.T) {
		f, _ := wpStrengthIntentFixture(t, wpStrengthLogWorkout, wpStrengthSquatAnswer)
		f.send(t, "明天下午深蹲 60公斤 5下")
		wpStrengthNothingRecorded(t, f)
	})
	for i, text := range []string{"中午深蹲改成 5組", "晚上深蹲改成 3組"} {
		t.Run(fmt.Sprintf("M20-edit-%d edit sentence is not recorded as a new lift", i+1), func(t *testing.T) {
			f, _ := wpStrengthIntentFixture(t, &intent.Decision{Intent: intent.EditRecord, Confidence: intent.ConfidenceHigh}, wpStrengthSquatAnswer)
			f.send(t, text)
			wpStrengthNothingRecorded(t, f)
		})
	}
}

// wpStrengthNothingRecorded 斷言沒有運動紀錄、沒有身體資料、沒叫重訓 AI.
func wpStrengthNothingRecorded(t *testing.T, f *strengthFixture) {
	t.Helper()
	if len(f.workouts.Items) != 0 || len(f.profiles.Items) != 0 || f.fake.callCount() != 0 {
		t.Errorf("workouts=%+v profiles=%+v strengthAI=%d, want none", f.workouts.Items, f.profiles.Items, f.fake.callCount())
	}
}

// [F1208-01][F1208-02] 回問組數的答案：帶別筆紀錄 → 當成換話題（狀態清、整句交分類器、待記重訓不併）；沒有別筆紀錄 → 照舊接回原句.
func TestAnswerStrengthSetsExtraRecord(t *testing.T) {
	const ask = "我今天深蹲60公斤"
	const (
		wantSwitch = "switch"
		wantRecord = "record"
		wantReask  = "reask"
		wantOrig   = "reask_orig"
		wantCancel = "cancel"
		wantFresh  = "fresh"
	)
	tests := []struct {
		name       string
		answer     string
		want       string
		aiFails    bool // 重訓 AI 失敗（不給 answers）
		noPendings bool
	}{
		{name: "other_workout", answer: "3組10下 還有跑步30分鐘", want: wantSwitch},
		{name: "other_meal", answer: "5組 順便記早餐吃蛋餅", want: wantSwitch},
		{name: "other_lift", answer: "3組10下 然後臥推40公斤", want: wantSwitch},
		{name: "other_sport_name_only", answer: "3組 跑步", want: wantSwitch},
		{name: "other_meal_eat_verb", answer: "3組10下 午餐吃了牛肉麵", want: wantSwitch},
		{name: "other_sport_name_without_number", answer: "3組10下 還有跑步", want: wantSwitch},
		{name: "other_lift_than_pending", answer: "3組10下 臥推", want: wantSwitch},
		{name: "plain_sets_reps", answer: "3組10下", want: wantRecord},
		{name: "sets_only", answer: "5組", want: wantRecord},
		{name: "chinese_numerals", answer: "三組十下", want: wantRecord},
		{name: "spaced", answer: "3 組 10 下", want: wantRecord},
		{name: "per_set_then_sets", answer: "每組10下 3組", want: wantRecord},
		{name: "weight_inside_answer", answer: "3組10下 60公斤", want: wantRecord},
		{name: "chatter_tail_is_not_a_record", answer: "3組10下 好累", want: wantRecord},
		{name: "reps_only_ai_ok", answer: "10下", want: wantRecord},
		{name: "same_lift_restated_is_not_other", answer: "3組10下 深蹲", want: wantRecord},
		{name: "chatter_tail_after_sets", answer: "5組 好累", want: wantRecord},
		{name: "same_lift_without_reps", answer: "3組 深蹲", want: wantRecord},
		{name: "reps_only_ai_failed", answer: "10下", want: wantReask, aiFails: true},
		{name: "cancel_word", answer: "不用了", want: wantCancel},
		{name: "body_unit_only", answer: "60公斤", want: wantOrig},
		{name: "x_notation_is_not_a_signal", answer: "3x10", want: wantFresh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var f *strengthFixture
			var fc *fakeClassifier
			if tt.aiFails {
				f, fc = wpStrengthIntentFixture(t, wpStrengthLogWorkout)
			} else {
				f, fc = wpStrengthIntentFixture(t, wpStrengthLogWorkout, wpStrengthSquatAnswer)
			}
			wpStrengthWantAsked(t, f, f.send(t, ask), ask)
			asked := fc.calls
			fc.res = intent.Decision{Intent: intent.None, Confidence: intent.ConfidenceHigh}

			reply := f.send(t, tt.answer)

			switch tt.want {
			case wantSwitch, wantFresh:
				wpStrengthWantNoPending(t, f)
				if fc.calls-asked != 1 || len(f.qa.asked) != 1 || len(f.workouts.Items) != 0 {
					t.Errorf("classifier calls=%d qa=%d workouts=%+v, want 1/1/0 (the answer is a new message)", fc.calls-asked, len(f.qa.asked), f.workouts.Items)
				}
			case wantRecord:
				wpStrengthWantNoPending(t, f)
				w := f.oneWorkout(t)
				if w.Activity != "重訓" || fc.calls != asked || len(f.qa.asked) != 0 {
					t.Errorf("workout=%+v classifier calls=%d qa=%d, want one 重訓 record, 0 new classifier calls, 0 qa", w, fc.calls-asked, len(f.qa.asked))
				}
			case wantReask, wantOrig:
				if reply != strengthSetsAskMessage {
					t.Errorf("reply = %q, want strengthSetsAskMessage", reply)
				}
				st := wpStrengthState(t, f)
				if st == nil || st.Type != conversation.TypeStrengthSets || st.Strength == nil || (tt.want == wantOrig && st.Strength.Text != ask) {
					t.Errorf("state = %+v, want strength_sets (text %q for reask_orig)", st, ask)
				}
				if fc.calls != asked || len(f.workouts.Items) != 0 {
					t.Errorf("classifier calls=%d workouts=%+v, want 0/0", fc.calls-asked, f.workouts.Items)
				}
			case wantCancel:
				if reply != strengthSetsCancelMessage {
					t.Errorf("reply = %q, want strengthSetsCancelMessage", reply)
				}
				wpStrengthWantNoPending(t, f)
				if fc.calls != asked || len(f.workouts.Items) != 0 {
					t.Errorf("classifier calls=%d workouts=%+v, want 0/0", fc.calls-asked, f.workouts.Items)
				}
			}
		})
	}
}

// [F1208-01][F1208-02] hasOtherRecord：扣掉組數字後的餘字串帶別筆紀錄（運動名、動作詞、記餐句、數字單位）才是 true；同一個動作不算.
func TestHasOtherRecord(t *testing.T) {
	const squat = "我今天深蹲60公斤"
	tests := []struct {
		name    string
		pending string
		answer  string
		want    bool
	}{
		{"lift_other_than_pending", squat, "3組10下 臥推", true},
		{"sport_with_minutes", squat, "3組10下 還有跑步30分鐘", true},
		{"sport_without_number", squat, "3組10下 還有跑步", true},
		{"meal_with_note_word", squat, "5組 順便記早餐吃蛋餅", true},
		{"lift_with_weight", squat, "3組10下 然後臥推40公斤", true},
		{"sport_only", squat, "3組 跑步", true},
		{"meal_eat_verb", squat, "3組10下 午餐吃了牛肉麵", true},
		{"ride_distance", squat, "3組10下 另外騎車5公里", true},
		{"pending_bench_answer_squat", "我今天臥推40公斤", "3組10下 深蹲", true},
		{"same_lift_without_reps", squat, "3組 深蹲", false},
		{"plain_sets_reps", squat, "3組10下", false},
		{"sets_only", squat, "5組", false},
		{"five_sets_five_reps", squat, "五組五下", false},
		{"chinese_numerals", squat, "三組十下", false},
		{"spaced", squat, "3 組 10 下", false},
		{"per_set_then_sets", squat, "每組10下 3組", false},
		{"reps_only", squat, "10下", false},
		{"times_only", squat, "10次", false},
		{"seconds_only", squat, "30秒", false},
		{"x_notation", squat, "3x10", false},
		{"weight_inside_answer", squat, "3組10下 60公斤", false},
		{"chatter_tail", squat, "3組10下 好累", false},
		{"chatter_tail_sets_only", squat, "5組 好累", false},
		{"same_lift_restated", squat, "3組10下 深蹲", false},
		{"cancel_word", squat, "不用了", false},
		{"empty_answer", squat, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasOtherRecord(tt.answer, tt.pending); got != tt.want {
				t.Errorf("hasOtherRecord(%q, %q) = %v, want %v", tt.answer, tt.pending, got, tt.want)
			}
		})
	}
}
