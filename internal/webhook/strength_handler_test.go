package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"chatbot-go/internal/storage/storagetest"
	"chatbot-go/internal/weather"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// 重訓 AI 的測試設備：只有「AI 的模型呼叫」是假的（fakeStrengthCompleter），解析器、路由、寫入與回覆都是真的實作.

// strengthSample 使用者實際傳來的重訓句（含 \n\n）.
const strengthSample = "五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式 30秒撐住"

// strengthSampleAnswer 樣本的 AI 回答：2 + 3 + 2×2（每側）= 9 組、棒式 30 秒 → 9.5 分鐘、48 大卡（60 公斤）.
const strengthSampleAnswer = `{"kind":"strength","exercises":[` +
	`{"name":"啞鈴上舉過肩","sets":2,"reps":10,"weight_kg":5},` +
	`{"name":"啞鈴過肩推舉","sets":3,"reps":10,"weight_kg":5},` +
	`{"name":"划船","sets":2,"reps":10,"each_side":true},` +
	`{"name":"棒式","seconds":30}],"total_minutes":0,"comment":"今天練到肩膀與核心，整體量適中，下次可以逐步加重。"}`

// fakeStrengthCompleter 排好答案的假模型：依序取答案，剩最後一個時重複使用；沒有答案 = 一律失敗.
type fakeStrengthCompleter struct {
	mu      sync.Mutex
	answers []string
	calls   int
}

func (c *fakeStrengthCompleter) Complete(_ context.Context, req *ai.Request) ai.Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if len(c.answers) == 0 {
		return ai.Result{Errors: []string{"fake strength: no answer"}}
	}
	answer := c.answers[0]
	if len(c.answers) > 1 {
		c.answers = c.answers[1:]
	}
	if req.Accept != nil && !req.Accept(answer) {
		return ai.Result{Errors: []string{"fake strength: answer rejected"}}
	}
	return ai.Result{Text: answer, Provider: "fake", Attempts: 1}
}

func (c *fakeStrengthCompleter) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type strengthFixture struct {
	h        *WebhookHandler
	api      *lineAPI
	workouts *storagetest.Workouts
	profiles *storagetest.Profiles
	fake     *fakeStrengthCompleter
	qa       *qaCompleter
	mu       sync.Mutex
	now      time.Time
}

// newStrengthFixture 沒有給答案 = 重訓 AI 一律失敗；記餐停用（stepMeal 直接 false）；問答是假的 qaCompleter.
func newStrengthFixture(t *testing.T, answers ...string) *strengthFixture {
	t.Helper()
	f := &strengthFixture{
		api:      newLineAPI(t, jpegHeader),
		workouts: &storagetest.Workouts{},
		profiles: storagetest.NewProfiles(),
		fake:     &fakeStrengthCompleter{answers: answers},
		qa:       &qaCompleter{answer: assistantAnswer},
		now:      time.Date(2026, 12, 3, 10, 0, 0, 0, nutrition.Taipei),
	}
	f.h = NewWebhookHandler(f.api.client, newFakeUserRepo(), weather.NewLookup(&emptyWeatherRepo{}, nil, 60), nil, conversation.NewMemoryManager()).
		WithNutrition(nil, &storagetest.Meals{}, nil).
		WithFitness(f.workouts, f.profiles).
		WithAssistant(assistant.New(&assistant.Config{Completer: f.qa}), nil).
		WithStrength(fitness.NewStrengthParser(f.fake))
	f.h.clock = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.now
	}
	return f
}

func (f *strengthFixture) setNow(t time.Time) {
	f.mu.Lock()
	f.now = t
	f.mu.Unlock()
}

// send 以 LINE webhook 事件送一則文字（走 processEvents），回傳最後一則回覆的文字；沒有新回覆就 fatal.
func (f *strengthFixture) send(t *testing.T, text string) string {
	t.Helper()
	before := len(f.api.replies)
	f.h.processEvents(context.Background(), webhookBody(t, textEvent(fromUser, text)))
	if len(f.api.replies) == before {
		t.Fatalf("no reply to %q", text)
	}
	return replyTextOf(t, f.api.lastReply(t))
}

// oneWorkout 斷言恰有一筆運動紀錄並回傳它.
func (f *strengthFixture) oneWorkout(t *testing.T) workout.Workout {
	t.Helper()
	if len(f.workouts.Items) != 1 {
		t.Fatalf("workouts = %+v, want exactly 1", f.workouts.Items)
	}
	return f.workouts.Items[0]
}

func mustContainAll(t *testing.T, reply string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(reply, w) {
			t.Errorf("reply missing %q: %s", w, reply)
		}
	}
}

func mustNotContainAny(t *testing.T, reply string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(reply, n) {
			t.Errorf("reply must not contain %q: %s", n, reply)
		}
	}
}

// [F1203-06] AC-09 端到端：樣本原句從 processEvents 進來，AI 回 4 個動作 → 一筆重訓 9.5 分、48 大卡、有明細與評價，不回教學句.
func TestStrengthSampleEndToEndViaProcessEvents(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)

	reply := f.send(t, strengthSample)

	w := f.oneWorkout(t)
	if w.Activity != "重訓" || w.DurationMin != 9.5 || w.Calories != 48 || w.Source != workout.SourceAI || len(w.Details) != 4 {
		t.Errorf("workout = %+v, want 重訓 9.5 分 48 大卡 Source=ai Details=4", w)
	}
	mustContainAll(t, reply, "已記錄：重訓 9.5 分鐘", "依組數估算", "💬")
	mustNotContainAny(t, reply, "可以這樣記")
	if reply == workoutGuideMessage {
		t.Errorf("must not be the teaching sentence: %s", reply)
	}
	if n := f.fake.callCount(); n != 1 {
		t.Errorf("strength completer calls = %d, want 1", n)
	}
}

// [F1203-06] AC-10 AI 失敗：依組數數記 9.5 分鐘、沒有明細與評價，回覆講實話.
func TestStrengthFallbackWhenAIFails(t *testing.T) {
	f := newStrengthFixture(t)

	reply := f.send(t, strengthSample)

	w := f.oneWorkout(t)
	if w.Activity != "重訓" || w.DurationMin != 9.5 || w.Calories != 48 || w.Source != workout.SourceText || len(w.Details) != 0 {
		t.Errorf("workout = %+v, want 重訓 9.5 分 48 大卡 Source=text Details=0", w)
	}
	mustContainAll(t, reply, "AI 暫時無法分析，先依組數記 9.5 分鐘", "依組數估算")
	mustNotContainAny(t, reply, "💬", "可以這樣記")
	if n := f.fake.callCount(); n != 1 {
		t.Errorf("strength completer calls = %d, want 1 attempt", n)
	}
}

// [F1203-06] AC-11 每人每天（台灣日）最多 20 次：第 20 次仍叫 AI，第 21 次走退路，換日後恢復.
func TestStrengthDailyLimit20(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)
	for i := 1; i <= 20; i++ {
		f.send(t, strengthSample)
		if n := f.fake.callCount(); n != i {
			t.Fatalf("after message %d completer calls = %d, want %d (the 20th must still call AI)", i, n, i)
		}
	}

	reply := f.send(t, strengthSample)

	if n := f.fake.callCount(); n != 20 {
		t.Errorf("message 21 must not call AI: calls = %d, want 20", n)
	}
	last := f.workouts.Items[len(f.workouts.Items)-1]
	if len(f.workouts.Items) != 21 || last.Source != workout.SourceText || last.DurationMin != 9.5 {
		t.Errorf("message 21 must be recorded by the fallback: n=%d last=%+v", len(f.workouts.Items), last)
	}
	mustContainAll(t, reply, "AI 暫時無法分析，先依組數記 9.5 分鐘")

	f.setNow(f.now.Add(24 * time.Hour))
	f.send(t, strengthSample)
	if n := f.fake.callCount(); n != 21 {
		t.Errorf("after the Taipei day changes the AI must be called again: calls = %d, want 21", n)
	}
}

// [F1203-06] AC-12 這則訊息的 AI 額度（問答前 2 次）用完：不叫 AI、也不先扣每日計數.
func TestStrengthSkipsWhenBudgetSpent(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)
	ctx := ai.EnsureBudget(context.Background())
	for i := 0; i < ai.PreFinalCalls; i++ {
		if !ai.Take(ctx, false) {
			t.Fatalf("precondition: pre-final call %d must be available", i+1)
		}
	}
	if ai.CanSpend(ctx, false) {
		t.Fatal("precondition: the pre-final calls must be spent")
	}

	f.h.handleTextMessage(ctx, "U1", strengthSample, "tok")

	if n := f.fake.callCount(); n != 0 {
		t.Errorf("completer calls = %d, want 0 when the budget is spent", n)
	}
	w := f.oneWorkout(t)
	if w.Source != workout.SourceText || w.DurationMin != 9.5 {
		t.Errorf("workout = %+v, want the fallback record (text, 9.5)", w)
	}
	// 每日計數沒被白扣：之後 20 則仍可呼叫 AI，第 21 則才被擋.
	for i := 1; i <= 20; i++ {
		f.send(t, strengthSample)
	}
	if n := f.fake.callCount(); n != 20 {
		t.Errorf("calls after 20 later messages = %d, want 20 (the spent message must not consume the daily count)", n)
	}
}

// [F1203-06] AC-18 使用者寫了總時間：照寫的記、不標依組數估算、動作行與評價照給.
func TestStrengthUsesUserWrittenTotalMinutes(t *testing.T) {
	tests := []struct {
		name, text, answer, wantLine string
	}{
		{
			"dumbbell squat", "啞鈴深蹲 3組10下 共30分鐘",
			`{"kind":"strength","exercises":[{"name":"啞鈴深蹲","sets":3,"reps":10}],"total_minutes":30,"comment":"下肢練得扎實。"}`, "啞鈴深蹲",
		},
		{
			"plank minutes", "棒式 30 分鐘",
			`{"kind":"strength","exercises":[{"name":"棒式","seconds":1800}],"total_minutes":30,"comment":"核心耐力很好。"}`, "棒式",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t, tt.answer)

			reply := f.send(t, tt.text)

			w := f.oneWorkout(t)
			if w.Activity != "重訓" || w.DurationMin != 30 || w.Calories != 150 || w.Source != workout.SourceAI {
				t.Errorf("workout = %+v, want 重訓 30 分 150 大卡 Source=ai (not the 3-minute set estimate)", w)
			}
			mustContainAll(t, reply, "已記錄：重訓 30 分鐘", tt.wantLine, "💬")
			mustNotContainAny(t, reply, "依組數估算")
		})
	}
}

// [F1203-06] AC-26 「每組休息1分鐘」的 1 分鐘不是總時間：total_minutes 為 0 就照組數估 3 分鐘.
func TestStrengthRestMinutesAreNotTotalTime(t *testing.T) {
	f := newStrengthFixture(t, `{"kind":"strength","exercises":[{"name":"深蹲","sets":3,"reps":10}],"total_minutes":0,"comment":"腿部練得不錯。"}`)

	reply := f.send(t, "深蹲 3組10下 每組休息1分鐘")

	w := f.oneWorkout(t)
	if w.DurationMin != 3 || w.Source != workout.SourceAI {
		t.Errorf("workout = %+v, want 3 minutes (3 sets x 1), never the 1 rest minute", w)
	}
	mustContainAll(t, reply, "依組數估算")
}

// [F1203-10] AC-24 AI 停用（WithStrength(nil)）：不 panic、AI 0 次、走組數退路，不回教學句.
func TestStrengthNilParserFallsBack(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)
	f.h.WithStrength(nil)

	reply := f.send(t, strengthSample)

	w := f.oneWorkout(t)
	if w.Activity != "重訓" || w.DurationMin != 9.5 || w.Source != workout.SourceText {
		t.Errorf("workout = %+v, want 重訓 9.5 分 Source=text", w)
	}
	if n := f.fake.callCount(); n != 0 {
		t.Errorf("completer calls = %d, want 0 without a parser", n)
	}
	mustNotContainAny(t, reply, "可以這樣記")
}

// [F1203-06] 退路也超出範圍（101 組）：不記、回數字不合理句，不是教學句、不含依組數估算.
func TestStrengthFallbackOutOfRangeIsImplausible(t *testing.T) {
	f := newStrengthFixture(t)

	reply := f.send(t, "深蹲 101組")

	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %+v, want none", f.workouts.Items)
	}
	if reply != implausibleWorkoutMessage {
		t.Errorf("reply = %q, want implausibleWorkoutMessage", reply)
	}
	mustNotContainAny(t, reply, "可以這樣記", "依組數估算")
}

// strengthSampleEstimate 樣本的依組數估算（9 組 + 30 秒）.
func strengthSampleEstimate() *fitness.StrengthEstimate {
	return &fitness.StrengthEstimate{Sets: 9, Seconds: 30, DurationMin: 9.5}
}

// strengthWriteVariants 兩條重訓寫入路徑各一個 variant（AI 成功、組數退路）.
func strengthWriteVariants() []guardVariant {
	return []guardVariant{
		{name: "ai_success", act: func(e *guardEnv, ctx context.Context) {
			res := &fitness.StrengthResult{
				Kind: fitness.StrengthKindStrength, Comment: "評價",
				Exercises: []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}},
			}
			e.h.recordStrength(ctx, guardUID, "tok", res, 30, nil, 0)
		}},
		{name: "sets_fallback", act: func(e *guardEnv, ctx context.Context) {
			e.h.recordSetsFallback(ctx, guardUID, "tok", strengthSampleEstimate(), 0)
		}},
	}
}

// [F1203-06] 兩條重訓寫入路徑與 recordWorkout 一樣守住刪除資料的競態：補刪只刪這次寫的那一筆.
func TestWriteGuardRecordStrength(t *testing.T) {
	const otherID = "other-w"
	mine := func(e *guardEnv) bool {
		for _, w := range e.workouts.Items {
			if w.ID != otherID {
				return true
			}
		}
		return false
	}
	runGuard(t, &guardPoint{
		kind: "workout",
		setup: func(e *guardEnv) {
			now := time.Now()
			if err := e.workouts.Workouts.Insert(context.Background(), &workout.Workout{
				ID: otherID, UserID: guardUID, Activity: "走路", DurationMin: 10, Calories: 30, DoneAt: now, CreateTime: now,
			}); err != nil {
				e.t.Fatalf("seed workout: %v", err)
			}
		},
		variants: strengthWriteVariants(),
		present:  mine, ok: "已記錄", undo: []string{"workout"},
		canErr: true, errReply: "記錄失敗",
		afterBetween: func(t *testing.T, e *guardEnv) {
			if len(e.workouts.Items) != 1 || e.workouts.Items[0].ID != otherID {
				t.Errorf("the workout recorded before the erasure must stay: %+v", e.workouts.Items)
			}
		},
	})
}

// [F1203-06] 第一層 blockedByErasure：訊息送出早於刪除標記時，Insert 根本不該發生（寫入次數 0）.
// 只看回覆與資料不夠：第一層被拿掉時 guardAfterWrite 會補刪並回同一句，所以另數 beforeWrite 的寫入次數.
func TestWriteGuardRecordStrengthBlockedBeforeInsert(t *testing.T) {
	// [F1203-16] 加一般運動 variant（rule_workout）：第一層防護原本只測重訓兩條路徑.
	ruleWorkout := guardVariant{name: "rule_workout", act: func(e *guardEnv, ctx context.Context) {
		e.h.recordWorkout(ctx, guardUID, "tok", &fitness.Parsed{Activity: fitness.ActivityByName("跑步"), DurationMin: 30}, workout.SourceText, workoutDay{})
	}}
	for _, v := range append(strengthWriteVariants(), ruleWorkout) {
		t.Run(v.name, func(t *testing.T) {
			e := newGuardEnv(t)
			writes := 0
			e.beforeWrite = func(kind string) {
				if kind == "workout" {
					writes++
				}
			}
			markErased(t, e.h.erased, context.Background(), guardUID)

			v.act(e, sentMinuteAgo())

			if writes != 0 {
				t.Errorf("workout writes = %d, want 0 (the write must be blocked before Insert)", writes)
			}
			if reply := e.api.lastReply(t); !strings.Contains(reply, erasedMessage) {
				t.Errorf("reply missing %q: %s", erasedMessage, reply)
			}
			if len(e.workouts.Items) != 0 {
				t.Errorf("workouts = %+v, want none", e.workouts.Items)
			}
		})
	}
}
