package ai

import (
	"context"
	"testing"
	"time"
)

// [F1204-06] StageBudget 是唯一逾時公式：分類（5s/40s）、修改規劃器（10s/40s）、問答（40s/0）都用它.
func TestStageTimeoutBudget(t *testing.T) {
	s := time.Second
	tests := []struct {
		name                    string
		remaining, max, reserve time.Duration
		want                    time.Duration
		wantOK                  bool
	}{
		{"classify 55s", 55 * s, 5 * s, 40 * s, 5 * s, true},
		{"classify 50s", 50 * s, 5 * s, 40 * s, 5 * s, true},
		{"classify 46s capped to 2s", 46 * s, 5 * s, 40 * s, 2 * s, true},
		{"classify 45s skipped", 45 * s, 5 * s, 40 * s, 0, false},
		{"classify 10s skipped", 10 * s, 5 * s, 40 * s, 0, false},
		{"edit planner 55s", 55 * s, 10 * s, 40 * s, 10 * s, true},
		{"edit planner 50s", 50 * s, 10 * s, 40 * s, 6 * s, true},
		{"edit planner 46s", 46 * s, 10 * s, 40 * s, 2 * s, true},
		{"edit planner 45s skipped", 45 * s, 10 * s, 40 * s, 0, false},
		{"answer 55s", 55 * s, 40 * s, 0, 40 * s, true},
		{"answer 30s leaves reply margin", 30 * s, 40 * s, 0, 26 * s, true},
		{"answer 5s skipped", 5 * s, 40 * s, 0, 0, false},
		{"negative remaining skipped", -3 * s, 5 * s, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := StageBudget(tt.remaining, tt.max, tt.reserve)
			if ok != tt.wantOK {
				t.Fatalf("StageBudget(%v, %v, %v) ok = %v, want %v (t=%v)", tt.remaining, tt.max, tt.reserve, ok, tt.wantOK, got)
			}
			if ok && got != tt.want {
				t.Errorf("StageBudget(%v, %v, %v) = %v, want %v", tt.remaining, tt.max, tt.reserve, got, tt.want)
			}
		})
	}
}

// StageTimeout 由 ctx 期限換算；沒有期限 = stageMax.
func TestStageTimeoutFromContext(t *testing.T) {
	if got, ok := StageTimeout(context.Background(), 5*time.Second, 40*time.Second); !ok || got != 5*time.Second {
		t.Errorf("no deadline: got (%v, %v), want (5s, true)", got, ok)
	}
	long, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if got, ok := StageTimeout(long, 5*time.Second, 40*time.Second); !ok || got != 5*time.Second {
		t.Errorf("60s deadline: got (%v, %v), want (5s, true)", got, ok)
	}
	short, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel2()
	if got, ok := StageTimeout(short, 5*time.Second, 40*time.Second); ok {
		t.Errorf("30s deadline must skip the stage, got (%v, %v)", got, ok)
	}
}

// 任一階段用到上限後，後面的階段加上 4 秒回覆餘裕仍然夠用；把 -replyMargin 拿掉必須紅.
func TestReplyMarginKept(t *testing.T) {
	granted := 0
	defer func() {
		if granted == 0 {
			t.Error("no stage was ever granted: the property was checked vacuously")
		}
	}()
	for _, reserve := range []time.Duration{0, 20 * time.Second, 40 * time.Second} {
		for _, stageMax := range []time.Duration{5 * time.Second, 10 * time.Second, 40 * time.Second} {
			for remaining := time.Duration(0); remaining <= 70*time.Second; remaining += time.Second {
				got, ok := StageBudget(remaining, stageMax, reserve)
				if !ok {
					continue
				}
				granted++
				if left := remaining - got; left < reserve+4*time.Second {
					t.Errorf("remaining=%v max=%v reserve=%v: stage takes %v, only %v left (< reserve + 4s reply margin)",
						remaining, stageMax, reserve, got, left)
				}
			}
		}
	}
}

// [F1204-06] Request.AttemptTimeout：分類只給單次 200ms，供應商 A 卡住時在 200ms 後換 B，不必等 settings 的單次上限.
func TestAttemptTimeoutPerRequest(t *testing.T) {
	const settingsAttempt = 5 * time.Second // 至少是 per-request 值的 10 倍
	stuck := &funcProvider{name: "groq", models: []string{"a"}, fn: blockUntilDone}
	healthy := &funcProvider{name: "gemini", models: []string{"b"}, fn: answer("ok")}
	r := NewRouter(&Settings{
		TextOrder:      []string{"groq", "gemini"},
		AttemptTimeout: settingsAttempt,
		ProviderBudget: 10 * time.Second,
	}, stuck, healthy)

	start := time.Now()
	res := r.Complete(context.Background(), &Request{Prompt: "p", AttemptTimeout: 200 * time.Millisecond})
	elapsed := time.Since(start)

	if res.Provider != "gemini" || res.Text != "ok" {
		t.Fatalf("provider B must answer after A is stuck: %+v", res)
	}
	if elapsed >= settingsAttempt {
		t.Errorf("elapsed %v: the per-request attempt timeout was ignored (settings attempt = %v)", elapsed, settingsAttempt)
	}
	// 零值 = 不限制：同樣情境不帶 AttemptTimeout 時，A 會卡到 settings 的單次上限（這裡縮成 150ms 驗證不被 per-request 影響）.
	stuck2 := &funcProvider{name: "groq", models: []string{"a"}, fn: blockUntilDone}
	healthy2 := &funcProvider{name: "gemini", models: []string{"b"}, fn: answer("ok")}
	r2 := NewRouter(&Settings{TextOrder: []string{"groq", "gemini"}, AttemptTimeout: 150 * time.Millisecond, ProviderBudget: 10 * time.Second}, stuck2, healthy2)
	start2 := time.Now()
	res2 := r2.Complete(context.Background(), textReq())
	if res2.Provider != "gemini" {
		t.Fatalf("zero AttemptTimeout must keep settings behaviour: %+v", res2)
	}
	if e := time.Since(start2); e < 150*time.Millisecond {
		t.Errorf("zero AttemptTimeout returned after %v, before settings attempt 150ms", e)
	}
}
