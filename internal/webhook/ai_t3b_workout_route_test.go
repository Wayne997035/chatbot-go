package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// [F1204-12][F1204-13] log_workout 路由（T3b）的測試.
// 分類結果一律經 intent.New(假 completer) 的真 Parse 產生（直接呼叫路由的子測試除外，見各處註解）；
// 夾具重用 T0 的黃金檔夾具（運動、餐點、身體資料、問答、重訓 AI 全接齊）. 本檔頂層識別字一律 aiT3b 開頭.

// aiT3bIntentCompleter 回規格 §2 契約 JSON 的假分類 completer.
type aiT3bIntentCompleter struct{ text string }

func (c aiT3bIntentCompleter) Complete(_ context.Context, req *ai.Request) ai.Result {
	if req.Accept != nil && !req.Accept(c.text) {
		return ai.Result{Errors: []string{"aiT3b fake classifier: answer rejected"}}
	}
	return ai.Result{Text: c.text, Provider: "fake", Model: "m", Attempts: 1}
}

func aiT3bDecisionJSON(name, confidence string, alsoAsk bool) string {
	return fmt.Sprintf(`{"intent":%q,"confidence":%q,"alt":"","also_ask":%t,"args":{}}`, name, confidence, alsoAsk)
}

// aiT3bFixture 黃金檔夾具 + 真 Parse 的假分類器；strengthAnswer 為空 = 重訓 AI 一律失敗.
func aiT3bFixture(t *testing.T, name string, alsoAsk bool, strengthAnswer string) *legacyGoldenFixture {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	f.strength.answer = strengthAnswer
	f.h.WithIntent(intent.New(aiT3bIntentCompleter{text: aiT3bDecisionJSON(name, intent.ConfidenceHigh, alsoAsk)}))
	return f
}

// aiT3bOffFixture 分類器 nil（AI 停用）的夾具，差分的對照組.
func aiT3bOffFixture(t *testing.T, strengthAnswer string) *legacyGoldenFixture {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	f.strength.answer = strengthAnswer
	f.h.WithIntent(nil)
	return f
}

// aiT3bSend 經 processEvents 全管線送一句；先斷言它不是固定指令（固定指令不送分類器，裁決 R18）.
func aiT3bSend(t *testing.T, f *legacyGoldenFixture, text string) legacyGoldenTurn {
	t.Helper()
	if isFixedCommand(text) {
		t.Fatalf("%q is a fixed command: it never reaches the classifier", text)
	}
	return f.send(t, text)
}

// aiT3bCall 直接呼叫路由方法（要控制父 ctx 期限或決策形狀時用），回傳結果與這次呼叫產生的回覆.
func aiT3bCall(
	t *testing.T, f *legacyGoldenFixture, ctx context.Context, text string, d *intent.Decision,
) (routeOutcome, legacyGoldenTurn) {
	t.Helper()
	before := len(f.api.replies)
	out := f.h.routeLogWorkout(ai.EnsureBudget(ctx), &textMessage{userID: fromUser["userId"], text: text, replyToken: "tok"}, d)
	turn := legacyGoldenTurn{Replies: [][]legacyGoldenMsg{}}
	for _, r := range f.api.replies[before:] {
		turn.Replies = append(turn.Replies, legacyGoldenMessages(t, r))
	}
	return out, turn
}

// aiT3bCallClarified [F1209-10] 同 aiT3bCall，只差訊息帶 clarified: true（使用者已在通用確認卡點按過，不再反問混合句）.
func aiT3bCallClarified(
	t *testing.T, f *legacyGoldenFixture, ctx context.Context, text string, d *intent.Decision,
) (routeOutcome, legacyGoldenTurn) {
	t.Helper()
	before := len(f.api.replies)
	out := f.h.routeLogWorkout(ai.EnsureBudget(ctx), &textMessage{userID: fromUser["userId"], text: text, replyToken: "tok", clarified: true}, d)
	turn := legacyGoldenTurn{Replies: [][]legacyGoldenMsg{}}
	for _, r := range f.api.replies[before:] {
		turn.Replies = append(turn.Replies, legacyGoldenMessages(t, r))
	}
	return out, turn
}

func aiT3bHigh(alsoAsk bool) *intent.Decision {
	return &intent.Decision{Intent: intent.LogWorkout, Confidence: intent.ConfidenceHigh, AlsoAsk: alsoAsk, Args: map[string]string{}}
}

// aiT3bCorpusText 從 T0 語料以 id 取原文.
func aiT3bCorpusText(t *testing.T, id string) string {
	t.Helper()
	for _, r := range legacyGoldenLoadCorpus(t) {
		if r.ID == id {
			return r.Text
		}
	}
	t.Fatalf("corpus id %q not found", id)
	return ""
}

// aiT3bLastText 這一輪最後一次 Reply 的最後一則文字；沒有回覆回空字串.
func aiT3bLastText(turn legacyGoldenTurn) string {
	if len(turn.Replies) == 0 {
		return ""
	}
	last := turn.Replies[len(turn.Replies)-1]
	if len(last) == 0 {
		return ""
	}
	return last[len(last)-1].Text
}

// aiT3bOutcome 差分比對的快照：寫入（活動、分鐘、來源、明細筆數）、身體資料、對話狀態型別、最後一則回覆文字.
type aiT3bOutcome struct {
	workouts string
	profile  string
	state    string
	last     string
}

func aiT3bSnapshot(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn) aiT3bOutcome {
	t.Helper()
	var ws []string
	for i := range f.workouts.Items {
		w := &f.workouts.Items[i]
		ws = append(ws, fmt.Sprintf("%s|%.1f|%s|%d", w.Activity, w.DurationMin, w.Source, len(w.Details)))
	}
	o := f.observe(t, []legacyGoldenTurn{turn})
	return aiT3bOutcome{
		workouts: strings.Join(ws, ";"),
		profile:  fmt.Sprintf("%t %s", o.ProfileChanged, o.ProfileAfter),
		state:    o.PendingState,
		last:     aiT3bLastText(turn),
	}
}

// aiT3bVsOffIDs vs_ai_off 的語料 id：A5、C01、C05–C50、C55–C57、W01–W14、W32-a、W32-b、W33–W38、W43.
func aiT3bVsOffIDs() []string {
	ids := []string{"A5", "C01"}
	for i := 5; i <= 50; i++ {
		ids = append(ids, fmt.Sprintf("C%02d", i))
	}
	ids = append(ids, "C55", "C56", "C57")
	for i := 1; i <= 14; i++ {
		ids = append(ids, fmt.Sprintf("W%02d", i))
	}
	ids = append(ids, "W32-a", "W32-b")
	for i := 33; i <= 38; i++ {
		ids = append(ids, fmt.Sprintf("W%02d", i))
	}
	return append(ids, "W43")
}

// aiT3bCtxCompleter 記下每次 Complete 收到的 ctx 期限，之後交給 inner（nil = 阻塞到 ctx 結束再回錯）.
type aiT3bCtxCompleter struct {
	inner     fitness.Completer
	mu        sync.Mutex
	deadlines []time.Time
}

func (c *aiT3bCtxCompleter) Complete(ctx context.Context, req *ai.Request) ai.Result {
	c.mu.Lock()
	if d, ok := ctx.Deadline(); ok {
		c.deadlines = append(c.deadlines, d)
	}
	c.mu.Unlock()
	if c.inner == nil {
		<-ctx.Done()
		return ai.Result{Errors: []string{"aiT3b fake strength: blocked until ctx done"}}
	}
	return c.inner.Complete(ctx, req)
}

func (c *aiT3bCtxCompleter) recorded() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Time(nil), c.deadlines...)
}

// aiT3bWithStrength 把夾具的重訓 completer 換成 c（解析器、額度、路由都是真的）.
func aiT3bWithStrength(f *legacyGoldenFixture, c fitness.Completer) {
	f.h.WithStrength(fitness.NewStrengthParser(c))
}

// [F1204-12] log_workout（high）路由：有氧規則記、重訓交 strengthStep；不套 PassesGate 與寬問句表；否決只降級；前置不成立 → 問答.
func TestLogWorkoutRoute(t *testing.T) {
	const lift = "今天下午臥推 50公斤 5下" // W45
	t.Run("vs_ai_off", func(t *testing.T) {
		compared := 0
		var skipped []string
		for _, id := range aiT3bVsOffIDs() {
			text := aiT3bCorpusText(t, id)
			if intent.PassesGate(text) || nutrition.LooksLikeQuestion(text) {
				skipped = append(skipped, id) // AI 停用那邊被 PassesGate 或寬問句表繞去問答，不比
				continue
			}
			t.Run(id, func(t *testing.T) {
				on := aiT3bFixture(t, intent.LogWorkout, false, "")
				off := aiT3bOffFixture(t, "")
				gotOn := aiT3bSnapshot(t, on, aiT3bSend(t, on, text))
				gotOff := aiT3bSnapshot(t, off, aiT3bSend(t, off, text))
				// 只有回問組數的問句容許差在引號；引用的是入口轉過半形的原句.
				gotOn.last = strings.Replace(gotOn.last, wpStrengthQuoted(foldFullwidthNumber(text)), strengthSetsAskMessage, 1)
				if gotOn != gotOff {
					t.Errorf("%s %q differs:\n  AI on : %+v\n  AI off: %+v", id, text, gotOn, gotOff)
				}
			})
			compared++
		}
		t.Logf("vs_ai_off compared %d of %d rows; skipped (PassesGate or wide-question detour): %v", compared, compared+len(skipped), skipped)
		if compared < 40 {
			t.Fatalf("only %d rows compared, the differential is vacuous", compared)
		}
	})

	t.Run("A4_ai_ok", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		aiT3bSend(t, f, aiT3bCorpusText(t, "A4"))
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].Source != "ai" || len(f.profiles.Items) != 0 {
			t.Errorf("workouts=%+v profiles=%+v, want one ai record and no profile", f.workouts.Items, f.profiles.Items)
		}
	})
	t.Run("A4_ai_fail", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bSend(t, f, aiT3bCorpusText(t, "A4"))
		o := aiT3bSnapshot(t, f, legacyGoldenTurn{})
		if len(f.workouts.Items) != 0 || o.state != string(conversation.TypeStrengthSets) {
			t.Errorf("workouts=%d state=%q, want 0 and %q", len(f.workouts.Items), o.state, conversation.TypeStrengthSets)
		}
	})
	t.Run("W13", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bSend(t, f, aiT3bCorpusText(t, "W13"))
		o := aiT3bSnapshot(t, f, legacyGoldenTurn{})
		if len(f.workouts.Items) != 0 || o.state != string(conversation.TypeStrengthSets) {
			t.Errorf("workouts=%d state=%q, want 0 and %q", len(f.workouts.Items), o.state, conversation.TypeStrengthSets)
		}
	})
	for _, id := range []string{"W14", "W20"} {
		t.Run(id, func(t *testing.T) {
			f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
			turn := aiT3bSend(t, f, aiT3bCorpusText(t, id))
			if len(f.workouts.Items) != 1 || len(f.profiles.Items) != 0 {
				t.Errorf("workouts=%d profiles=%+v, want 1 and no profile", len(f.workouts.Items), f.profiles.Items)
			}
			mustContainAll(t, aiT3bLastText(turn), profileNotUpdatedNote)
		})
	}
	for _, tc := range []struct {
		id  string
		min float64
	}{{"C55", 30}, {"C56", 60}} {
		t.Run(tc.id, func(t *testing.T) {
			f := aiT3bFixture(t, intent.LogWorkout, false, "")
			aiT3bSend(t, f, aiT3bCorpusText(t, tc.id))
			if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != tc.min {
				t.Errorf("workouts=%+v, want one record of %v minutes", f.workouts.Items, tc.min)
			}
		})
	}
	// 超限句（rejectCase，比照 strength_corpus_test.go:115-118；決策 506208d7，取代 t3b#2）：重訓 AI 假回答給出超限的動作，AI 開與 AI 停用兩路都拒收 —— 0 筆、回 implausibleWorkoutMessage.
	const (
		c29Answer = `{"kind":"strength","exercises":[{"name":"深蹲","sets":999,"reps":10}],"total_minutes":0,"comment":"超限"}`
		c30Answer = `{"kind":"strength","exercises":[{"name":"硬舉","sets":1,"reps":5,"weight_kg":1000}],"total_minutes":0,"comment":"超限"}`
		c32Answer = `{"kind":"strength","exercises":[{"name":"棒式","sets":1,"seconds":7200}],"total_minutes":0,"comment":"超限"}`
	)
	t.Run("C29", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, c29Answer)
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "C29"))
		if len(f.workouts.Items) != 0 || aiT3bLastText(turn) != implausibleWorkoutMessage {
			t.Errorf("workouts=%+v reply=%q, want 0 and implausibleWorkoutMessage", f.workouts.Items, aiT3bLastText(turn))
		}
	})
	t.Run("C30", func(t *testing.T) {
		text := aiT3bCorpusText(t, "C30")
		on := aiT3bFixture(t, intent.LogWorkout, false, c30Answer)
		off := aiT3bOffFixture(t, "")
		turnOn, turnOff := aiT3bSend(t, on, text), aiT3bSend(t, off, text)
		gotOn, gotOff := aiT3bSnapshot(t, on, turnOn), aiT3bSnapshot(t, off, turnOff)
		if len(on.workouts.Items) != 0 || len(off.workouts.Items) != 0 ||
			aiT3bLastText(turnOn) != implausibleWorkoutMessage || aiT3bLastText(turnOff) != implausibleWorkoutMessage || gotOn != gotOff {
			t.Errorf("AI on %+v vs AI off %+v, want both 0 rows with implausibleWorkoutMessage and equal snapshots", gotOn, gotOff)
		}
	})
	t.Run("C32", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, c32Answer)
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "C32"))
		if len(f.workouts.Items) != 0 || aiT3bLastText(turn) != implausibleWorkoutMessage {
			t.Errorf("workouts=%+v reply=%q, want 0 and implausibleWorkoutMessage", f.workouts.Items, aiT3bLastText(turn))
		}
	})
	t.Run("W45", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		aiT3bSend(t, f, aiT3bCorpusText(t, "W45"))
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].Source != "ai" {
			t.Errorf("workouts=%+v, want one ai record (no PassesGate detour)", f.workouts.Items)
		}
	})
	for _, id := range []string{"W49", "W50"} {
		t.Run(id, func(t *testing.T) {
			f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
			aiT3bSend(t, f, aiT3bCorpusText(t, id))
			if len(f.workouts.Items) != 0 {
				t.Errorf("workouts=%+v, want 0 writes", f.workouts.Items)
			}
		})
	}
	t.Run("ask_chitchat_no_guide", func(t *testing.T) {
		for _, id := range []string{"C02", "C03", "C04", "C51", "C52", "C53", "C54", "A6", "A7"} {
			var want string
			for _, r := range aiT3bWantIntents(t) {
				if r.id == id {
					want = r.intent
				}
			}
			if want != intent.AskQuestion && want != intent.Chitchat {
				t.Fatalf("%s: corpus want_intent = %q, want ask_question or chitchat", id, want)
			}
			f := aiT3bFixture(t, want, false, wpStrengthSquatAnswer)
			turn := aiT3bSend(t, f, aiT3bCorpusText(t, id))
			if len(f.workouts.Items) != 0 || aiT3bLastText(turn) == workoutGuideMessage {
				t.Errorf("%s: workouts=%d reply=%q, want 0 writes and not the guide", id, len(f.workouts.Items), aiT3bLastText(turn))
			}
		}
	})
	t.Run("feature_off", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		f.h.workoutRepo = nil
		aiT3bSend(t, f, "今天跑步 30分鐘")
		if len(f.workouts.Items) != 0 || f.qa.count() != 1 {
			t.Errorf("workouts=%d qa=%d, want 0 and 1", len(f.workouts.Items), f.qa.count())
		}
	})
	t.Run("low_never_writes", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		d := &intent.Decision{Intent: intent.LogWorkout, Confidence: intent.ConfidenceLow, Args: map[string]string{}}
		out, turn := aiT3bCall(t, f, context.Background(), "今天跑步 30分鐘", d)
		if out != routeDeclined || len(f.workouts.Items) != 0 || len(turn.Replies) != 0 {
			t.Errorf("out=%v workouts=%d replies=%d, want routeDeclined, 0, 0", out, len(f.workouts.Items), len(turn.Replies))
		}
	})
	t.Run("strength_parse_leaves_reply_margin", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		rec := &aiT3bCtxCompleter{inner: f.strength}
		aiT3bWithStrength(f, rec)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		parent, _ := ctx.Deadline()
		aiT3bCall(t, f, ctx, lift, aiT3bHigh(false))
		got := rec.recorded()
		if len(got) != 1 {
			t.Fatalf("strength AI calls with a deadline = %d, want 1", len(got))
		}
		if limit := parent.Add(-4*time.Second + 100*time.Millisecond); got[0].After(limit) {
			t.Errorf("parse deadline %v is later than parent-4s (%v): no reply margin", got[0], limit)
		}
		if len(f.workouts.Items) != 1 {
			t.Errorf("workouts=%d, want 1", len(f.workouts.Items))
		}
	})
	t.Run("slow_strength_parse_still_replies", func(t *testing.T) {
		ref := aiT3bFixture(t, intent.LogWorkout, false, "")
		_, refTurn := aiT3bCall(t, ref, context.Background(), lift, aiT3bHigh(false))
		if aiT3bLastText(refTurn) == "" {
			t.Fatal("control: the reference fixture must reply when the strength AI fails")
		}

		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bWithStrength(f, &aiT3bCtxCompleter{})
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		_, turn := aiT3bCall(t, f, ctx, lift, aiT3bHigh(false))
		if len(turn.Replies) != 1 {
			t.Fatalf("Reply calls = %d, want exactly 1 (a handler-wide timeout would give 0)", len(turn.Replies))
		}
		if got, want := aiT3bLastText(turn), aiT3bLastText(refTurn); got != want {
			t.Errorf("reply = %q, want the AI-failure reply %q", got, want)
		}
	})
	t.Run("clarified_mixed_records_workout", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		text := aiT3bCorpusText(t, "W44")
		out, turn := aiT3bCallClarified(t, f, context.Background(), text, aiT3bHigh(false))
		if out != routeHandled || len(f.workouts.Items) != 1 || len(f.profiles.Items) != 0 {
			t.Fatalf("out=%v workouts=%+v profiles=%+v, want handled, 1 record, no profile", out, f.workouts.Items, f.profiles.Items)
		}
		if w := f.workouts.Items[0]; w.Activity != "跑步" || w.DurationMin != 30 || w.Source != "text" {
			t.Errorf("workout = %+v, want 跑步 30 min from text", w)
		}
		if len(turn.Replies) != 1 || len(turn.Replies[0]) != 1 {
			t.Fatalf("replies = %+v, want exactly one Reply with one message", turn.Replies)
		}
		reply := aiT3bLastText(turn)
		mustContainAll(t, reply, profileNotUpdatedNote)
		mustNotContainAny(t, reply, workoutOrProfileAskMessage, workoutOrProfileSplitMessage)
	})
}

// aiT3bWantRow 語料的 id 與 want_intent.
type aiT3bWantRow struct{ id, intent string }

func aiT3bWantIntents(t *testing.T) []aiT3bWantRow {
	t.Helper()
	raw, err := os.ReadFile(legacyGoldenCorpusFile)
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var rows []struct {
		ID         string `json:"id"`
		WantIntent string `json:"want_intent"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	out := make([]aiT3bWantRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, aiT3bWantRow{id: r.ID, intent: r.WantIntent})
	}
	return out
}

// [F1204-12] 規則 6 的否決只降級、不改道：不寫、不記成另一種東西.
func TestLogWorkoutRouteVetoes(t *testing.T) {
	t.Run("meal_sentence", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		aiT3bSend(t, f, aiT3bCorpusText(t, "W46"))
		if len(f.workouts.Items) != 0 || len(f.meals.Items) != 0 || f.qa.count() != 1 {
			t.Errorf("workouts=%d meals=%d qa=%d, want 0/0/1", len(f.workouts.Items), len(f.meals.Items), f.qa.count())
		}
	})
	t.Run("cardio_plan", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bSend(t, f, "我想跑步 30分鐘")
		if len(f.workouts.Items) != 0 || f.qa.count() != 1 {
			t.Errorf("workouts=%d qa=%d, want 0 and 1", len(f.workouts.Items), f.qa.count())
		}
	})
	t.Run("strength_plan", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		turn := aiT3bSend(t, f, "我想練胸 臥推 50公斤 5下")
		if len(f.workouts.Items) != 0 || aiT3bLastText(turn) == workoutGuideMessage {
			t.Errorf("workouts=%d reply=%q, want 0 writes and not the guide", len(f.workouts.Items), aiT3bLastText(turn))
		}
	})
	t.Run("future_day", func(t *testing.T) {
		const text = "明天跑步 30分鐘"
		on := aiT3bFixture(t, intent.LogWorkout, false, "")
		off := aiT3bOffFixture(t, "")
		gotOn := aiT3bSnapshot(t, on, aiT3bSend(t, on, text))
		gotOff := aiT3bSnapshot(t, off, aiT3bSend(t, off, text))
		if len(on.workouts.Items) != 0 || gotOn != gotOff {
			t.Errorf("AI on %+v vs AI off %+v, want 0 writes and identical outcome", gotOn, gotOff)
		}
	})
}

// aiT3bPair 同一句在兩個夾具各送一次：also_ask=true 的夾具（被測）與 also_ask=false 的參照夾具.
func aiT3bPair(t *testing.T, askText, refText string) (f *legacyGoldenFixture, turn, ref legacyGoldenTurn) {
	t.Helper()
	rf := aiT3bFixture(t, intent.LogWorkout, false, "")
	ref = aiT3bSend(t, rf, refText)
	f = aiT3bFixture(t, intent.LogWorkout, true, "")
	turn = aiT3bSend(t, f, askText)
	return f, turn, ref
}

// aiT3bOneReplyOf 斷言這輪恰一次 Reply、帶 n 則，回傳那些訊息.
func aiT3bOneReplyOf(t *testing.T, turn legacyGoldenTurn, n int) []legacyGoldenMsg {
	t.Helper()
	if len(turn.Replies) != 1 || len(turn.Replies[0]) != n {
		t.Fatalf("replies = %+v, want exactly one Reply API call with %d message(s)", turn.Replies, n)
	}
	return turn.Replies[0]
}

// [F1204-13] 記錄又問：先記再答、同一次 Reply 兩則.
func TestAlsoAskWorkout(t *testing.T) {
	t.Run("recorded_and_answered", func(t *testing.T) {
		f, turn, ref := aiT3bPair(t, aiT3bCorpusText(t, "A8"), "今天跑步 30分鐘")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].Activity != "跑步" || f.workouts.Items[0].DurationMin != 30 || f.qa.count() != 1 {
			t.Fatalf("workouts=%+v qa=%d, want one 跑步 30 min record and 1 answer", f.workouts.Items, f.qa.count())
		}
		msgs := aiT3bOneReplyOf(t, turn, 2)
		refMsgs := ref.Replies[0]
		if msgs[0].Text != refMsgs[len(refMsgs)-1].Text {
			t.Errorf("first message %q, want the record reply verbatim %q", msgs[0].Text, refMsgs[len(refMsgs)-1].Text)
		}
		mustContainAll(t, msgs[1].Text, legacyGoldenQAAnswer)
		if len(msgs[0].QuickReplies) != 0 || fmt.Sprint(msgs[1].QuickReplies) != fmt.Sprint(refMsgs[len(refMsgs)-1].QuickReplies) || len(msgs[1].QuickReplies) == 0 {
			t.Errorf("quick replies first=%v last=%v, want only the last to carry %v", msgs[0].QuickReplies, msgs[1].QuickReplies, refMsgs[len(refMsgs)-1].QuickReplies)
		}
	})
	t.Run("asked_distance_not_recorded", func(t *testing.T) { // [F1223-30]
		f, turn, _ := aiT3bPair(t, "今天跑步30分鐘 再跑10公里會不會太多", "今天跑步 30分鐘")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 30 || f.workouts.Items[0].DistanceKM != 0 || f.qa.count() != 1 {
			t.Fatalf("workouts=%+v qa=%d, want 30 min without distance and 1 answer", f.workouts.Items, f.qa.count())
		}
		mustContainAll(t, aiT3bOneReplyOf(t, turn, 2)[1].Text, legacyGoldenQAAnswer)
	})
	t.Run("strength_also_ask", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, true, wpStrengthSquatAnswer)
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W47"))
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].Source != "ai" {
			t.Fatalf("workouts=%+v, want one ai record", f.workouts.Items)
		}
		msgs := aiT3bOneReplyOf(t, turn, 2)
		mustContainAll(t, msgs[1].Text, legacyGoldenQAAnswer)
	})
	t.Run("also_ask_false", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bSend(t, f, "今天跑步 30分鐘")
		if len(f.workouts.Items) != 1 || f.qa.count() != 0 {
			t.Errorf("workouts=%d qa=%d, want 1 and 0", len(f.workouts.Items), f.qa.count())
		}
	})
	t.Run("budget_19s", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, true, "")
		ctx, cancel := context.WithTimeout(context.Background(), 23*time.Second)
		defer cancel()
		out, turn := aiT3bCall(t, f, ctx, aiT3bCorpusText(t, "A8"), aiT3bHigh(true))
		if out != routeHandled || len(f.workouts.Items) != 1 || f.qa.count() != 0 {
			t.Fatalf("out=%v workouts=%d qa=%d, want handled, 1, 0", out, len(f.workouts.Items), f.qa.count())
		}
		msgs := aiT3bOneReplyOf(t, turn, 2)
		mustContainAll(t, msgs[1].Text, alsoAskLaterText)
	})
	t.Run("ask_followup_not_answered", func(t *testing.T) {
		rows := []struct{ ask, ref, state string }{
			{"我今天深蹲60公斤 消耗多少", aiT3bCorpusText(t, "W13"), string(conversation.TypeStrengthSets)},
			{"慢跑", "慢跑", string(conversation.TypeWorkoutDuration)},
		}
		for _, r := range rows {
			t.Run(r.ask, func(t *testing.T) {
				f, turn, ref := aiT3bPair(t, r.ask, r.ref)
				o := aiT3bSnapshot(t, f, legacyGoldenTurn{})
				if len(f.workouts.Items) != 0 || o.state != r.state || f.qa.count() != 0 {
					t.Errorf("workouts=%d state=%q qa=%d, want 0, %q, 0", len(f.workouts.Items), o.state, f.qa.count(), r.state)
				}
				msgs := aiT3bOneReplyOf(t, turn, 1)
				want := aiT3bLastText(ref)
				if r.state == string(conversation.TypeStrengthSets) {
					want = "「我今天深蹲60公斤 消耗多少」" + strengthSetsAskMessage // 引用的是這一案自己送出的整句
				}
				if msgs[0].Text != want {
					t.Errorf("reply %q, want the plain follow-up %q", msgs[0].Text, want)
				}
			})
		}
	})
	t.Run("not_recorded_still_answered", func(t *testing.T) {
		for _, text := range []string{
			"今天跑步 3000分鐘 消耗多少",
			"今天晚上去公園運動了一個小時 消耗多少",
			"明天跑步 30分鐘 消耗多少",
		} {
			t.Run(text, func(t *testing.T) {
				f, turn, ref := aiT3bPair(t, text, strings.TrimSuffix(text, " 消耗多少"))
				if len(f.workouts.Items) != 0 || f.qa.count() != 1 {
					t.Errorf("workouts=%d qa=%d, want 0 and 1", len(f.workouts.Items), f.qa.count())
				}
				msgs := aiT3bOneReplyOf(t, turn, 2)
				if msgs[0].Text != aiT3bLastText(ref) {
					t.Errorf("first message %q, want the plain reply %q", msgs[0].Text, aiT3bLastText(ref))
				}
				mustContainAll(t, msgs[1].Text, legacyGoldenQAAnswer)
			})
		}
	})
}

// [F1209-08][F1209-09] 非重訓運動句 + 身體資料關鍵字 → 反問（定案 463a596b 第 2 點、decision 72e133d8）：
// AI 路徑經 processEvents 全管線，分類器給定 high 意圖；斷言出卡且零寫入，不靠模型.
// 反問句與按鈕字面值寫在測試裡，不引用產品常數取預期值.
func TestAIMixedSportAsksBack(t *testing.T) {
	const (
		askLiteral  = "這句同時有運動和身體資料，要記哪一個？"
		noteLiteral = "身體資料沒有更新"
	)
	wantNoWrites := func(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn, state string) {
		t.Helper()
		o := f.observe(t, []legacyGoldenTurn{turn})
		if o.WorkoutWrites != 0 || o.MealWrites != 0 || o.ProfileChanged || o.PendingState != state {
			t.Errorf("writes: workouts=%d meals=%d profile=%t state=%q, want no write and state %q", o.WorkoutWrites, o.MealWrites, o.ProfileChanged, o.PendingState, state)
		}
	}
	wantCard := func(t *testing.T, f *legacyGoldenFixture, turn legacyGoldenTurn, text string, buttons map[string]string) {
		t.Helper()
		if got := aiT3bLastText(turn); got != prQuoted(text, askLiteral) {
			t.Errorf("reply = %q, want %q", got, prQuoted(text, askLiteral))
		}
		got := wpProfileButtons(t, f.api)
		if len(got) != len(buttons) {
			t.Errorf("buttons = %v, want %v", got, buttons)
		}
		for k, v := range buttons {
			if got[k] != v {
				t.Errorf("button %q = %q, want %q (all buttons %v)", k, got[k], v, got)
			}
		}
		wantNoWrites(t, f, turn, "intent_clarify") // [F1225-84] AI 路徑的混合卡存狀態.
	}
	wantNotCard := func(t *testing.T, turn legacyGoldenTurn) {
		t.Helper()
		if got := aiT3bLastText(turn); prUnquoted(got) == askLiteral {
			t.Errorf("reply is the mixed-sport card %q, want something else", got)
		}
	}

	t.Run("w44_workout_high", func(t *testing.T) { // U1
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W44"))
		wantCard(t, f, turn, aiT3bCorpusText(t, "W44"), map[string]string{"記成運動": "跑步 30分鐘", "更新身體資料": "體重 70", "取消": "取消"})
		if f.qa.count() != 0 {
			t.Errorf("QA calls = %d, want 0", f.qa.count())
		}
	})
	t.Run("w51_workout_high", func(t *testing.T) { // U2
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W51"))
		wantCard(t, f, turn, aiT3bCorpusText(t, "W51"), map[string]string{"記成運動": "跑步 30分鐘 30歲", "更新身體資料": "身高 175", "取消": "取消"})
	})
	t.Run("profile_route_asks", func(t *testing.T) { // U3：模型回 update_profile high 也走同一道反問，身體資料不得被寫
		f := newLegacyGoldenFixture(t)
		f.h.WithIntent(intent.New(aiT3bIntentCompleter{text: `{"intent":"update_profile","confidence":"high","alt":"","also_ask":false,"args":{"weight_kg":"70"}}`}))
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W44"))
		wantCard(t, f, turn, aiT3bCorpusText(t, "W44"), map[string]string{"記成運動": "跑步 30分鐘", "更新身體資料": "體重 70", "取消": "取消"})
	})
	t.Run("also_ask_no_answer", func(t *testing.T) { // U4
		f := aiT3bFixture(t, intent.LogWorkout, true, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W44"))
		if len(turn.Replies) != 1 || len(turn.Replies[0]) != 1 {
			t.Fatalf("replies = %+v, want exactly one Reply with one message", turn.Replies)
		}
		wantCard(t, f, turn, aiT3bCorpusText(t, "W44"), map[string]string{"記成運動": "跑步 30分鐘", "更新身體資料": "體重 70", "取消": "取消"})
		if f.qa.count() != 0 {
			t.Errorf("QA calls = %d, want 0 (the card must not be merged with an answer)", f.qa.count())
		}
	})
	t.Run("lift_with_weight_recorded", func(t *testing.T) { // U5
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W14"))
		if len(f.workouts.Items) != 1 || len(f.profiles.Items) != 0 {
			t.Errorf("workouts=%d profiles=%+v, want 1 and no profile", len(f.workouts.Items), f.profiles.Items)
		}
		mustContainAll(t, aiT3bLastText(turn), noteLiteral)
		wantNotCard(t, turn)
	})
	t.Run("lift_rows", func(t *testing.T) { // U6
		f := aiT3bFixture(t, intent.LogWorkout, false, wpStrengthSquatAnswer)
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W20"))
		if len(f.workouts.Items) != 1 || len(f.profiles.Items) != 0 {
			t.Errorf("W20 workouts=%d profiles=%+v, want 1 and no profile", len(f.workouts.Items), f.profiles.Items)
		}
		mustContainAll(t, aiT3bLastText(turn), noteLiteral)
		wantNotCard(t, turn)

		g := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn = aiT3bSend(t, g, aiT3bCorpusText(t, "M12"))
		aiT3gExpectAsksSets(t, g, turn, "「深蹲60公斤 體重 70」"+strengthSetsAskMessage)
		wantNotCard(t, turn)
	})
	t.Run("backpack_recorded", func(t *testing.T) { // U7
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W37"))
		if len(f.workouts.Items) != 1 {
			t.Fatalf("workouts=%+v, want 1", f.workouts.Items)
		}
		if w := f.workouts.Items[0]; w.Activity != "快走" || w.DurationMin != 30 || w.Source != "text" { // 解析器把「走路」正規化成「快走」（實測）
			t.Errorf("workout = %+v, want 快走 30 min from text", w)
		}
		if strings.Contains(aiT3bLastText(turn), noteLiteral) {
			t.Errorf("reply %q carries the profile note, want none (no body keyword)", aiT3bLastText(turn))
		}
		wantNotCard(t, turn)
	})
	t.Run("meal_with_weight", func(t *testing.T) { // U8：meal 路由不動
		f := aiT3bFixture(t, intent.LogMeal, false, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W30"))
		if len(f.meals.Items) != 1 {
			t.Errorf("meals=%d, want 1", len(f.meals.Items))
		}
		mustContainAll(t, aiT3bLastText(turn), noteLiteral)
		wantNotCard(t, turn)
	})
	t.Run("meal_sentence_not_asked", func(t *testing.T) { // U9：餐點句先於反問
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, aiT3bCorpusText(t, "W52"))
		if f.qa.count() != 1 {
			t.Errorf("QA calls = %d, want 1", f.qa.count())
		}
		wantNotCard(t, turn)
		wantNoWrites(t, f, turn, "")
	})
	t.Run("future_day_not_asked", func(t *testing.T) { // U10：未來日固定句先於反問
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, "明天跑步 30分鐘 體重 70")
		wantNotCard(t, turn)
		wantNoWrites(t, f, turn, "")
		if got := aiT3bLastText(turn); got != dayFutureMessage {
			t.Errorf("reply = %q, want the future-day fixed sentence %q", got, dayFutureMessage)
		}
	})
	t.Run("plan_not_asked", func(t *testing.T) { // U11：願望句先於反問
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, "我想跑步 30分鐘 體重 70")
		wantNotCard(t, turn)
		wantNoWrites(t, f, turn, "")
		if f.qa.count() != 1 {
			t.Errorf("QA calls = %d, want 1 (declined → Q&A)", f.qa.count())
		}
	})
	t.Run("run_without_body_recorded", func(t *testing.T) { // U14
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		turn := aiT3bSend(t, f, "跑步 30分鐘")
		if len(f.workouts.Items) != 1 {
			t.Errorf("workouts=%d, want 1", len(f.workouts.Items))
		}
		wantNotCard(t, turn)
	})
}

// TestMixedSportGuard [F1211-01] 跑步加身體數值的句子被模型判成別的寫入意圖或低信心時，仍走「記運動還是更新身體資料」反問，0 寫入（定案 463a596b 第 2 點；T5 的 W51、M19）.
func TestMixedSportGuard(t *testing.T) {
	const askLiteral = "這句同時有運動和身體資料，要記哪一個？" // 字面值，不引用產品常數取預期值
	send := func(t *testing.T, text, classify string) (*legacyGoldenFixture, legacyGoldenTurn) {
		t.Helper()
		f := newLegacyGoldenFixture(t)
		f.h.WithIntent(intent.New(aiT3bIntentCompleter{text: classify}))
		return f, aiT3bSend(t, f, text)
	}
	wantNoWrites := func(t *testing.T, f *legacyGoldenFixture) {
		t.Helper()
		if len(f.workouts.Items) != 0 || len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("writes: workouts=%d meals=%d profiles=%d, want none", len(f.workouts.Items), len(f.meals.Items), len(f.profiles.Items))
		}
	}
	wantAsk := func(t *testing.T, text, classify string) map[string]string {
		t.Helper()
		f, turn := send(t, text, classify)
		if got := aiT3bLastText(turn); got != prQuoted(text, askLiteral) {
			t.Errorf("reply = %q, want %q", got, prQuoted(text, askLiteral))
		}
		if f.qa.count() != 0 {
			t.Errorf("QA calls = %d, want 0", f.qa.count())
		}
		wantNoWrites(t, f)
		return wpProfileButtons(t, f.api)
	}
	wantUntouched := func(t *testing.T, text, classify string) {
		t.Helper()
		f, turn := send(t, text, classify)
		if got := aiT3bLastText(turn); got != prQuoted(text, intentClarifyPrompt) {
			t.Errorf("reply = %q, want the generic clarify card %q", got, prQuoted(text, intentClarifyPrompt))
		}
		wantNoWrites(t, f)
	}

	t.Run("w51_meal_low", func(t *testing.T) { // H1：T5 在 9839e38 的實際判定
		got := wantAsk(t, aiT3bCorpusText(t, "W51"), aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false))
		if got["記成運動"] != "跑步 30分鐘 30歲" || got["更新身體資料"] != "身高 175" || got["取消"] != "取消" || len(got) != 3 {
			t.Errorf("buttons = %v", got)
		}
	})
	t.Run("m19_meal_low", func(t *testing.T) { // H2：T5 在 9839e38 的實際判定（一長串表情符號）
		got := wantAsk(t, aiT3bCorpusText(t, "M19"), aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false))
		if got["更新身體資料"] != "體重 70" || got["取消"] != "取消" {
			t.Errorf("buttons = %v", got)
		}
	})
	t.Run("w44_meal_high", func(t *testing.T) { // H3：判成記餐 high 也不得拿跑步去記餐
		wantAsk(t, aiT3bCorpusText(t, "W44"), aiT3aClassify(intent.LogMeal, false, ""))
	})
	t.Run("w44_workout_low", func(t *testing.T) { // H4
		wantAsk(t, aiT3bCorpusText(t, "W44"), aiT3aRawLow(intent.LogWorkout, intent.LogMeal, false))
	})
	t.Run("w44_profile_low", func(t *testing.T) { // H5
		wantAsk(t, aiT3bCorpusText(t, "W44"), `{"intent":"update_profile","confidence":"low","alt":"log_meal","also_ask":false,"args":{"weight_kg":"70"}}`)
	})
	t.Run("w52_meal_untouched", func(t *testing.T) { // H6：三種都有仍出「記成一餐 / 記成運動」
		wantUntouched(t, aiT3bCorpusText(t, "W52"), aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false))
	})
	t.Run("meal_anywhere_untouched", func(t *testing.T) { // H7：吃喝在句中、句尾、沒有空白分隔都算
		for _, text := range []string{"跑步 30分鐘 體重 70 午餐牛肉麵", "跑步30分鐘，體重70，午餐牛肉麵", "跑步30分鐘體重70午餐牛肉麵", "跑步30分鐘 體重70 吃雞胸肉"} {
			wantUntouched(t, text, aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false))
		}
	})
	t.Run("plan_untouched", func(t *testing.T) { // H8
		wantUntouched(t, "打算跑步 30分鐘 體重 70", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false))
	})
	t.Run("question_untouched", func(t *testing.T) { // H9
		wantUntouched(t, "跑步 30分鐘 體重 70 如何", aiT3aRawLow(intent.LogMeal, intent.AskQuestion, false)) // 「如何」不在窄字集，只有本函式的問句條件擋得住
	})
	t.Run("strength_untouched", func(t *testing.T) { // H10：重訓帶體重不反問（定案 463a596b 第 2 點只管非重訓）
		wantUntouched(t, aiT3bCorpusText(t, "W14"), aiT3aRawLow(intent.LogWorkout, intent.LogMeal, false))
	})
	t.Run("read_intent_untouched", func(t *testing.T) { // H11：主意圖是讀類就不碰，即使備選是記餐
		wantUntouched(t, aiT3bCorpusText(t, "W44"), aiT3aRawLow(intent.Chitchat, intent.LogMeal, false))
	})
	t.Run("workout_or_profile_untouched", func(t *testing.T) { // H12：本來就在問「運動還是身體資料」的判定不改寫
		for _, d := range []intent.Decision{
			{Intent: intent.LogWorkout, Confidence: intent.ConfidenceHigh, Alt: intent.LogMeal},
			{Intent: intent.UpdateProfile, Confidence: intent.ConfidenceHigh, Alt: intent.LogMeal},
			{Intent: intent.LogWorkout, Confidence: intent.ConfidenceLow, Alt: intent.UpdateProfile},
			{Intent: intent.UpdateProfile, Confidence: intent.ConfidenceLow, Alt: intent.LogWorkout},
		} {
			got := d
			if forceMixedSportAsk(context.Background(), aiT3bCorpusText(t, "W44"), &got) || got.Intent != d.Intent || got.Confidence != d.Confidence || got.Alt != d.Alt {
				t.Errorf("%+v was rewritten to %+v", d, got)
			}
		}
	})
	t.Run("also_ask_kept", func(t *testing.T) { // H13
		d := &intent.Decision{Intent: intent.LogMeal, Confidence: intent.ConfidenceLow, Alt: intent.LogWorkout, AlsoAsk: true}
		if !forceMixedSportAsk(context.Background(), aiT3bCorpusText(t, "W44"), d) {
			t.Fatal("guard did not fire")
		}
		if d.Intent != intent.LogWorkout || d.Confidence != intent.ConfidenceHigh || d.Alt != "" || !d.AlsoAsk || len(d.Args) != 0 {
			t.Errorf("decision = %+v, want log_workout/high, empty alt and args, also_ask kept", d)
		}
	})
	t.Run("corpus_hits", func(t *testing.T) { // H14：語料只命中跑步帶身體數值的列
		var hits []string
		for _, r := range legacyGoldenLoadCorpus(t) {
			d := &intent.Decision{Intent: intent.LogMeal, Confidence: intent.ConfidenceLow}
			if forceMixedSportAsk(context.Background(), r.Text, d) {
				hits = append(hits, r.ID)
			}
		}
		if got, want := strings.Join(hits, " "), "W44 W51 M17 M18 M19"; got != want {
			t.Errorf("guard hits = %q, want %q", got, want)
		}
	})
}
