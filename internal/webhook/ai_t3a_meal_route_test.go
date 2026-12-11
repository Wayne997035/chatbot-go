package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/storagetest"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// [F1204-10][F1204-11] T3a 餐點類三個意圖（log_meal / add_to_meal / adjust_portion）路由的測試；頂層識別字一律 aiT3a 開頭.

// aiT3aClassify 規格 §2 的契約 JSON；經 intent.New 的真 Parse 產生 Decision.
func aiT3aClassify(name string, alsoAsk bool, args string) string {
	if args == "" {
		args = "{}"
	}
	return fmt.Sprintf(`{"intent":%q,"confidence":"high","alt":"","also_ask":%t,"args":%s}`, name, alsoAsk, args)
}

// aiT3aFixture 記餐 fixture + 真 Parse 的分類器 + 身體資料與運動儲存庫（觀察「profile 不寫」）.
type aiT3aFixture struct {
	*mealFixture
	ic       *intentCompleter
	profiles *storagetest.Profiles
}

func aiT3aNew(t *testing.T, classify string, texts ...string) *aiT3aFixture {
	t.Helper()
	f := &aiT3aFixture{profiles: storagetest.NewProfiles()}
	f.mealFixture, f.ic = newMealIntentFixture(t, classify, texts...)
	f.h.WithFitness(&storagetest.Workouts{}, f.profiles)
	f.qa.answer = assistantAnswer
	return f
}

// sayPipeline 走全管線送一句；前提：這句不是固定指令（裁決 R18）.
func (f *aiT3aFixture) sayPipeline(t *testing.T, text, classify string) {
	t.Helper()
	if isFixedCommand(text) {
		t.Fatalf("premise: %q must not be a fixed command", text)
	}
	f.ic.answer = classify
	f.h.handleTextMessage(context.Background(), "U1", text, "tok")
}

// aiT3aEstimator 包住 mealCompleter：記下每次 Complete 收到的 ctx 期限；block=true 時阻塞到自己的 ctx 結束再回錯.
type aiT3aEstimator struct {
	inner     *mealCompleter
	block     bool
	mu        sync.Mutex
	deadlines []time.Time
}

func (e *aiT3aEstimator) Complete(ctx context.Context, req *ai.Request) ai.Result {
	e.mu.Lock()
	d, _ := ctx.Deadline()
	e.deadlines = append(e.deadlines, d)
	e.mu.Unlock()
	if e.block {
		<-ctx.Done()
		return ai.Result{Errors: []string{"groq(m) timeout"}}
	}
	return e.inner.Complete(ctx, req)
}

func (e *aiT3aEstimator) lastDeadline(t *testing.T) time.Time {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.deadlines) == 0 {
		t.Fatal("estimator was never called")
	}
	return e.deadlines[len(e.deadlines)-1]
}

// aiT3aWrapEstimator 把 fixture 的估算換成會記期限的版本（f.ai.reqs 仍照常記錄）.
func aiT3aWrapEstimator(f *aiT3aFixture, block bool) *aiT3aEstimator {
	e := &aiT3aEstimator{inner: f.ai, block: block}
	f.h.nutrition = nutrition.NewAnalyzer(e)
	return e
}

func aiT3aLogMealDecision(alsoAsk bool) *intent.Decision {
	return &intent.Decision{Intent: intent.LogMeal, Confidence: intent.ConfidenceHigh, AlsoAsk: alsoAsk, Args: map[string]string{}}
}

func aiT3aWantMarginAtMost(t *testing.T, got, parent time.Time) {
	t.Helper()
	// 規格 §4：回覆前一定留 ≥4 秒；容差 100 毫秒.
	if limit := parent.Add(-4*time.Second + 100*time.Millisecond); got.After(limit) {
		t.Errorf("estimate deadline %v is later than parent %v minus 4s (limit %v)", got, parent, limit)
	}
}

func aiT3aWantOneReply(t *testing.T, f *aiT3aFixture) {
	t.Helper()
	if len(f.api.replies) != 1 {
		t.Fatalf("Reply calls = %d, want 1", len(f.api.replies))
	}
}

func TestLogMealRoute(t *testing.T) {
	for _, tc := range []struct {
		id, text string
		note     bool
	}{
		{"W27", "午餐 雞胸肉 200公克", false},
		{"W28", "午餐吃了一公斤草莓", false},
		{"W29", "晚餐吃了50公斤的西瓜", false},
		{"W30", "我體重50公斤 午餐吃了牛肉麵", true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := aiT3aNew(t, aiT3aClassify(intent.LogMeal, false, ""), noodleText)
			f.sayPipeline(t, tc.text, aiT3aClassify(intent.LogMeal, false, ""))
			if len(f.meals.Items) != 1 || len(f.profiles.Items) != 0 {
				t.Fatalf("meals=%d profiles=%d, want 1/0", len(f.meals.Items), len(f.profiles.Items))
			}
			if tc.note {
				aiT3aWantOneReply(t, f)
				if got := aiT2b2Text(aiT2b2Messages(t, f.api.replies[0])[0]); !strings.Contains(got, profileNotUpdatedNote) {
					t.Errorf("reply lacks profileNotUpdatedNote: %q", got)
				}
			}
			if len(f.qa.asked) != 0 {
				t.Errorf("qa = %d, want 0", len(f.qa.asked))
			}
		})
	}

	t.Run("not_narrow_question", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		f.sayPipeline(t, "晚餐吃了便當 呢", aiT3aClassify(intent.LogMeal, false, ""))
		if len(f.meals.Items) != 1 || len(f.qa.asked) != 0 {
			t.Errorf("meals=%d qa=%d, want 1/0", len(f.meals.Items), len(f.qa.asked))
		}
	})

	t.Run("declined_no_meal_repo", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		f.h.mealRepo = nil
		f.sayPipeline(t, "午餐吃了牛肉麵", aiT3aClassify(intent.LogMeal, false, ""))
		if len(f.meals.Items) != 0 || len(f.qa.asked) != 1 || len(f.ai.reqs) != 0 {
			t.Errorf("meals=%d qa=%d estimate=%d, want 0/1/0", len(f.meals.Items), len(f.qa.asked), len(f.ai.reqs))
		}
	})

	t.Run("low_never_writes", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		m := &textMessage{userID: "U1", text: "午餐吃了牛肉麵", replyToken: "tok"}
		for name, call := range map[string]func(*intent.Decision) routeOutcome{
			intent.LogMeal:       func(d *intent.Decision) routeOutcome { return f.h.routeLogMeal(context.Background(), m, d) },
			intent.AddToMeal:     func(d *intent.Decision) routeOutcome { return f.h.routeAddToMeal(context.Background(), m, d) },
			intent.AdjustPortion: func(d *intent.Decision) routeOutcome { return f.h.routeAdjustPortion(context.Background(), m, d) },
		} {
			d := &intent.Decision{Intent: name, Confidence: intent.ConfidenceLow, Args: map[string]string{"food": "一杯珍奶", "portion": "half"}}
			if got := call(d); got != routeDeclined {
				t.Errorf("%s low: got %v, want routeDeclined", name, got)
			}
		}
		if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || len(f.api.replies) != 0 {
			t.Errorf("meals=%d estimate=%d replies=%d, want 0/0/0", len(f.meals.Items), len(f.ai.reqs), len(f.api.replies))
		}
	})

	t.Run("estimate_leaves_reply_margin", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		est := aiT3aWrapEstimator(f, false)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		parent, _ := ctx.Deadline()
		m := &textMessage{userID: "U1", text: "午餐吃了牛肉麵", replyToken: "tok"}
		if got := f.h.routeLogMeal(ctx, m, aiT3aLogMealDecision(false)); got != routeHandled {
			t.Fatalf("outcome = %v, want routeHandled", got)
		}
		aiT3aWantMarginAtMost(t, est.lastDeadline(t), parent)
		if len(f.meals.Items) != 1 {
			t.Errorf("meals = %d, want 1", len(f.meals.Items))
		}
	})

	t.Run("slow_estimate_still_replies", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		aiT3aWrapEstimator(f, true)
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		m := &textMessage{userID: "U1", text: "午餐吃了牛肉麵", replyToken: "tok"}
		f.h.routeLogMeal(ctx, m, aiT3aLogMealDecision(false))
		aiT3aWantOneReply(t, f)
		mustContain(t, f.api.lastReply(t), "目前無法估算")
		if len(f.meals.Items) != 0 {
			t.Errorf("meals = %d, want 0", len(f.meals.Items))
		}
	})
}

func TestAlsoAskMeal(t *testing.T) {
	const askText = "午餐吃了牛肉麵 熱量多少"
	alsoAsk := aiT3aClassify(intent.LogMeal, true, "")

	t.Run("recorded_and_answered", func(t *testing.T) {
		ref := aiT3aNew(t, "", noodleText)
		ref.setNow(t, "2026-03-04 12:30")
		ref.sayPipeline(t, "午餐吃了牛肉麵", aiT3aClassify(intent.LogMeal, false, ""))
		aiT3aWantOneReply(t, ref)
		refMsgs := aiT2b2Messages(t, ref.api.replies[0])

		f := aiT3aNew(t, "", noodleText)
		f.setNow(t, "2026-03-04 12:30")
		f.sayPipeline(t, askText, alsoAsk)
		if len(f.meals.Items) != 1 {
			t.Fatalf("meals = %d, want 1", len(f.meals.Items))
		}
		aiT3aWantOneReply(t, f)
		msgs := aiT2b2Messages(t, f.api.replies[0])
		if len(msgs) != 2 {
			t.Fatalf("messages = %d, want 2", len(msgs))
		}
		if aiT2b2Text(msgs[0]) != aiT2b2Text(refMsgs[0]) {
			t.Errorf("record text differs:\n got %q\nwant %q", aiT2b2Text(msgs[0]), aiT2b2Text(refMsgs[0]))
		}
		if !strings.Contains(aiT2b2Text(msgs[1]), assistantAnswer) {
			t.Errorf("second message %q lacks the answer", aiT2b2Text(msgs[1]))
		}
		if aiT2b2QR(msgs[0]) != "" || aiT2b2QR(msgs[1]) == "" || aiT2b2QR(msgs[1]) != aiT2b2QR(refMsgs[0]) {
			t.Errorf("quickReply must sit on the last message only, with the record set:\n first=%q\n last=%q\n want=%q",
				aiT2b2QR(msgs[0]), aiT2b2QR(msgs[1]), aiT2b2QR(refMsgs[0]))
		}
		if f.ic.count() != 1 || len(f.ai.reqs) != 1 || len(f.qa.asked) != 1 {
			t.Errorf("classify=%d estimate=%d qa=%d, want 1/1/1", f.ic.count(), len(f.ai.reqs), len(f.qa.asked))
		}
		// no_log_meal_button
		if strings.Contains(fmt.Sprint(f.api.replies[0]), "記成一餐") {
			t.Errorf("reply must not carry the 記成一餐 button: %v", f.api.replies[0])
		}
	})

	t.Run("budget_19s", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		ctx, cancel := context.WithTimeout(context.Background(), 23*time.Second)
		defer cancel()
		m := &textMessage{userID: "U1", text: askText, replyToken: "tok"}
		if got := f.h.routeLogMeal(ctx, m, aiT3aLogMealDecision(true)); got != routeHandled {
			t.Fatalf("outcome = %v, want routeHandled", got)
		}
		if len(f.meals.Items) != 1 || len(f.qa.asked) != 0 {
			t.Errorf("meals=%d qa=%d, want 1/0", len(f.meals.Items), len(f.qa.asked))
		}
		aiT3aWantOneReply(t, f)
		mustContain(t, f.api.lastReply(t), alsoAskLaterText)
	})

	t.Run("estimate_failed", func(t *testing.T) {
		f := aiT3aNew(t, "") // 沒有估算答案 = 估算失敗
		f.sayPipeline(t, askText, alsoAsk)
		if len(f.meals.Items) != 0 || len(f.qa.asked) != 0 {
			t.Errorf("meals=%d qa=%d, want 0/0", len(f.meals.Items), len(f.qa.asked))
		}
		aiT3aWantOneReply(t, f)
		mustContain(t, f.api.lastReply(t), "目前無法估算")
	})

	t.Run("plan_sentence_still_answered", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		f.sayPipeline(t, "我想吃牛肉麵 熱量多少", alsoAsk)
		if len(f.meals.Items) != 0 || len(f.qa.asked) != 1 {
			t.Errorf("meals=%d qa=%d, want 0/1", len(f.meals.Items), len(f.qa.asked))
		}
		aiT3aWantOneReply(t, f)
		msgs := aiT2b2Messages(t, f.api.replies[0])
		if len(msgs) != 2 || aiT2b2Text(msgs[0]) != planReply || !strings.Contains(aiT2b2Text(msgs[1]), assistantAnswer) {
			t.Errorf("messages = %v, want [planReply, answer]", msgs)
		}
	})

	t.Run("also_ask_false", func(t *testing.T) {
		f := aiT3aNew(t, "", noodleText)
		f.sayPipeline(t, "午餐吃了牛肉麵", aiT3aClassify(intent.LogMeal, false, ""))
		if len(f.meals.Items) != 1 || len(f.qa.asked) != 0 {
			t.Errorf("meals=%d qa=%d, want 1/0", len(f.meals.Items), len(f.qa.asked))
		}
	})
}

func aiT3aScale(t *testing.T, f *aiT3aFixture) float64 {
	t.Helper()
	if len(f.meals.Items) != 1 {
		t.Fatalf("meals = %d, want 1", len(f.meals.Items))
	}
	return f.meals.Items[0].CurrentScale()
}

func TestAdjustPortionRoute(t *testing.T) {
	logOne := func(t *testing.T) *aiT3aFixture {
		t.Helper()
		f := aiT3aNew(t, "", noodleText)
		f.sayPipeline(t, "午餐吃了牛肉麵", aiT3aClassify(intent.LogMeal, false, ""))
		return f
	}
	adjust := func(portion string) string {
		return aiT3aClassify(intent.AdjustPortion, false, fmt.Sprintf(`{"portion":%q}`, portion))
	}

	t.Run("D5_half", func(t *testing.T) {
		f := logOne(t)
		f.sayPipeline(t, "我只吃了一半", adjust("half"))
		if got := aiT3aScale(t, f); got != 0.5 {
			t.Errorf("scale = %v, want 0.5", got)
		}
		if len(f.qa.asked) != 0 {
			t.Errorf("qa = %d, want 0", len(f.qa.asked))
		}
	})
	t.Run("double", func(t *testing.T) {
		f := logOne(t)
		f.sayPipeline(t, "那碗我其實吃了雙倍", adjust("double"))
		if got := aiT3aScale(t, f); got != 2 || len(f.qa.asked) != 0 {
			t.Errorf("scale=%v qa=%d, want 2/0", got, len(f.qa.asked))
		}
	})
	t.Run("original", func(t *testing.T) {
		f := logOne(t)
		f.sayPipeline(t, "我只吃了一半", adjust("half"))
		f.sayPipeline(t, "剛剛說錯了還是照原樣", adjust("original"))
		if got := aiT3aScale(t, f); got != 1 || len(f.qa.asked) != 0 {
			t.Errorf("scale=%v qa=%d, want 1/0", got, len(f.qa.asked))
		}
	})
	t.Run("large", func(t *testing.T) {
		f := logOne(t)
		f.sayPipeline(t, "那碗其實比較大", adjust("large"))
		if got := aiT3aScale(t, f); got != portionScales[keywordLarge] || len(f.qa.asked) != 0 {
			t.Errorf("scale=%v qa=%d, want %v/0", got, len(f.qa.asked), portionScales[keywordLarge])
		}
	})
	t.Run("missing_portion_declined", func(t *testing.T) {
		f := logOne(t)
		d := &intent.Decision{Intent: intent.AdjustPortion, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}
		m := &textMessage{userID: "U1", text: "調整份量", replyToken: "tok"}
		if got := f.h.routeAdjustPortion(context.Background(), m, d); got != routeDeclined {
			t.Errorf("outcome = %v, want routeDeclined", got)
		}
		if got := aiT3aScale(t, f); got != 1 {
			t.Errorf("scale = %v, want unchanged 1", got)
		}
	})
}

func TestAddToMealRoute(t *testing.T) {
	const eggJSON = `{"is_food":true,"foods":[{"name":"珍珠奶茶","portion":"1杯","calories":450}]}`
	logOne := func(t *testing.T) *aiT3aFixture {
		t.Helper()
		f := aiT3aNew(t, "", noodleText, eggJSON)
		f.sayPipeline(t, "午餐吃了牛肉麵", aiT3aClassify(intent.LogMeal, false, ""))
		return f
	}
	itemCount := func(t *testing.T, f *aiT3aFixture) int {
		t.Helper()
		if len(f.meals.Items) != 1 {
			t.Fatalf("meals = %d, want 1", len(f.meals.Items))
		}
		return len(f.meals.Items[0].Items)
	}

	t.Run("D6", func(t *testing.T) {
		f := logOne(t)
		before := itemCount(t, f)
		f.sayPipeline(t, "再加一杯珍奶", aiT3aClassify(intent.AddToMeal, false, `{"food":"一杯珍奶"}`))
		if got := itemCount(t, f); got != before+1 {
			t.Errorf("items = %d, want %d", got, before+1)
		}
		p := f.ai.last().Prompt
		if !strings.Contains(p, "一杯珍奶") || strings.Contains(p, "再加") {
			t.Errorf("estimate prompt must carry the food argument only: %q", p)
		}
		if len(f.qa.asked) != 0 {
			t.Errorf("qa = %d, want 0", len(f.qa.asked))
		}
	})
	t.Run("missing_food_declined", func(t *testing.T) {
		f := logOne(t)
		before, reqs := itemCount(t, f), len(f.ai.reqs)
		d := &intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}
		m := &textMessage{userID: "U1", text: "加進上一餐", replyToken: "tok"}
		if got := f.h.routeAddToMeal(context.Background(), m, d); got != routeDeclined {
			t.Errorf("outcome = %v, want routeDeclined", got)
		}
		if got := itemCount(t, f); got != before || len(f.ai.reqs) != reqs {
			t.Errorf("items=%d (want %d) estimates=%d (want %d)", got, before, len(f.ai.reqs), reqs)
		}
	})
	t.Run("add_to_meal_estimate_leaves_reply_margin", func(t *testing.T) {
		f := logOne(t)
		before := itemCount(t, f)
		est := aiT3aWrapEstimator(f, false)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		parent, _ := ctx.Deadline()
		d := &intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "一杯珍奶"}}
		m := &textMessage{userID: "U1", text: "再加一杯珍奶", replyToken: "tok"}
		if got := f.h.routeAddToMeal(ctx, m, d); got != routeHandled {
			t.Fatalf("outcome = %v, want routeHandled", got)
		}
		aiT3aWantMarginAtMost(t, est.lastDeadline(t), parent)
		if got := itemCount(t, f); got != before+1 {
			t.Errorf("items = %d, want %d", got, before+1)
		}
	})
}

// aiT3aRawLow 自備低信心分類 JSON：aiT3aClassify 只產 high，低信心與 alt 要自己組.
func aiT3aRawLow(name, alt string, alsoAsk bool) string {
	return fmt.Sprintf(`{"intent":%q,"confidence":"low","alt":%q,"also_ask":%t,"args":{}}`, name, alt, alsoAsk)
}

// TestMealWithBodyGuard [F1209-20] 帶身體資料關鍵字、沒有運動的記餐句由程式保證記餐並附提醒（定案 463a596b 第 1 點、f75c9f6f）.
func TestMealWithBodyGuard(t *testing.T) {
	const w30 = "我體重50公斤 午餐吃了牛肉麵"
	wantMealWithNote := func(t *testing.T, f *aiT3aFixture) {
		t.Helper()
		if len(f.meals.Items) != 1 || len(f.profiles.Items) != 0 {
			t.Fatalf("meals=%d profiles=%d, want 1/0", len(f.meals.Items), len(f.profiles.Items))
		}
		aiT3aWantOneReply(t, f)
		got := fmt.Sprint(f.api.replies[0])
		if !strings.Contains(got, profileNotUpdatedNote) || strings.Contains(got, intentClarifyPrompt) {
			t.Errorf("reply must carry the note and no clarify card: %q", got)
		}
		if len(f.qa.asked) != 0 {
			t.Errorf("qa = %d, want 0", len(f.qa.asked))
		}
		if st, err := f.h.convManager.Get(context.Background(), "U1"); err != nil || st != nil {
			t.Errorf("conversation state = %v (err %v), want none", st, err)
		}
	}
	wantCard := func(t *testing.T, f *aiT3aFixture) {
		t.Helper()
		if len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("meals=%d profiles=%d, want 0/0", len(f.meals.Items), len(f.profiles.Items))
		}
		aiT3aWantOneReply(t, f)
		if got := fmt.Sprint(f.api.replies[0]); !strings.Contains(got, intentClarifyPrompt) {
			t.Errorf("reply lacks the clarify card: %q", got)
		}
	}
	wantAnswered := func(t *testing.T, f *aiT3aFixture) {
		t.Helper()
		if len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 || len(f.qa.asked) != 1 {
			t.Errorf("meals=%d profiles=%d qa=%d, want 0/0/1", len(f.meals.Items), len(f.profiles.Items), len(f.qa.asked))
		}
		for _, r := range f.api.replies {
			if strings.Contains(fmt.Sprint(r), intentClarifyPrompt) {
				t.Errorf("must not show a clarify card: %v", r)
			}
		}
	}
	run := func(t *testing.T, text, classify string) *aiT3aFixture {
		t.Helper()
		f := aiT3aNew(t, classify, noodleText)
		f.sayPipeline(t, text, classify)
		return f
	}

	t.Run("w30_low_alt_workout", func(t *testing.T) { // G1
		wantMealWithNote(t, run(t, w30, aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	t.Run("w30_workout_high", func(t *testing.T) { // G2
		wantMealWithNote(t, run(t, w30, aiT3aClassify(intent.LogWorkout, false, "")))
	})
	t.Run("w30_update_profile_high", func(t *testing.T) { // G3
		wantMealWithNote(t, run(t, w30, aiT3aClassify(intent.UpdateProfile, false, `{"weight_kg":"50"}`)))
	})
	t.Run("w30_workout_low", func(t *testing.T) { // G4
		wantMealWithNote(t, run(t, w30, aiT3aRawLow(intent.LogWorkout, intent.LogMeal, false)))
	})
	t.Run("w30_high", func(t *testing.T) { // G5
		wantMealWithNote(t, run(t, w30, aiT3aClassify(intent.LogMeal, false, "")))
	})
	t.Run("w52_still_asks", func(t *testing.T) { // G6
		wantCard(t, run(t, "體重 70 公斤 吃了牛肉麵 跑步 30分鐘", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	t.Run("w52_workout_high_unchanged", func(t *testing.T) { // G6b
		f := run(t, "體重 70 公斤 吃了牛肉麵 跑步 30分鐘", aiT3aClassify(intent.LogWorkout, false, ""))
		wantAnswered(t, f)
	})
	t.Run("strength_variant_still_asks", func(t *testing.T) { // G7
		wantCard(t, run(t, "我體重50公斤 晚上吃了雞胸肉 深蹲 3組", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	t.Run("w46_no_keyword_untouched", func(t *testing.T) { // G8
		wantCard(t, run(t, "晚上吃了雞胸肉 深蹲 3組", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	t.Run("w29_food_weight_untouched", func(t *testing.T) { // G9
		wantCard(t, run(t, "晚餐吃了50公斤的西瓜", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	t.Run("question_untouched", func(t *testing.T) { // G10
		f := run(t, "我體重50公斤 吃牛肉麵會胖嗎", aiT3aRawLow(intent.LogMeal, intent.AskQuestion, false))
		wantCard(t, f)
		if got := fmt.Sprint(f.api.replies[0]); !strings.Contains(got, clarifyJustAsking) {
			t.Errorf("single-candidate card lacks %q: %q", clarifyJustAsking, got)
		}
	})
	t.Run("plan_untouched", func(t *testing.T) { // G11
		wantCard(t, run(t, "我體重50公斤 午餐打算吃牛肉麵", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	wantNoMeal := func(t *testing.T, text, classify string) {
		t.Helper()
		f := run(t, text, classify)
		if len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("%q: meals=%d profiles=%d, want 0/0", text, len(f.meals.Items), len(f.profiles.Items))
		}
	}
	t.Run("not_eaten_yet_untouched", func(t *testing.T) { // [F1211-02]：還沒到的日子、「預計」都不強制，低信心照舊出反問卡
		for _, text := range []string{"我體重50公斤 明日午餐吃了牛肉麵", "今天體重50公斤 明日午餐吃牛肉麵", "體重 70 晚餐預計吃牛肉麵"} {
			wantCard(t, run(t, text, aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
		}
		wantNoMeal(t, "體重 70 晚餐預計吃牛肉麵", aiT3aClassify(intent.LogMeal, false, "")) // 「預計」與「打算」同等，任何信心都 0 寫入
	})
	t.Run("eaten_still_recorded", func(t *testing.T) { // [F1211-02][F1211-03]：日期字或人在「吃」後面時講的是食物或別件事，照舊記餐，體重不被寫入
		for _, text := range []string{"我體重50公斤 午餐吃了明日葉", "我體重50公斤 午餐吃了牛肉麵 下週要回診", "我體重50公斤 午餐吃了媽媽煮的牛肉麵", "我體重50公斤 午餐和同事吃了牛肉麵", "我體重50公斤 午餐在樓下周邊吃了牛肉麵", "今天體重50公斤 昨天午餐吃了牛肉麵"} {
			wantMealWithNote(t, run(t, text, aiT3aClassify(intent.UpdateProfile, false, `{"weight_kg":"50"}`)))
		}
	})
	t.Run("other_person_untouched", func(t *testing.T) { // [F1211-03]：別人的餐不強制記到發話者名下，低信心照舊出反問卡
		for _, text := range []string{"我弟體重50公斤 午餐吃了牛肉麵", "他體重50公斤 午餐吃了牛肉麵", "朋友體重50公斤 午餐吃了牛肉麵"} {
			wantCard(t, run(t, text, aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
		}
	})
	t.Run("not_person_still_recorded", func(t *testing.T) { // [F1211-03]：含「他」但不是指人的詞不影響記餐
		wantMealWithNote(t, run(t, "我體重50公斤 早餐維他奶 午餐吃了牛肉麵", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
	})
	t.Run("snack_is_food", func(t *testing.T) { // [F1211-05]：點心、宵夜既是餐別也是食物，照舊記餐，體重不被寫入
		for _, text := range []string{"我體重50公斤 吃了點心", "我體重50公斤 吃了宵夜"} {
			wantMealWithNote(t, run(t, text, aiT3aClassify(intent.UpdateProfile, false, `{"weight_kg":"50"}`)))
		}
	})
	t.Run("model_doubt_kept", func(t *testing.T) { // [F1211-04]：模型低信心且懷疑是問句 / 閒聊 / 改紀錄時不蓋掉，出反問卡
		wantCard(t, run(t, "體重 70 晚餐吃牛肉麵還是沙拉", aiT3aRawLow(intent.LogMeal, intent.AskQuestion, false)))
		wantCard(t, run(t, w30, aiT3aRawLow(intent.LogMeal, intent.Chitchat, false)))
		wantCard(t, run(t, "體重 70 午餐改成牛肉麵", aiT3aRawLow(intent.LogMeal, intent.EditRecord, false)))
	})
	t.Run("question_tail_untouched", func(t *testing.T) { // [F1211-04]：句尾的「呢」「？」會被剝掉，要對原文判問句
		wantCard(t, run(t, "我體重 70 晚餐吃牛肉麵呢", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)))
		wantCard(t, run(t, "體重 70 晚餐吃牛肉麵？", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, true)))
	})
	t.Run("weigh_in_at_meal_time", func(t *testing.T) { // [F1211-05]：只帶餐別時間的量體重句照模型判定寫體重，不記餐、不花估算
		for text, kg := range map[string]float64{
			"早餐前體重 65": 65, "晚餐後 體重 70": 70, "吃完晚餐 體重 70": 70, "剛吃飽 體重 70": 70, "體重 70 晚餐沒吃": 70, "吃完晚餐後量體重 70": 70,
		} {
			f := run(t, text, aiT3aClassify(intent.UpdateProfile, false, fmt.Sprintf(`{"weight_kg":"%g"}`, kg)))
			if len(f.profiles.Items) != 1 || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
				t.Errorf("%q: profiles=%d meals=%d estimates=%d, want 1/0/0", text, len(f.profiles.Items), len(f.meals.Items), len(f.ai.reqs))
				continue
			}
			for _, p := range f.profiles.Items {
				if p.WeightKG != kg {
					t.Errorf("%q: weight = %v, want %v", text, p.WeightKG, kg)
				}
			}
		}
	})
	t.Run("other_intent_untouched", func(t *testing.T) { // G12
		wantAnswered(t, run(t, w30, aiT3aClassify(intent.Chitchat, false, "")))
	})
	t.Run("also_ask_kept", func(t *testing.T) { // G13
		f := run(t, w30, aiT3aRawLow(intent.LogMeal, "", true))
		if len(f.meals.Items) != 1 || len(f.qa.asked) != 1 || len(f.profiles.Items) != 0 {
			t.Fatalf("meals=%d qa=%d profiles=%d, want 1/1/0", len(f.meals.Items), len(f.qa.asked), len(f.profiles.Items))
		}
		aiT3aWantOneReply(t, f)
		if got := fmt.Sprint(f.api.replies[0]); !strings.Contains(got, profileNotUpdatedNote) {
			t.Errorf("reply lacks the note: %q", got)
		}
	})
	t.Run("no_meal_repo_declined", func(t *testing.T) { // G14
		classify := aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)
		f := aiT3aNew(t, classify, noodleText)
		f.h.mealRepo = nil
		f.sayPipeline(t, w30, classify)
		wantAnswered(t, f)
	})
	t.Run("corpus_hits_only_w30", func(t *testing.T) { // G15
		raw, err := os.ReadFile("../intent/testdata/corpus.json")
		if err != nil {
			t.Fatalf("read corpus: %v", err)
		}
		var rows []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatalf("parse corpus: %v", err)
		}
		if len(rows) != 171 {
			t.Fatalf("corpus rows = %d, want 171", len(rows))
		}
		h := &WebhookHandler{}
		var hits []string
		for _, r := range rows {
			d := &intent.Decision{Intent: intent.LogMeal, Confidence: intent.ConfidenceLow, Args: map[string]string{}}
			if h.forceMealWithBody(context.Background(), r.Text, d) {
				hits = append(hits, r.ID)
			}
		}
		if len(hits) != 1 || hits[0] != "W30" {
			t.Errorf("guard hits = %v, want [W30]", hits)
		}
	})
}
