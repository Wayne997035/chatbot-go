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
	"slices"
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

// TestMealWithBodyGuard [F1209-20][F1211-11] 一句同時有身體資料和吃的：模型高信心判記餐就照記並附提醒，其他都多問一句，按鈕按下去用原句處理.
func TestMealWithBodyGuard(t *testing.T) {
	const (
		w30        = "我體重50公斤 午餐吃了牛肉麵"
		askLiteral = "這句同時有吃的和身體資料，要記哪一個？" // 字面值，不引用產品常數取預期值
	)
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
	// [F1214-11] first = 排第一顆的按鈕：模型判 update_profile 排「更新身體資料」，其餘排「記成一餐」，兩種順序各自釘住.
	wantAsk := func(t *testing.T, f *aiT3aFixture, text, first string) {
		t.Helper()
		if len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 || len(f.ai.reqs) != 0 || len(f.qa.asked) != 0 {
			t.Errorf("meals=%d profiles=%d estimates=%d qa=%d, want all 0", len(f.meals.Items), len(f.profiles.Items), len(f.ai.reqs), len(f.qa.asked))
		}
		aiT3aWantOneReply(t, f)
		if got, want := lastMessage(t, f.api)["text"], prQuoted(text, askLiteral); got != want {
			t.Errorf("card text = %q, want %q", got, want)
		}
		got := quickReplyTexts(t, f.api) // 排第一顆的是唯一帶著模型數值的那顆：模型判 update_profile 排「更新身體資料」，其餘排「記成一餐」
		want := []string{"記成一餐", "更新身體資料", "兩個都記", "取消"}
		if first == "更新身體資料" {
			want = []string{"更新身體資料", "記成一餐", "兩個都記", "取消"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("buttons = %v, want %v", got, want)
		}
	}
	wantAnswered := func(t *testing.T, f *aiT3aFixture) {
		t.Helper()
		if len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 || len(f.qa.asked) != 1 {
			t.Errorf("meals=%d profiles=%d qa=%d, want 0/0/1", len(f.meals.Items), len(f.profiles.Items), len(f.qa.asked))
		}
		for _, r := range f.api.replies {
			if strings.Contains(fmt.Sprint(r), intentClarifyPrompt) || strings.Contains(fmt.Sprint(r), askLiteral) {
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

	t.Run("w30_asks_unless_sure_it_is_a_meal", func(t *testing.T) {
		for name, c := range map[string]struct{ classify, first string }{
			"meal low, alt workout": {aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false), "記成一餐"}, // T5 在 9839e38 的實際判定
			"meal low, no alt":      {aiT3aRawLow(intent.LogMeal, "", false), "記成一餐"},
			"meal low, also ask":    {aiT3aRawLow(intent.LogMeal, "", true), "記成一餐"},
			"workout low, alt meal": {aiT3aRawLow(intent.LogWorkout, intent.LogMeal, false), "記成一餐"},
			"profile low, alt meal": {`{"intent":"update_profile","confidence":"low","alt":"log_meal","also_ask":false,"args":{"weight_kg":"50"}}`, "更新身體資料"},
			"workout high":          {aiT3aClassify(intent.LogWorkout, false, ""), "記成一餐"},
			"profile high":          {aiT3aClassify(intent.UpdateProfile, false, `{"weight_kg":"50"}`), "更新身體資料"},
		} {
			t.Run(name, func(t *testing.T) { wantAsk(t, run(t, w30, c.classify), w30, c.first) })
		}
	})
	// 按鈕按下去：不再叫分類 AI，用原句與原數值處理.
	tap := func(t *testing.T, label string) *aiT3aFixture {
		t.Helper()
		f := run(t, w30, aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false))
		before := f.ic.count()
		f.h.handleTextMessage(context.Background(), "U1", label, "tok")
		if f.ic.count() != before || len(f.api.replies) != 2 || len(f.qa.asked) != 0 {
			t.Errorf("%s: classifier calls +%d, replies=%d, qa=%d, want +0/2/0", label, f.ic.count()-before, len(f.api.replies), len(f.qa.asked))
		}
		return f
	}
	t.Run("tap_meal_records_the_original_sentence", func(t *testing.T) {
		f := tap(t, "記成一餐")
		if len(f.meals.Items) != 1 || len(f.profiles.Items) != 0 || len(f.ai.reqs) != 1 {
			t.Fatalf("meals=%d profiles=%d estimates=%d, want 1/0/1", len(f.meals.Items), len(f.profiles.Items), len(f.ai.reqs))
		}
		if got := fmt.Sprint(lastMessage(t, f.api)["text"]); !strings.Contains(f.ai.reqs[0].Prompt, w30) || !strings.Contains(got, profileNotUpdatedNote) {
			t.Errorf("the estimate must get the original sentence and the reply must carry the note: %q", got)
		}
	})
	t.Run("tap_profile_writes_the_original_weight", func(t *testing.T) { // [F1211-12]
		f := tap(t, "更新身體資料")
		if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || f.profiles.Items["U1"].WeightKG != 50 {
			t.Errorf("meals=%d estimates=%d profile=%+v, want 0/0 and weight 50", len(f.meals.Items), len(f.ai.reqs), f.profiles.Items["U1"])
		}
	})
	// [F1211-13]：模型抓到的數值就是按鈕要寫的數值，不從原句重讀（審查 SE56-10 的例句）.
	tapProfile := func(t *testing.T, text, classify, first string) *aiT3aFixture {
		t.Helper()
		f := run(t, text, classify)
		wantAsk(t, f, text, first)
		f.h.handleTextMessage(context.Background(), "U1", "更新身體資料", "tok")
		if len(f.api.replies) != 2 || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || len(f.qa.asked) != 0 {
			t.Errorf("%q: replies=%d meals=%d estimates=%d qa=%d, want 2/0/0/0", text, len(f.api.replies), len(f.meals.Items), len(f.ai.reqs), len(f.qa.asked))
		}
		return f
	}
	t.Run("tap_profile_writes_the_model_values", func(t *testing.T) {
		for _, c := range []struct {
			text, args string
			kg         float64
			age        int
		}{
			{"我弟體重 50 我體重 65 午餐吃了牛肉麵", `{"weight_kg":"65"}`, 65, 0},
			{"昨天體重 66 今天體重 65 午餐吃了沙拉", `{"weight_kg":"65"}`, 65, 0},
			{"目標體重60 目前體重65 午餐吃了沙拉", `{"weight_kg":"65"}`, 65, 0},
			{"體重不是70 是65 午餐吃了沙拉", `{"weight_kg":"65"}`, 65, 0},
			{"我女 25歲 體重50公斤 午餐吃了牛肉麵", `{"weight_kg":"50","age":"25"}`, 50, 25},
		} {
			f := tapProfile(t, c.text, aiT3aClassify(intent.UpdateProfile, false, c.args), "更新身體資料")
			if p := f.profiles.Items["U1"]; p.WeightKG != c.kg || p.Age != c.age {
				t.Errorf("%q: profile=%+v, want weight %v age %d", c.text, p, c.kg, c.age)
			}
		}
	})
	t.Run("tap_profile_unclear_number_is_not_written", func(t *testing.T) { // 模型沒給數值、原句又有不只一個可能的數字：不猜，請使用者直接傳
		for _, text := range []string{"我弟體重 50 我體重 65 午餐吃了牛肉麵", "昨天體重 66 今天 65 午餐吃了沙拉", "體重不是70 是65 午餐吃了沙拉"} {
			f := tapProfile(t, text, aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false), "記成一餐")
			if got := lastMessage(t, f.api)["text"]; len(f.profiles.Items) != 0 || got != "我看不出要更新成多少，請直接傳，例如「體重 65」" {
				t.Errorf("%q: profiles=%+v reply=%q, want no write and the fixed guide", text, f.profiles.Items, got)
			}
		}
	})
	t.Run("tap_cancel_writes_nothing", func(t *testing.T) {
		if f := tap(t, "取消"); len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("meals=%d profiles=%d, want 0/0", len(f.meals.Items), len(f.profiles.Items))
		}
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
	t.Run("plan_records_nothing", func(t *testing.T) { // G11：還沒吃的不會直接記；[F1211-02]「預計」與「打算」同等
		wantAsk(t, run(t, "我體重50公斤 午餐打算吃牛肉麵", aiT3aRawLow(intent.LogMeal, intent.LogWorkout, false)), "我體重50公斤 午餐打算吃牛肉麵", "記成一餐")
		f := run(t, "體重 70 晚餐預計吃牛肉麵", aiT3aClassify(intent.LogMeal, false, ""))
		if len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("meals=%d profiles=%d, want 0/0", len(f.meals.Items), len(f.profiles.Items))
		}
	})
	t.Run("food_and_weight_asks_instead_of_guessing", func(t *testing.T) { // 模型要直接改體重，但句子寫了吃的：不管是誰吃的、哪天吃的，都先問
		for _, text := range []string{
			"我體重50公斤 午餐吃了明日葉", "今天體重50公斤 昨天午餐吃了牛肉麵", "我體重50公斤 吃了點心", "午餐吃了牛肉麵 我體重50公斤", "我體重50公斤,午餐吃了牛肉麵 晚餐沒吃",
			"體重 50 午餐牛肉麵", "體重 50 早餐：蛋餅", "體重 50 早餐 蛋餅", "體重 50 宵夜 鹹酥雞",
			"他體重50公斤 午餐吃了牛肉麵", "我外婆體重50公斤 午餐吃了牛肉麵", "我體重50公斤 明日午餐吃了牛肉麵", "我體重50公斤 午餐吃了牛肉麵 我弟吃了蛋糕",
			"我女 25歲 體重50公斤 午餐吃了牛肉麵", "體重 50 晚餐吃牛肉麵行不行", "體重 50 午餐改成牛肉麵",
			"吃了早餐店的蛋餅 體重 50", "吃了午餐肉 體重 50", "體重 50 早餐前吃了蛋餅", "我體重50公斤 沒吃早餐就吃了牛肉麵", "我體重50公斤 吃完晚餐又吃了蛋糕",
			"午餐吃了很辣的麵 體重 50", "吃了不辣的火鍋 體重 50", "晚餐吃了不錯的火鍋 體重 50", "午餐吃了太多麵 體重 50",
			"體重 50 宵夜鹹酥雞", "體重 50 沒吃早餐 午餐吃了便當",
		} {
			t.Run(text, func(t *testing.T) {
				wantAsk(t, run(t, text, aiT3aClassify(intent.UpdateProfile, false, `{"weight_kg":"50"}`)), text, "更新身體資料")
			})
		}
	})
	t.Run("sure_meal_is_recorded_without_asking", func(t *testing.T) {
		wantMealWithNote(t, run(t, "我體重50公斤 和朋友午餐吃了牛肉麵", aiT3aClassify(intent.LogMeal, false, "")))
	})
	t.Run("model_doubt_kept", func(t *testing.T) { // [F1211-04]：備選是問句 / 閒聊 / 改紀錄，照舊出帶「只是問問」的卡
		for _, alt := range []string{intent.AskQuestion, intent.Chitchat} {
			f := run(t, w30, aiT3aRawLow(intent.LogMeal, alt, false))
			wantCard(t, f)
			if got := quickReplyTexts(t, f.api); !slices.Equal(got, []string{"記成一餐", "只是問問", "取消"}) {
				t.Errorf("alt %s: buttons = %v", alt, got)
			}
		}
		wantCard(t, run(t, "體重 70 午餐改成牛肉麵", aiT3aRawLow(intent.LogMeal, intent.EditRecord, false)))
	})
	t.Run("question_tail_untouched", func(t *testing.T) { // [F1211-04]：句尾的「呢」「？」會被 mealRoutable 剝掉，要對原文判問句
		for _, text := range []string{"我體重 70 晚餐吃牛肉麵呢", "體重 70 晚餐吃牛肉麵？"} {
			f := run(t, text, aiT3aRawLow(intent.LogMeal, "", false))
			wantCard(t, f)
			if got := quickReplyTexts(t, f.api); !slices.Equal(got, []string{"記成一餐", "只是問問", "取消"}) {
				t.Errorf("%q: buttons = %v", text, got)
			}
		}
	})
	t.Run("weigh_in_is_not_asked", func(t *testing.T) { // [F1214-09][F1214-10] 只帶餐別時間的量體重句照模型判定寫體重：不問、不記餐、不花估算
		for _, text := range []string{
			"早餐前體重 65", "早餐前體重 65 空腹", "早餐前空腹體重 65", "早餐 空腹 體重 65", "早餐 體重 65 空腹", "體重 65 早餐還沒吃", "晚餐後 體重 65", "晚餐後 體重 65 有點胖", "吃完晚餐 體重 65", "吃完晚餐馬上量 體重 65",
			"剛吃飽 體重 65", "體重 65 晚餐沒吃", "體重 65 午餐吃太多", "體重 65 午餐吃了很多", "體重 65 午餐不吃", "晚餐吃很少 體重 65", "吃飽後量 體重 65", "吃了早餐後體重 65", "體重 65 吃了早餐", "我吃了早餐就去量 體重 65", "午餐時間 體重 65", "晚餐後秤重 體重 65", "體重 65 晚餐打算吃牛肉麵",
			"體重 65 吃宵夜前", "體重 65 吃了宵夜前", "體重 65 午餐沒吃牛肉麵", "吃了宵夜後量體重 65", "吃了點心後量體重 65", "下午茶時量體重 65",
			"吃了消夜後量體重 65", "吃了下午茶後量體重 65", "體重 65 吃了下午茶時",
		} {
			f := run(t, text, aiT3aClassify(intent.UpdateProfile, false, `{"weight_kg":"65"}`))
			if f.profiles.Items["U1"].WeightKG != 65 || len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
				t.Errorf("%q: profile=%+v meals=%d estimates=%d, want weight 65 and 0/0", text, f.profiles.Items["U1"], len(f.meals.Items), len(f.ai.reqs))
			}
		}
	})
	t.Run("other_intent_untouched", func(t *testing.T) { // G12
		wantAnswered(t, run(t, w30, aiT3aClassify(intent.Chitchat, false, "")))
	})
	t.Run("no_meal_repo_declined", func(t *testing.T) { // G14
		classify := aiT3aClassify(intent.LogMeal, false, "")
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
		if len(rows) != 211 { // [F1215-67] 加 AW1、AW2；[F1221-18] 加 WK1–WK14；再加 MX1–MX4；[F1223-14] 加 EQ1–EQ10、MX5–MX7；[F1224-42] 加 EQ11
			t.Fatalf("corpus rows = %d, want 211", len(rows))
		}
		h := &WebhookHandler{}
		var hits []string
		for _, r := range rows {
			d := &intent.Decision{Intent: intent.LogMeal, Confidence: intent.ConfidenceLow, Args: map[string]string{}}
			if h.askMealOrProfile(context.Background(), r.Text, d) {
				hits = append(hits, r.ID)
			}
		}
		if len(hits) != 1 || hits[0] != "W30" {
			t.Errorf("guard hits = %v, want [W30]", hits)
		}
	})
}
