package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/nutrition"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// [F1204-23] AI 階段時限 seam 的測試輔助；頂層識別字一律 aiT2b2 開頭.

// aiT2b2Tol 期限斷言的容差：子 ctx 在算出 t 之後才建立，嚴格比較會恆紅.
const aiT2b2Tol = 100 * time.Millisecond

// aiT2b2Probe 包住真的假 completer：記下每次 Complete 收到的 ctx 期限；block = 阻塞到自己的 ctx 結束再回錯.
type aiT2b2Probe struct {
	inner interface {
		Complete(context.Context, *ai.Request) ai.Result
	}
	mu        sync.Mutex
	calls     int
	deadlines []time.Time
	block     bool
}

func (p *aiT2b2Probe) Complete(ctx context.Context, req *ai.Request) ai.Result {
	p.mu.Lock()
	p.calls++
	if d, ok := ctx.Deadline(); ok {
		p.deadlines = append(p.deadlines, d)
	}
	block := p.block
	p.mu.Unlock()
	if block {
		<-ctx.Done()
		return ai.Result{Errors: []string{"probe: blocked until ctx done"}}
	}
	return p.inner.Complete(ctx, req)
}

func (p *aiT2b2Probe) snapshot() (calls int, deadlines []time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, append([]time.Time(nil), p.deadlines...)
}

// aiT2b2Parent 有期限的父 ctx（模擬一則訊息的事件 ctx 剩餘 d）.
func aiT2b2Parent(t *testing.T, d time.Duration) (context.Context, time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	dl, _ := ctx.Deadline()
	return ctx, dl
}

// aiT2b2MealProbe 記餐 fixture，估算 completer 換成記期限的 probe.
func aiT2b2MealProbe(t *testing.T, texts ...string) (*mealFixture, *aiT2b2Probe) {
	t.Helper()
	f := aiT2b2Meal(t, nil, texts...)
	probe := &aiT2b2Probe{inner: f.ai}
	f.h.WithNutrition(nutrition.NewAnalyzer(probe), f.meals, nil)
	return f, probe
}

// aiT2b2StrengthProbe 重訓 fixture，解析 completer 換成記期限的 probe.
func aiT2b2StrengthProbe(t *testing.T, answers ...string) (*strengthFixture, *aiT2b2Probe) {
	t.Helper()
	f := newStrengthFixture(t, answers...)
	probe := &aiT2b2Probe{inner: f.fake}
	f.h.WithStrength(fitness.NewStrengthParser(probe))
	return f, probe
}

func aiT2b2Near(a, b time.Time) bool {
	d := a.Sub(b)
	return d <= aiT2b2Tol && -d <= aiT2b2Tol
}

func aiT2b2OneDeadline(t *testing.T, p *aiT2b2Probe) time.Time {
	t.Helper()
	calls, dls := p.snapshot()
	if calls != 1 || len(dls) != 1 {
		t.Fatalf("completer calls=%d deadlines=%d, want 1/1", calls, len(dls))
	}
	return dls[0]
}

// [F1204-23] TestAIStageTimeout 路由標記後，估算與重訓解析的時限只套在 AI 呼叫的子 ctx，回覆與寫入走原 ctx；
// 沒標記 = legacy 時限不變；排完不到 2 秒不叫 AI、不扣每日次數.
func TestAIStageTimeout(t *testing.T) {
	const mealText = "午餐吃了牛肉麵"
	const strengthText = "啞鈴上舉 5公斤 2組10下"
	strengthMsg := &textMessage{userID: "U1", text: strengthText, replyToken: "tok"}

	t.Run("legacy_estimate_unchanged", func(t *testing.T) {
		f, probe := aiT2b2MealProbe(t, noodleText)
		ctx, parent := aiT2b2Parent(t, 20*time.Second)
		est, ok := f.h.estimateText(ctx, "U1", mealText, "tok", true)
		if !ok || est == nil {
			t.Fatalf("estimate ok=%v est=%v, want success", ok, est)
		}
		if dl := aiT2b2OneDeadline(t, probe); !aiT2b2Near(dl, parent) {
			t.Errorf("unmarked estimate deadline = %v, want the parent's %v (textMealTimeout 25s > remaining)", dl, parent)
		}
	})

	t.Run("staged_estimate_bounded", func(t *testing.T) {
		f, probe := aiT2b2MealProbe(t, noodleText)
		ctx, parent := aiT2b2Parent(t, 15*time.Second)
		est, ok := f.h.estimateText(withAIStage(ctx), "U1", mealText, "tok", true)
		if !ok || est == nil {
			t.Fatalf("estimate ok=%v est=%v, want success", ok, est)
		}
		if dl := aiT2b2OneDeadline(t, probe); dl.After(parent.Add(-4*time.Second + aiT2b2Tol)) {
			t.Errorf("staged estimate deadline = %v, want <= parent-4s = %v", dl, parent.Add(-4*time.Second))
		}
		if f.api.loading < 1 {
			t.Errorf("loading = %d, want >= 1 (positive control for no_stage_time_skips_estimate)", f.api.loading)
		}
	})

	t.Run("also_ask_marked_short_time_records", func(t *testing.T) {
		const askText = "午餐吃了牛肉麵 熱量多少"
		ref := aiT2b2MealRef(t, context.Background(), nil, askText, noodleText)
		f, probe := aiT2b2MealProbe(t, noodleText)
		ctx, parent := aiT2b2Parent(t, 23*time.Second)
		outcome, replies, msgs := aiT2b2Run(t, withAIStage(ctx), f.h, f.api, askText, aiT2b2MealRecord(f, askText))
		if dl := aiT2b2OneDeadline(t, probe); !aiT2b2Near(dl, parent.Add(-4*time.Second)) {
			t.Errorf("estimate deadline = %v, want ~parent-4s = %v (t = min(25, 23-4) = 19s, no 20s reserve)", dl, parent.Add(-4*time.Second))
		}
		if outcome != routeHandled || replies != 1 || len(msgs) != 2 || len(f.meals.Items) != 1 {
			t.Fatalf("outcome=%v replies=%d msgs=%d meals=%d, want handled/1/2/1", outcome, replies, len(msgs), len(f.meals.Items))
		}
		if aiT2b2Body(msgs[0]) != aiT2b2Body(ref) || aiT2b2Text(msgs[1]) != "想問的可以再問我一次" {
			t.Errorf("want record reply then the fixed sentence, got %v", msgs)
		}
		aiT2b2WantQA(t, f, 0)
	})

	t.Run("slow_estimate_still_replies", func(t *testing.T) {
		f, probe := aiT2b2MealProbe(t, noodleText)
		probe.block = true
		ctx, _ := aiT2b2Parent(t, 7*time.Second)
		est, ok := f.h.estimateText(withAIStage(ctx), "U1", mealText, "tok", true)
		if ok || est != nil {
			t.Fatalf("estimate ok=%v est=%v, want failure after the stage timeout", ok, est)
		}
		// 估算子 ctx 約 3 秒後到期；回覆走父 ctx，當時還剩約 4 秒，送得出去.
		if len(f.api.replies) != 1 || !strings.Contains(f.api.lastReply(t), "目前無法估算") {
			t.Fatalf("replies=%d, want exactly one 目前無法估算 reply (stage timeout must not cover the reply)", len(f.api.replies))
		}
	})

	t.Run("no_stage_time_skips_estimate", func(t *testing.T) {
		f, probe := aiT2b2MealProbe(t, noodleText)
		ctx, _ := aiT2b2Parent(t, 5*time.Second) // t = min(25, 5-4) = 1s < 2s
		est, ok := f.h.estimateText(withAIStage(ctx), "U1", mealText, "tok", true)
		if ok || est != nil {
			t.Fatalf("estimate ok=%v est=%v, want failure without calling AI", ok, est)
		}
		if calls, _ := probe.snapshot(); calls != 0 || f.api.loading != 0 {
			t.Errorf("estimates=%d loading=%d, want 0/0", calls, f.api.loading)
		}
		if len(f.api.replies) != 1 || !strings.Contains(f.api.lastReply(t), "目前無法估算") {
			t.Fatalf("replies=%d, want exactly one 目前無法估算 reply", len(f.api.replies))
		}

		const askText = "午餐吃了牛肉麵 熱量多少"
		g, gprobe := aiT2b2MealProbe(t, noodleText)
		gctx, _ := aiT2b2Parent(t, 5*time.Second)
		outcome, replies, msgs := aiT2b2Run(t, withAIStage(gctx), g.h, g.api, askText, aiT2b2MealRecord(g, askText))
		if outcome != routeHandled || replies != 1 || len(msgs) != 1 || !strings.Contains(aiT2b2Text(msgs[0]), "目前無法估算") {
			t.Errorf("compose: outcome=%v replies=%d msgs=%v, want one 目前無法估算 message", outcome, replies, msgs)
		}
		if calls, _ := gprobe.snapshot(); calls != 0 {
			t.Errorf("compose: estimates=%d, want 0", calls)
		}
		aiT2b2WantQA(t, g, 0)
	})

	t.Run("strength_legacy_unchanged", func(t *testing.T) {
		f, probe := aiT2b2StrengthProbe(t, strengthSampleAnswer)
		ctx, parent := aiT2b2Parent(t, 15*time.Second)
		if _, ok, state := f.h.parseStrength(ctx, strengthMsg); !ok || state != aiOK {
			t.Fatalf("parse ok=%v state=%q, want ok", ok, state)
		}
		if dl := aiT2b2OneDeadline(t, probe); !aiT2b2Near(dl, parent) {
			t.Errorf("unmarked parse deadline = %v, want the parent's %v (18s > remaining)", dl, parent)
		}
	})

	t.Run("strength_parse_bounded", func(t *testing.T) {
		f, probe := aiT2b2StrengthProbe(t, strengthSampleAnswer)
		ctx, parent := aiT2b2Parent(t, 15*time.Second)
		if _, ok, state := f.h.parseStrength(withAIStage(ctx), strengthMsg); !ok || state != aiOK {
			t.Fatalf("parse ok=%v state=%q, want ok", ok, state)
		}
		if dl := aiT2b2OneDeadline(t, probe); dl.After(parent.Add(-4*time.Second + aiT2b2Tol)) {
			t.Errorf("staged parse deadline = %v, want <= parent-4s = %v", dl, parent.Add(-4*time.Second))
		}
	})

	t.Run("strength_no_stage_time_skips_parse", func(t *testing.T) {
		f, probe := aiT2b2StrengthProbe(t, strengthSampleAnswer)
		ctx, _ := aiT2b2Parent(t, 5*time.Second)
		_, ok, state := f.h.parseStrength(withAIStage(ctx), strengthMsg)
		if calls, _ := probe.snapshot(); ok || state != aiBudget || calls != 0 {
			t.Errorf("ok=%v state=%q parses=%d, want false/%q/0", ok, state, calls, aiBudget)
		}
	})

	t.Run("no_stage_time_keeps_daily_count_estimate", func(t *testing.T) {
		f, probe := aiT2b2MealProbe(t, noodleText)
		f.h.WithLimits(&DailyLimits{MealText: 1})
		ctx, _ := aiT2b2Parent(t, 5*time.Second)
		if _, ok := f.h.estimateText(withAIStage(ctx), "U1", mealText, "tok", true); ok {
			t.Fatal("staged estimate with no time must fail")
		}
		if calls, _ := probe.snapshot(); calls != 0 {
			t.Fatalf("estimates after skipped stage = %d, want 0", calls)
		}
		est, ok := f.h.estimateText(context.Background(), "U1", mealText, "tok", true)
		if !ok || est == nil {
			t.Fatalf("second estimate ok=%v est=%v: the skipped stage must not spend the daily count", ok, est)
		}
		if calls, _ := probe.snapshot(); calls != 1 {
			t.Errorf("estimates = %d, want 1", calls)
		}
		for _, r := range f.api.replies {
			if strings.Contains(aiT2b2Text(aiT2b2Messages(t, r)[0]), "已達上限") {
				t.Errorf("daily limit reply sent: %v", r)
			}
		}
	})

	t.Run("strength_no_stage_time_keeps_daily_count", func(t *testing.T) {
		f, probe := aiT2b2StrengthProbe(t, strengthSampleAnswer)
		f.h.WithLimits(&DailyLimits{Strength: 1})
		ctx, _ := aiT2b2Parent(t, 5*time.Second)
		if _, ok, state := f.h.parseStrength(withAIStage(ctx), strengthMsg); ok || state != aiBudget {
			t.Fatalf("staged parse with no time ok=%v state=%q, want false/%q", ok, state, aiBudget)
		}
		if calls, _ := probe.snapshot(); calls != 0 {
			t.Fatalf("parses after skipped stage = %d, want 0", calls)
		}
		_, ok, state := f.h.parseStrength(context.Background(), strengthMsg)
		if calls, _ := probe.snapshot(); !ok || state != aiOK || calls != 1 {
			t.Errorf("second parse ok=%v state=%q parses=%d, want true/%q/1 (the skipped stage must not spend the daily count)", ok, state, calls, aiOK)
		}
	})
}
