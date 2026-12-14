package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/profile"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// 「像運動卻沒寫入（或非 AI 寫入）」的 log 測試：每個出口恰 1 行、只帶 exit / ai / text_len；AI 成功寫入 0 行.

const (
	otherAnswer = `{"kind":"other","exercises":[],"total_minutes":0,"comment":""}`
	// hugeMinutesAnswer 300 分鐘的使用者總時間：搭配超大體重讓熱量超出合理範圍.
	hugeMinutesAnswer = `{"kind":"strength","exercises":[{"name":"深蹲","sets":3,"reps":10}],"total_minutes":300,"comment":"x"}`
)

// logCase 一個出口的觸發方式與預期的 log.
type logCase struct {
	name     string
	text     string
	answers  []string
	setup    func(t *testing.T, f *strengthFixture)
	send     func(t *testing.T, f *strengthFixture, text string) // nil = f.send
	wantExit string
	wantAI   string
}

func runLogCase(t *testing.T, c *logCase) (lines []map[string]any, raw string) {
	t.Helper()
	f := newStrengthFixture(t, c.answers...)
	f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 60}
	if c.setup != nil {
		c.setup(t, f)
	}
	buf := captureSlog(t)
	if c.send != nil {
		c.send(t, f, c.text)
	} else {
		f.send(t, c.text)
	}
	return recordsByMsg(t, buf, notRecordedMsg), buf.String()
}

func logCases() []logCase {
	flaky := func(t *testing.T, f *strengthFixture) {
		t.Helper()
		fw := &flakyWorkouts{Workouts: f.workouts, insertErr: errors.New("mongo down")}
		f.h.WithFitness(fw, f.profiles)
	}
	return []logCase{
		{name: "question", text: "深蹲怎麼做", wantExit: "question", wantAI: "skipped"},
		{name: "intent_gate", text: "昨天晚上深蹲 3組", wantExit: "intent_gate", wantAI: "skipped"},
		{name: "plan", text: "我想去深蹲 3組", wantExit: "plan", wantAI: "skipped"},
		{name: "day_future", text: "明天去划船 兩組", wantExit: "day_future", wantAI: "skipped"},
		{name: "day_conflict", text: "昨天深蹲 3組 前天臥推 3組", wantExit: "day_conflict", wantAI: "skipped"},
		{name: "day_unsupported", text: "11/10 去划船 兩組", wantExit: "day_unsupported", wantAI: "skipped"},
		{name: "passed skipped (no signal)", text: "今天練了深蹲", answers: []string{strengthSampleAnswer}, wantExit: "passed", wantAI: "skipped"},
		{name: "passed ai off", text: "做了3組", setup: func(_ *testing.T, f *strengthFixture) { f.h.WithStrength(nil) }, wantExit: "passed", wantAI: "off"},
		{name: "passed ai failed", text: "做了3組", wantExit: "passed", wantAI: "failed"},
		{name: "passed ai not_strength", text: "做了3組", answers: []string{otherAnswer}, wantExit: "passed", wantAI: "not_strength"},
		{
			name: "passed ai budget", text: "做了3組", answers: []string{strengthSampleAnswer}, wantExit: "passed", wantAI: "budget",
			send: func(t *testing.T, f *strengthFixture, text string) {
				ctx := ai.EnsureBudget(context.Background())
				for i := 0; i < ai.PreFinalCalls; i++ {
					ai.Take(ctx, false)
				}
				f.h.handleTextMessage(ctx, "U1", text, "tok")
			},
		},
		{
			name: "passed ai daily_limit", text: "做了3組", answers: []string{otherAnswer}, wantExit: "passed", wantAI: "daily_limit",
			setup: func(_ *testing.T, f *strengthFixture) {
				key := "strength:count:U1:" + f.now.In(nutrition.Taipei).Format("20060102")
				for i := 0; i < strengthDailyLimit; i++ {
					f.h.daily.Incr(key, dailyLimitTTL)
				}
			},
		},
		{name: "guide", text: "今天去划船 3組", answers: []string{otherAnswer}, wantExit: "guide", wantAI: "not_strength"},
		{name: "rule_recorded", text: "重訓 3組 30分鐘", wantExit: "rule_recorded", wantAI: "failed"},
		{name: "sets_fallback", text: strengthSample, wantExit: "sets_fallback", wantAI: "failed"},
		{name: "implausible fallback", text: "深蹲 101組", wantExit: "implausible", wantAI: "failed"},
		{
			name: "implausible after ai success", text: "深蹲 3組10下 共300分鐘", answers: []string{hugeMinutesAnswer},
			setup: func(_ *testing.T, f *strengthFixture) {
				f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 1000}
			},
			wantExit: "implausible", wantAI: "ok",
		},
		{name: "write_failed rule path", text: "重訓 3組 30分鐘", setup: flaky, wantExit: "write_failed", wantAI: "failed"},
		{name: "write_failed ai path", text: strengthSample, answers: []string{strengthSampleAnswer}, setup: flaky, wantExit: "write_failed", wantAI: "ok"},
		{
			name: "write_failed erasure guard", text: strengthSample, wantExit: "write_failed", wantAI: "failed",
			send: func(t *testing.T, f *strengthFixture, text string) {
				ctx := sentMinuteAgo()
				markErased(t, f.h.erased, ctx, "U1")
				f.h.handleTextMessage(ctx, "U1", text, "tok")
			},
		},
	}
}

// [F1203-40] 規格 A28：每個出口恰 1 行 log，exit / ai 欄位正確、text_len 是 rune 數.
func TestWorkoutNotRecordedLogPerExit(t *testing.T) {
	for _, c := range logCases() {
		t.Run(c.name, func(t *testing.T) {
			lines, raw := runLogCase(t, &c)
			if len(lines) != 1 {
				t.Fatalf("log lines = %d, want exactly 1: %s", len(lines), raw)
			}
			got := lines[0]
			if got["level"] != "INFO" { // 正式環境預設只印 INFO 以上，DEBUG 看不到
				t.Errorf("level = %v, want INFO", got["level"])
			}
			if got["exit"] != c.wantExit || got["ai"] != c.wantAI {
				t.Errorf("exit/ai = %v/%v, want %s/%s", got["exit"], got["ai"], c.wantExit, c.wantAI)
			}
			if got["text_len"] != float64(utf8.RuneCountInString(c.text)) {
				t.Errorf("text_len = %v, want %d", got["text_len"], utf8.RuneCountInString(c.text))
			}
		})
	}
}

// [F1203-40] 規格 A29 正對照：AI 成功且寫入成功 → 0 行 log.
func TestWorkoutNotRecordedLogSilentOnAISuccess(t *testing.T) {
	lines, raw := runLogCase(t, &logCase{name: "ai success", text: strengthSample, answers: []string{strengthSampleAnswer}})
	if len(lines) != 0 {
		t.Errorf("log lines = %d, want 0 when AI recorded the workout: %s", len(lines), raw)
	}
}

// logWithoutTime [F1203-40] SE48-02：把每行 JSON log 的 time 欄位拿掉，只留 msg 與其他屬性（鍵與值）的文字；
// 時間戳的數字會偶然撞到使用者文字的片段，造成假紅.
func logWithoutTime(t *testing.T, raw string) string {
	t.Helper()
	var sb strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		delete(rec, "time")
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(b)
		sb.WriteString("\n")
	}
	return sb.String()
}

// isDigitsOnly 片段全是阿拉伯數字（時間戳、text_len 之類的數字欄位會撞到，不算洩漏）.
func isDigitsOnly(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// [F1203-40] 規格 A28/A29：log 不含使用者原句的任一 3 字片段與 userID（以 user 原句與每個出口的輸入檢查）.
func TestWorkoutNotRecordedLogHasNoUserText(t *testing.T) {
	const userOriginal = "昨天運動\n\n五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式30秒撐住"
	cases := append(logCases(), logCase{name: "user original sentence, AI down", text: userOriginal, wantExit: "sets_fallback", wantAI: "failed"})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lines, raw := runLogCase(t, &c)
			if len(lines) == 0 {
				t.Fatalf("expected a not-recorded log line to inspect: %s", raw)
			}
			joined := logWithoutTime(t, raw) // 整份捕捉到的 log（不只是 not-recorded 那行），去掉 time 欄位避免撞到時間戳
			runes := []rune(c.text)
			for i := 0; i+3 <= len(runes); i++ {
				if frag := string(runes[i : i+3]); !strings.ContainsAny(frag, " \n") && !isDigitsOnly(frag) && strings.Contains(joined, frag) {
					t.Errorf("log leaks the 3-rune fragment %q of the user text: %s", frag, joined)
				}
			}
			if strings.Contains(joined, "U1") {
				t.Errorf("log leaks the user ID: %s", joined)
			}
		})
	}
}

// [F1203-40] ai=estimate_invalid 的來源：AI 回了重訓但沒總時間、明細又估不出分鐘 → applyStrengthResult 回 good=false 且不寫入.
// 黑箱送不出這種答案（解析器自己就會擋掉），所以在這一層直接驗；strengthStep 據此把 ai 欄記成 estimate_invalid.
func TestApplyStrengthResultEstimateInvalid(t *testing.T) {
	f := newStrengthFixture(t)
	res := &fitness.StrengthResult{Kind: fitness.StrengthKindStrength} // 沒有動作、沒有總時間

	exit, good := f.h.applyStrengthResult(context.Background(), &textMessage{userID: "U1", replyToken: "tok", text: "深蹲 3組"}, res, 0)

	if good || exit != "" || len(f.workouts.Items) != 0 {
		t.Errorf("good=%v exit=%q workouts=%+v, want good=false, no exit, nothing written", good, exit, f.workouts.Items)
	}
}
