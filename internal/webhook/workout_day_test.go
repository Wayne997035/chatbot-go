package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// 運動日期的端到端測試：時鐘釘在台北時間，預期值（日期、首行、合計、按鈕）由需求推，不由實作觀測.

// taipeiDay 紀錄落在台北哪一天（yyyy-mm-dd）.
func taipeiDay(w *workout.Workout) string {
	return w.DoneAt.In(nutrition.Taipei).Format("2006-01-02")
}

// firstLine 回覆首行.
func firstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return first
}

// [F1203-34][F1214-17] 規格 A16：規則路徑「昨天跑步 30 分鐘」記在昨天、首行標日期「12/2 的」.
func TestRuleWorkoutBackdatedYesterday(t *testing.T) {
	f := newStrengthFixture(t)
	f.setNow(time.Date(2026, 12, 3, 18, 10, 0, 0, nutrition.Taipei))

	reply := f.send(t, "昨天跑步 30 分鐘")

	w := f.oneWorkout(t)
	if w.Activity != "跑步" || w.DurationMin != 30 || taipeiDay(&w) != "2026-12-02" {
		t.Errorf("workout = %+v (day %s), want 跑步 30 分 on 2026-12-02", w, taipeiDay(&w))
	}
	if got := firstLine(reply); got != "✅ 已記錄：12/2 的跑步 30 分鐘" {
		t.Errorf("first line = %q, want 12/2 date label", got)
	}
}

// [F1203-34] 規格 A17：重訓 AI 路徑補記「前天」與 user 原句（開頭「昨天運動」，AI 回棒式無組數的既有樣本形狀）.
func TestStrengthAIBackdatedDayBeforeYesterday(t *testing.T) {
	const userOriginal = "昨天運動\n\n五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式30秒撐住"
	tests := []struct {
		name, text, wantDay, wantLabel string
	}{
		{"day before yesterday", "前天" + strengthSample, "2026-12-01", "12/1 的"},
		{"user original sentence with yesterday", userOriginal, "2026-12-02", "12/2 的"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			f.setNow(time.Date(2026, 12, 3, 18, 10, 0, 0, nutrition.Taipei))

			reply := f.send(t, tt.text)

			w := f.oneWorkout(t)
			if taipeiDay(&w) != tt.wantDay || len(w.Details) != 4 || w.Source != workout.SourceAI {
				t.Errorf("workout = %+v (day %s), want day %s with 4 details from AI", w, taipeiDay(&w), tt.wantDay)
			}
			if got := firstLine(reply); !strings.HasPrefix(got, "✅ 已記錄："+tt.wantLabel+"重訓") {
				t.Errorf("first line = %q, want label %q right after the colon", got, tt.wantLabel)
			}
		})
	}
}

// [F1203-34] 規格 A18：AI 失敗退路補記昨天：DoneAt 在昨天、退路兩行仍在、標「昨天的」.
func TestStrengthFallbackBackdated(t *testing.T) {
	f := newStrengthFixture(t)
	f.setNow(time.Date(2026, 12, 3, 18, 10, 0, 0, nutrition.Taipei))

	reply := f.send(t, "昨天"+strengthSample)

	w := f.oneWorkout(t)
	if taipeiDay(&w) != "2026-12-02" || w.Source != workout.SourceText || len(w.Details) != 0 {
		t.Errorf("workout = %+v (day %s), want a fallback record on 2026-12-02", w, taipeiDay(&w))
	}
	mustContainAll(t, reply, "AI 暫時無法分析，先依組數記 9.5 分鐘", "依組數估算")
	if got := firstLine(reply); got != "✅ 已記錄：12/2 的重訓 9.5 分鐘" {
		t.Errorf("first line = %q, want 12/2 date label", got)
	}
}

// seedToday 今天（時鐘當天）已有一筆跑步 30 分鐘、249 大卡的紀錄.
func seedToday(t *testing.T, f *strengthFixture) {
	t.Helper()
	f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 60}
	now := f.now
	if err := f.workouts.Insert(context.Background(), &workout.Workout{
		UserID: "U1", Activity: "跑步", DurationMin: 30, Calories: 249, DoneAt: now, CreateTime: now,
	}); err != nil {
		t.Fatal(err)
	}
}

// [F1203-35] 規格 A19：今天已有 249 大卡再補記昨天 → 今日合計仍是 249，不含昨天的熱量.
func TestBackdatedExcludedFromTodayTotal(t *testing.T) {
	f := newStrengthFixture(t)
	f.setNow(time.Date(2026, 12, 3, 18, 10, 0, 0, nutrition.Taipei))
	f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 60}
	seedToday(t, f)

	reply := f.send(t, "昨天跑步 30 分鐘")

	if len(f.workouts.Items) != 2 {
		t.Fatalf("workouts = %+v, want 2", f.workouts.Items)
	}
	mustContainAll(t, reply, "今日運動共消耗 249 大卡")
	mustNotContainAny(t, reply, "今日運動共消耗 498 大卡")
}

// [F1203-35] 規格 A20：時鐘 2026-12-04 00:30，「昨天跑步 30 分鐘」記在 12-03（不是 12-04）.
func TestBackdateAcrossMidnight(t *testing.T) {
	f := newStrengthFixture(t)
	f.setNow(time.Date(2026, 12, 4, 0, 30, 0, 0, nutrition.Taipei))

	f.send(t, "昨天跑步 30 分鐘")

	w := f.oneWorkout(t)
	// 保留時鐘的時分（00:30）：同時證明 DoneAt 取自注入的時鐘，而不是系統時間.
	if got := w.DoneAt.In(nutrition.Taipei).Format("2006-01-02 15:04"); got != "2026-12-03 00:30" {
		t.Errorf("DoneAt = %s, want 2026-12-03 00:30", got)
	}
}

// steppingClock 第一次回 first，之後每次都回 first 加 step：模擬「寫入途中跨午夜」，取兩次時就會前後不一致.
type steppingClock struct {
	mu    sync.Mutex
	first time.Time
	step  time.Duration
	calls int
}

func (c *steppingClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls == 1 {
		return c.first
	}
	return c.first.Add(c.step)
}

// [F1203-35] 規格 A21：23:59:59 記今天，寫入途中時鐘跨午夜；now 只取一次 → 剛寫的那筆必須進今日合計.
func TestTodayTotalSameInstantAcrossMidnight(t *testing.T) {
	f := newStrengthFixture(t)
	f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 60}
	first := time.Date(2026, 12, 3, 23, 59, 59, 0, nutrition.Taipei)
	clock := &steppingClock{first: first, step: 3 * time.Second}
	f.h.clock = clock.now

	// 直接走寫入出口（不經收訊息流程），第一次取時就是 recordWorkout 的那一次.
	f.h.recordWorkout(context.Background(), "U1", "tok", &fitness.Parsed{
		Activity: fitness.ActivityByName("跑步"), DurationMin: 30,
	}, workout.SourceText, workoutDay{})

	w := f.oneWorkout(t)
	if !w.DoneAt.Equal(first) {
		t.Errorf("DoneAt = %v, want the first clock reading %v", w.DoneAt, first)
	}
	mustContainAll(t, replyTextOf(t, f.api.lastReply(t)), "今日運動共消耗 249 大卡")
	if clock.calls != 1 {
		t.Errorf("clock read %d times by the write path, want exactly 1", clock.calls)
	}
}

// [F1203-36] 規格 A22：補記（DoneAt 早於今天 00:00）的回覆不放「刪除這筆」；今天的仍有.
func TestBackdatedHasNoDeleteButton(t *testing.T) {
	tests := []struct {
		name, text string
		wantButton bool
	}{
		{"today keeps the delete button", "跑步 30 分鐘", true},
		{"yesterday has none", "昨天跑步 30 分鐘", false},
		{"day before yesterday has none", "前天跑步 30 分鐘", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t)
			f.setNow(time.Date(2026, 12, 3, 18, 10, 0, 0, nutrition.Taipei))
			f.send(t, tt.text)

			raw := f.api.lastReply(t)

			if has := strings.Contains(raw, keywordDeleteWorkout); has != tt.wantButton {
				t.Errorf("delete button present = %v, want %v: %s", has, tt.wantButton, raw)
			}
			if !strings.Contains(raw, "今日統計") || !strings.Contains(raw, "本週統計") {
				t.Errorf("the other quick replies must stay: %s", raw)
			}
		})
	}
}

// notRecordedMsg [F1203-40] 「像運動卻沒記」log 的訊息.
const notRecordedMsg = "workout-like text not recorded"

// [F1203-37] 規格 A23 + 兩個一句兩日的變形：兩個日期、大前天、過去字與未來字同現 → 固定句、不寫入、不叫 AI、不落問答；
// log 只在句子像重訓時印、恰 1 行.
func TestMultiDayAndUnsupportedDayReject(t *testing.T) {
	const (
		unsupported = "只能補記今天起往前 14 天內的紀錄"
		conflict    = "一次只能記一天的運動，請分開傳，例如「昨天 跑步 30 分鐘」"
	)
	tests := []struct {
		name, text, want, wantExit string // wantExit 空 = 句子不像重訓，不印 log
	}{
		{"two days on the rule path", "昨天跑步 30 分鐘,前天游泳 1 公里", conflict, ""},
		{"two days on the strength path", "昨天深蹲 3組 前天臥推 3組", conflict, "day_conflict"},
		{"too old on the strength path", "11/10 去划船 兩組", unsupported, "day_unsupported"},
		{"too old on the rule path", "11/10 跑步 30 分鐘", unsupported, ""},
		// [F1215-44] 「昨天去划船 兩組,明天再來兩組」不再是一句兩日（75e03ffc ②：句中的明天是附註）→ TestMidSentenceFutureNoteStillRecords 斷言記昨天.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			buf := captureSlog(t)

			reply := f.send(t, tt.text)

			if reply != tt.want {
				t.Errorf("reply = %q, want the fixed sentence %q", reply, tt.want)
			}
			if len(f.workouts.Items) != 0 || f.fake.callCount() != 0 || len(f.qa.asked) != 0 {
				t.Errorf("workouts=%+v strengthAI=%d qa=%d, want none/0/0", f.workouts.Items, f.fake.callCount(), len(f.qa.asked))
			}
			lines := recordsByMsg(t, buf, notRecordedMsg)
			wantLines := 0
			if tt.wantExit != "" {
				wantLines = 1
			}
			if len(lines) != wantLines {
				t.Fatalf("log lines = %d, want %d: %s", len(lines), wantLines, buf.String())
			}
			if wantLines == 1 && lines[0]["exit"] != tt.wantExit {
				t.Errorf("exit = %v, want %s", lines[0]["exit"], tt.wantExit)
			}
		})
	}
}

// [F1203-37] R1-03（決策 c153cd5f）：未來日（明天/後天）且帶紀錄訊號的句子是計畫：不寫入、不叫重訓 AI、不落問答，
// 回一句明說「這次沒有記錄」的固定句；沒有紀錄訊號的（「明天去健身」）維持落問答、不回固定句.
// log：不像重訓 → 0 行；像重訓 → 恰 1 行 exit=day_future.
func TestFutureDayPlanNotRecorded(t *testing.T) {
	const notRecorded = "這次沒有記錄（看起來是之後的計畫）；要記今天的運動請直接傳，例如「跑步 30 分鐘」"
	tests := []struct {
		name, text string
		wantFixed  bool
		wantLines  int
	}{
		{"rule sentence with amount", "明天跑步 30 分鐘", true, 0},
		{"strength sentence with sets", "明天去划船 兩組", true, 1},
		{"day after tomorrow", "後天深蹲 3組10下", true, 1},
		{"former hand-off sample with an amount", "明天划船 兩組10下 休息2分鐘", true, 1},
		{"record then a future word", "跑步 30 分鐘，明天繼續", true, 0}, // [F1215-47] 前面沒有今天 / 過去日期：明天不是附註
		{"future chat without a record signal", "明天去健身", false, 0},
		{"R2-01 non-workout future sentence with an amount", "明天開會 2 小時", false, 0},
		{"R2-01 non-workout future wait with an amount", "後天等 30 分鐘", false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			buf := captureSlog(t)

			reply := f.send(t, tt.text)

			if reply == workoutGuideMessage {
				t.Errorf("a future-day plan must not get the teaching sentence: %q", reply)
			}
			if tt.wantFixed {
				if reply != notRecorded {
					t.Errorf("reply = %q, want the not-recorded sentence %q", reply, notRecorded)
				}
				if len(f.qa.asked) != 0 {
					t.Errorf("qa calls = %d, want 0 (the fixed sentence ends the turn)", len(f.qa.asked))
				}
			} else {
				if reply == notRecorded {
					t.Errorf("chat without a record signal must not get the not-recorded sentence: %q", reply)
				}
				if len(f.qa.asked) != 1 {
					t.Errorf("qa calls = %d, want 1 (the chat falls through to the Q&A)", len(f.qa.asked))
				}
			}
			if len(f.workouts.Items) != 0 || f.fake.callCount() != 0 {
				t.Errorf("workouts=%+v strengthAI=%d, want none/0", f.workouts.Items, f.fake.callCount())
			}
			lines := recordsByMsg(t, buf, notRecordedMsg)
			if len(lines) != tt.wantLines {
				t.Fatalf("log lines = %d, want %d: %s", len(lines), tt.wantLines, buf.String())
			}
			if tt.wantLines == 1 && lines[0]["exit"] != "day_future" {
				t.Errorf("exit = %v, want day_future", lines[0]["exit"])
			}
		})
	}
}

// [F1203-37] R1-01：沒有紀錄訊號的運動閒聊就算含兩個日期字或大前天，也照正常對話回應（落問答），不回「一次只能記一天」固定句.
func TestDayConflictChatWithoutSignalGoesToQA(t *testing.T) {
	const (
		unsupported = "只能補記今天起往前 14 天內的紀錄"
		conflict    = "一次只能記一天的運動，請分開傳，例如「昨天 跑步 30 分鐘」"
	)
	for _, text := range []string{"昨天跑步，今天腳好痠", "11/10 去健身房"} {
		t.Run(text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)

			reply := f.send(t, text)

			if reply == conflict || reply == unsupported || reply == workoutGuideMessage {
				t.Errorf("reply = %q, want the chat to fall through to the Q&A, not a fixed sentence", reply)
			}
			if len(f.qa.asked) != 1 {
				t.Errorf("qa calls = %d, want 1", len(f.qa.asked))
			}
			if len(f.workouts.Items) != 0 || f.fake.callCount() != 0 {
				t.Errorf("workouts=%+v strengthAI=%d, want none/0", f.workouts.Items, f.fake.callCount())
			}
		})
	}
}

// [F1215-08] 一句多日期：運動回現有固定句（決策 10c4920c A6：兩句常數值不改），不記、不叫重訓 AI.
func TestWorkoutConflictKeepsMessage(t *testing.T) {
	const want = "一次只能記一天的運動，請分開傳，例如「昨天 跑步 30 分鐘」"
	if dayConflictMessage != want {
		t.Fatalf("dayConflictMessage = %q, want the unchanged sentence %q", dayConflictMessage, want)
	}
	for _, text := range []string{"上週三跑步 30分鐘 昨天游泳 1 公里", "12/10 跑步 30分鐘 12/11 游泳 1 公里", "昨天 12/10 跑步 30分鐘"} {
		t.Run(text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			f.setNow(time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei))
			if reply := f.send(t, text); reply != want {
				t.Errorf("reply = %q, want %q", reply, want)
			}
			if len(f.workouts.Items) != 0 || f.fake.callCount() != 0 {
				t.Errorf("workouts = %+v, strengthAI = %d, want 0 and 0", f.workouts.Items, f.fake.callCount())
			}
		})
	}
}

// [F1215-44] 句中順帶講明天的打算（不在句首也不在句尾）：做完的那段照記、明天那段不記（決策 0183b061、2a70fb42 ②）；
// 句首的明天仍是計畫，不記.
func TestMidSentenceFutureNoteStillRecords(t *testing.T) {
	for _, tt := range []struct{ text, wantDay string }{
		{"今天臥推 3組10下 明天再練腿", "2026-12-03"},
		{"昨天去划船 兩組,明天再來兩組", "2026-12-02"},
		{"今天深蹲 3組10下 60公斤 明天休息", "2026-12-03"},
	} {
		t.Run(tt.text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			reply := f.send(t, tt.text)
			if len(f.workouts.Items) != 1 {
				t.Fatalf("workouts = %d (reply %q), want 1", len(f.workouts.Items), reply)
			}
			if got := taipeiDay(&f.workouts.Items[0]); got != tt.wantDay {
				t.Errorf("day = %s, want %s", got, tt.wantDay)
			}
		})
	}
	for _, tt := range []struct {
		text      string
		wantMeals int
	}{
		{"午餐吃了牛肉麵 明天再吃", 1},
		{"明天午餐吃便當", 0},
	} {
		t.Run(tt.text, func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
			reply := f.say(t, tt.text)
			if len(f.meals.Items) != tt.wantMeals {
				t.Errorf("meals = %d (reply %q), want %d", len(f.meals.Items), reply, tt.wantMeals)
			}
		})
	}
}

// donePromptRecorder [F1215-46] 記下送給重訓 AI 的請求，驗句中未來字之後那段沒被送去記錄.
type donePromptRecorder struct {
	next interface {
		Complete(context.Context, *ai.Request) ai.Result
	}
	prompts []string
}

func (p *donePromptRecorder) Complete(ctx context.Context, req *ai.Request) ai.Result {
	p.prompts = append(p.prompts, req.Prompt)
	return p.next.Complete(ctx, req)
}

// TestOnlyDonePartRecorded [F1215-46] 只記做完的那段（決策 2a70fb42 ②）：句中未來字之後的內容不送 AI、不記；
// 切完前段沒有可記的東西 = 計畫，不記（reviewer R2-01、testing-reality-checker TRC-S1215-R2-01 的句子）.
func TestOnlyDonePartRecorded(t *testing.T) {
	for _, tt := range []struct{ text, wantAI string }{
		{"今天臥推 3組10下 明天再練腿", `"今天臥推 3組10下"`},
		{"昨天去划船 兩組,明天再來兩組", `"昨天去划船 兩組"`},
		{"今天划船 3組10下 20分鐘 明天休息", `"今天划船 3組10下 20分鐘"`}, // 規則抓得到時間的組數句照舊走重訓 AI（F1203-13）
	} {
		t.Run("done/"+tt.text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			rec := &donePromptRecorder{next: f.fake}
			f.h.WithStrength(fitness.NewStrengthParser(rec))
			reply := f.send(t, tt.text)
			if len(f.workouts.Items) != 1 || len(rec.prompts) != 1 {
				t.Fatalf("workouts = %d, AI calls = %d (reply %q), want 1 and 1", len(f.workouts.Items), len(rec.prompts), reply)
			}
			if p := rec.prompts[0]; !strings.Contains(p, tt.wantAI) || strings.Contains(p, "明天") {
				t.Errorf("AI prompt %q: want only %s, no 明天", p, tt.wantAI)
			}
		})
	}
	// 做完的那段規則記得起來：只記那段的量（明天那段的距離 / 重訓不算進今天）.
	// 句中「下週X」附註：前面那段自己記得起來才切（F1215-46；前面沒訊號的整句照記，見 TestDayClarifyPickNeverReasks 的 ea8ee93a ②）.
	// [F1215-52] 下週附註在前、明天在後：明天切完，前段裡的下週附註照樣切.
	for _, text := range []string{"今天跑步30分鐘 明天游泳1公里", "今天跑步 30分鐘 明天深蹲 3組10下", "昨天跑步30分鐘 下週三跑5公里", "今天跑步30分鐘 下週三跑5公里 明天休息"} {
		t.Run("rule/"+text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			reply := f.send(t, text)
			if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 30 || f.workouts.Items[0].DistanceKM != 0 || f.fake.calls != 0 {
				t.Errorf("workouts = %+v, AI calls = %d (reply %q); want one 30-minute run, no distance, no AI", f.workouts.Items, f.fake.calls, reply)
			}
		})
	}
	// 做完的那段規則記不起來（游泳沒有時間）：明天那段的 30 分鐘、3組10下 不能補進來.
	for _, text := range []string{"今天游泳 3次 明天跑步 30分鐘", "今天游泳 3次 明天深蹲 3組10下"} {
		t.Run("nothing/"+text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			reply := f.send(t, text)
			if len(f.workouts.Items) != 0 || f.fake.calls != 0 {
				t.Errorf("workouts = %d, AI calls = %d (reply %q), want 0 and 0", len(f.workouts.Items), f.fake.calls, reply)
			}
		})
	}
	plans := []string{
		"今天休息 明天跑步 30分鐘",
		"昨天沒運動 明天去跑步30分鐘",
		"今天沒跑 明天會跑步30分鐘",
		"今天不練 明天深蹲 3組10下",
		"後天臥推50公斤 5下",
	}
	for _, text := range plans {
		t.Run("plan/"+text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			reply := f.send(t, text)
			if len(f.workouts.Items) != 0 || f.fake.calls != 0 || reply != dayFutureMessage {
				t.Errorf("workouts = %d, AI calls = %d, reply %q; want 0, 0, dayFutureMessage", len(f.workouts.Items), f.fake.calls, reply)
			}
		})
		t.Run("intent/"+text, func(t *testing.T) {
			f := aiT3bFixture(t, intent.LogWorkout, false, strengthSampleAnswer)
			turn := aiT3bSend(t, f, text)
			if len(f.workouts.Items) != 0 || f.strength.calls != 0 || len(turn.Replies) != 1 || turn.Replies[0][0].Text != dayFutureMessage {
				t.Errorf("workouts = %d, AI calls = %d, replies %+v; want 0, 0, dayFutureMessage", len(f.workouts.Items), f.strength.calls, turn.Replies)
			}
		})
	}
	t.Run("intent/今天跑步30分鐘 明天游泳1公里", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, "")
		aiT3bSend(t, f, "今天跑步30分鐘 明天游泳1公里")
		if len(f.workouts.Items) != 1 || f.workouts.Items[0].DurationMin != 30 || f.workouts.Items[0].DistanceKM != 0 {
			t.Errorf("workouts = %+v, want one 30-minute run without the 1 km", f.workouts.Items)
		}
	})
	for _, tt := range []struct{ text, wantAI, notAI string }{
		{"今天吃了便當 明天吃牛肉麵", "今天吃了便當", "牛肉麵"},
		{"今天午餐吃了便當 明天要吃火鍋", "今天午餐吃了便當", "火鍋"},
		{"今天午餐吃了便當 下週要吃火鍋", "今天午餐吃了便當", "火鍋"},
		{"今天午餐吃了便當 下週要吃火鍋 明天吃牛肉麵", "今天午餐吃了便當", "火鍋"}, // [F1215-52]
	} {
		t.Run("meal/"+tt.text, func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
			reply := f.say(t, tt.text)
			if len(f.ai.reqs) != 1 {
				t.Fatalf("AI calls = %d (reply %q), want 1", len(f.ai.reqs), reply)
			}
			p := f.ai.last().Prompt
			p = p[strings.LastIndex(p, "【使用者描述】")+len("【使用者描述】"):] // 系統指令本身有牛肉麵、火鍋的例子，只看使用者那段
			if strings.TrimSpace(p) != tt.wantAI || strings.Contains(p, tt.notAI) {
				t.Errorf("AI prompt %q: want %q, not %q", p, tt.wantAI, tt.notAI)
			}
		})
	}
	// 句中「下週X」附註前面只有日期、不像一餐：不切，整句照記（與運動的 ea8ee93a ② 同一條線）.
	t.Run("meal/昨天 下週要比賽 晚餐吃了雞腿便當", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("dinner", -1))
		reply := f.say(t, "昨天 下週要比賽 晚餐吃了雞腿便當")
		if len(f.ai.reqs) != 1 {
			t.Fatalf("AI calls = %d (reply %q), want 1", len(f.ai.reqs), reply)
		}
		p := f.ai.last().Prompt
		if p = p[strings.LastIndex(p, "【使用者描述】")+len("【使用者描述】"):]; !strings.Contains(p, "雞腿便當") {
			t.Errorf("AI prompt %q: want the whole sentence with 雞腿便當", p)
		}
	})
	// 切完只剩日期與餐別、或前面沒說吃過：是計畫，不叫 AI、不記.
	for _, text := range []string{"今天午餐 明天吃雞腿便當", "午餐 明天 吃雞腿便當", "午餐沒吃 明天吃牛肉麵"} {
		t.Run("mealPlan/"+text, func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
			reply := f.say(t, text)
			if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || !strings.Contains(reply, planReply) {
				t.Errorf("meals = %d, AI calls = %d, reply %q; want 0, 0, planReply", len(f.meals.Items), len(f.ai.reqs), reply)
			}
		})
	}
	// 日期照整句判：未來字之後還寫了別天 = 一句兩日，照舊拒收（不默默丟掉昨天那筆）.
	t.Run("twoDays/workout", func(t *testing.T) {
		f := newStrengthFixture(t, strengthSampleAnswer)
		reply := f.send(t, "今天跑步30分鐘 明天休息 昨天也跑了20分鐘")
		if len(f.workouts.Items) != 0 || reply != dayConflictMessage {
			t.Errorf("workouts = %d, reply %q; want 0, dayConflictMessage", len(f.workouts.Items), reply)
		}
	})
	t.Run("twoDays/intent", func(t *testing.T) {
		f := aiT3bFixture(t, intent.LogWorkout, false, strengthSampleAnswer)
		turn := aiT3bSend(t, f, "今天跑步30分鐘 明天休息 昨天也跑了20分鐘")
		if len(f.workouts.Items) != 0 || len(turn.Replies) != 1 || turn.Replies[0][0].Text != dayConflictMessage {
			t.Errorf("workouts = %d, replies %+v; want 0, dayConflictMessage", len(f.workouts.Items), turn.Replies)
		}
	})
	t.Run("twoDays/meal", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
		reply := f.say(t, "今天吃了便當 明天吃麵 昨天吃了水餃")
		if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || !strings.Contains(reply, mealDayConflictMessage) {
			t.Errorf("meals = %d, AI calls = %d, reply %q; want 0, 0, mealDayConflictMessage", len(f.meals.Items), len(f.ai.reqs), reply)
		}
	})
	// 重送同一則（10 分鐘內）：只記一次（重送比對的是同一段文字）.
	t.Run("resend/今天吃了便當 明天吃牛肉麵", func(t *testing.T) {
		f := newMealDateFixture(t, oneMealAnswer("lunch", 0), oneMealAnswer("lunch", 0))
		f.say(t, "今天吃了便當 明天吃牛肉麵")
		f.say(t, "今天吃了便當 明天吃牛肉麵")
		if len(f.meals.Items) != 1 || len(f.ai.reqs) != 1 {
			t.Errorf("meals = %d, AI calls = %d, want 1 and 1", len(f.meals.Items), len(f.ai.reqs))
		}
	})
	t.Run("add/再加一顆滷蛋 剛吃完 明天再吃", func(t *testing.T) {
		f := newMealFixture(t, noodleText, eggText)
		f.say(t, "午餐吃了牛肉麵")
		f.say(t, "再加一顆滷蛋 剛吃完 明天再吃")
		p := f.ai.last().Prompt
		if got := strings.TrimSpace(p[strings.LastIndex(p, "【使用者描述】")+len("【使用者描述】"):]); got != "吃了一顆滷蛋 剛吃完" {
			t.Errorf("add estimate got %q, want 吃了一顆滷蛋 剛吃完", got)
		}
	})
}

// TestFutureWithoutAnchorNotRecorded [F1215-47] 句中「明天」前面沒有今天 / 過去的日期（記餐另認「吃了 / 喝了」這類明說吃過的字）= 不是附註，
// 整句照舊判未來不記（security-engineer SE1215-R2-01 的句子；決策 10c4920c A1 的附註前提是「標準日期旁邊」）.
func TestFutureWithoutAnchorNotRecorded(t *testing.T) {
	for _, text := range []string{
		"那明天跑步30分鐘", "好 明天跑步30分鐘", "跑步30分鐘 明天早上", "跑步30分鐘 明天吧", "跑步30分鐘明天😀",
		"臥推 3組10下 明天做", "深蹲 3組10下 明天吧",
	} {
		t.Run(text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)
			reply := f.send(t, text)
			if len(f.workouts.Items) != 0 || f.fake.calls != 0 {
				t.Errorf("workouts = %d, AI calls = %d (reply %q), want 0 and 0", len(f.workouts.Items), f.fake.calls, reply)
			}
		})
	}
	for _, text := range []string{"午餐 明天吃牛肉麵", "晚餐吃牛肉麵 明天晚上"} {
		t.Run(text, func(t *testing.T) {
			f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
			reply := f.say(t, text)
			if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 || !strings.Contains(reply, planReply) {
				t.Errorf("meals = %d, AI calls = %d, reply %q; want 0, 0, planReply", len(f.meals.Items), len(f.ai.reqs), reply)
			}
		})
	}
}

// TestAnswerOnlyDonePart [F1215-46] 追問的回答（多久呢、做了幾組、份量補充）只取句中「明天…」之前那段：
// 前一句已經說了做過 / 吃過，回答裡的明天之後不送解析、不送 AI、不記（spec-verifier r1 入口 A / B / C）.
func TestAnswerOnlyDonePart(t *testing.T) {
	swim := func() *conversation.State {
		return &conversation.State{Type: conversation.TypeWorkoutDuration, Workout: &conversation.PendingWorkout{Activity: "游泳"}}
	}
	t.Run("duration/昨天 30分鐘 明天 1公里", func(t *testing.T) {
		f := putWorkoutState(t, swim())
		reply := f.send(t, "昨天 30分鐘 明天 1公里")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-13" || w.DurationMin != 30 || w.DistanceKM != 0 {
			t.Errorf("workout = %+v (day %s, reply %q), want 30 minutes on 12/13 without the 1 km", w, taipeiDay(&w), reply)
		}
	})
	t.Run("duration/30分鐘 下週三再游 1公里", func(t *testing.T) {
		f := putWorkoutState(t, swim())
		reply := f.send(t, "30分鐘 下週三再游 1公里")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-14" || w.DurationMin != 30 || w.DistanceKM != 0 {
			t.Errorf("workout = %+v (day %s, reply %q), want 30 minutes today without the 1 km", w, taipeiDay(&w), reply)
		}
	})
	// [F1215-54] 「多久呢」的回答：未來字前面沒有日期錨點 = 之後的計畫，不記（決策 94d9db97，同 0c097103 回到 e4c940c）.
	// [F1215-58] 中間多一個下週附註也一樣是計畫，不切成「30分鐘」記今天（security-engineer s1215b SE1215B-R2-02）.
	// 守 F1215-58 的是「30分鐘 下週三再游 明天繼續」（與前三列）：還原 answerCut 的錨點判斷，這幾列會紅.
	// 「30分鐘 下週三 明天早上」只守結果（不記），不守 F1215-58 也不守後段有日期那條 —— 兩者還原都照樣綠（testing-reality-checker s1215b TRC-S1215B-R3-02）.
	for _, a := range []string{"30分鐘 明天繼續", "30分鐘 明天早上", "30分鐘 後天下午", "30分鐘 下週三 明天早上", "30分鐘 下週三再游 明天繼續"} {
		t.Run("duration/"+a, func(t *testing.T) {
			f := putWorkoutState(t, swim())
			reply := f.send(t, a)
			if len(f.workouts.Items) != 0 || reply != dayFutureMessage {
				t.Errorf("workouts = %d, reply %q; want 0 and dayFutureMessage", len(f.workouts.Items), reply)
			}
		})
	}
	// [F1215-59] 原句講過日期（「昨天游泳」「今天游泳」）= 錨點：回答裡的明天是附註，記原句那天（決策 22466aff，SE1215B-R2-03）.
	for _, tt := range []struct {
		offset  int
		answer  string
		wantDay string
	}{
		{-1, "30分鐘 明天繼續", "2026-12-13"},
		{0, "30分鐘 明天早上", "2026-12-14"},
	} {
		t.Run("duration/stated "+tt.wantDay+" "+tt.answer, func(t *testing.T) {
			f := putWorkoutState(t, &conversation.State{
				Type: conversation.TypeWorkoutDuration, Workout: &conversation.PendingWorkout{Activity: "游泳", DayOffset: tt.offset, DayStated: true},
			})
			reply := f.send(t, tt.answer)
			w := f.oneWorkout(t)
			if taipeiDay(&w) != tt.wantDay || w.DurationMin != 30 {
				t.Errorf("workout = %+v (day %s, reply %q), want 30 minutes on %s", w, taipeiDay(&w), reply, tt.wantDay)
			}
		})
	}
	// [F1215-53] 切掉的後段另寫了日期：不切，整段交日期判斷 —— 前未來後過去 = 一次只能記一天、
	// 下週附註加昨天 = 記昨天、說不清楚的日期 = 出日期卡；NEVER 默默記成今天（987d1248 ②）.
	for _, a := range []string{"30分鐘 明天再游 昨天的", "30分鐘 明天還要游 是前天游的"} {
		t.Run("duration/"+a, func(t *testing.T) {
			f := putWorkoutState(t, swim())
			reply := f.send(t, a)
			if len(f.workouts.Items) != 0 || reply != dayConflictMessage {
				t.Errorf("workouts = %d, reply %q; want 0 and dayConflictMessage", len(f.workouts.Items), reply)
			}
		})
	}
	t.Run("duration/30分鐘 下週三再游 昨天的", func(t *testing.T) {
		f := putWorkoutState(t, swim())
		reply := f.send(t, "30分鐘 下週三再游 昨天的")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-13" || w.DurationMin != 30 {
			t.Errorf("workout = %+v (day %s, reply %q), want 30 minutes on 12/13", w, taipeiDay(&w), reply)
		}
	})
	for _, a := range []string{"30分鐘 明天再游 前幾天的", "30分鐘 明天再游 上週的", "30分鐘 下週三再游 前幾天的"} {
		t.Run("duration/"+a, func(t *testing.T) {
			f := putWorkoutState(t, swim())
			reply := f.send(t, a)
			if len(f.workouts.Items) != 0 || firstLine(reply) != dayClarifyPrompt {
				t.Errorf("workouts = %d, reply %q; want 0 and the day card", len(f.workouts.Items), reply)
			}
		})
	}
	// [F1215-57] 後段寫了早於 14 天的日期也是日期：不切，整段回 14 天固定句，NEVER 丟掉 11/20 記成今天（SE1215B-R2-01）.
	t.Run("duration/30分鐘 下週三再游 11/20的", func(t *testing.T) {
		f := putWorkoutState(t, swim())
		reply := f.send(t, "30分鐘 下週三再游 11/20的")
		if len(f.workouts.Items) != 0 || reply != dayTooOldMessage {
			t.Errorf("workouts = %d, reply %q; want 0 and dayTooOldMessage", len(f.workouts.Items), reply)
		}
	})
	t.Run("sets/3組10下 下週再練 11/20做的", func(t *testing.T) {
		f := newStrengthFixture(t, strengthSampleAnswer)
		f.setNow(workoutDateNow) // 11/20 要早於 14 天：時鐘釘在 12/14
		f.send(t, "深蹲60公斤")
		reply := f.send(t, "3組10下 下週再練 11/20做的")
		if len(f.workouts.Items) != 0 || reply != dayTooOldMessage {
			t.Errorf("workouts = %d, reply %q; want 0 and dayTooOldMessage", len(f.workouts.Items), reply)
		}
	})
	t.Run("mealClarify/排骨便當 下週再吃 是11/20的晚餐", func(t *testing.T) {
		f := newMealFixture(t, bentoClarify, porkBentoText)
		f.setNow(t, "2026-12-14 12:00") // 11/20 要早於 14 天
		f.say(t, "晚餐吃便當")
		reply := f.say(t, "排骨便當 下週再吃 是11/20的晚餐")
		if len(f.meals.Items) != 0 || !strings.Contains(reply, dayTooOldMessage) {
			t.Errorf("meals = %d, reply %q; want 0 and dayTooOldMessage", len(f.meals.Items), reply)
		}
	})
	t.Run("sets/3組10下 明天再練 昨天做的", func(t *testing.T) {
		f := newStrengthFixture(t, strengthSampleAnswer)
		f.send(t, "深蹲60公斤")
		reply := f.send(t, "3組10下 明天再練 昨天做的")
		if len(f.workouts.Items) != 0 || reply != dayConflictMessage {
			t.Errorf("workouts = %d, reply %q; want 0 and dayConflictMessage", len(f.workouts.Items), reply)
		}
	})
	t.Run("mealClarify/排骨便當 明天再吃 是昨天的晚餐", func(t *testing.T) {
		f := newMealFixture(t, bentoClarify, porkBentoText)
		f.say(t, "晚餐吃便當")
		reply := f.say(t, "排骨便當 明天再吃 是昨天的晚餐")
		if len(f.meals.Items) != 0 || !strings.Contains(reply, mealDayConflictMessage) {
			t.Errorf("meals = %d, reply %q; want 0 and mealDayConflictMessage", len(f.meals.Items), reply)
		}
	})
	t.Run("sets/3組10下 明天再練", func(t *testing.T) {
		f := newStrengthFixture(t, strengthSampleAnswer)
		rec := &donePromptRecorder{next: f.fake}
		f.h.WithStrength(fitness.NewStrengthParser(rec))
		if reply := f.send(t, "深蹲60公斤"); reply != strengthSetsAskMessage {
			t.Fatalf("first reply = %q, want strengthSetsAskMessage", reply)
		}
		reply := f.send(t, "3組10下 明天再練")
		if len(f.workouts.Items) != 1 || len(rec.prompts) != 1 {
			t.Fatalf("workouts = %d, AI calls = %d (reply %q), want 1 and 1", len(f.workouts.Items), len(rec.prompts), reply)
		}
		if p := rec.prompts[0]; !strings.Contains(p, "深蹲60公斤（補充：3組10下）") || strings.Contains(p, "明天") {
			t.Errorf("AI prompt %q: want the answer cut before 明天", p)
		}
	})
	t.Run("mealClarify/排骨便當 明天吃雞腿便當", func(t *testing.T) {
		f := newMealFixture(t, bentoClarify, porkBentoText)
		f.say(t, "晚餐吃便當")
		f.say(t, "排骨便當 明天吃雞腿便當")
		p := f.ai.last().Prompt
		if got := strings.TrimSpace(p[strings.LastIndex(p, "【使用者描述】")+len("【使用者描述】"):]); got != "晚餐吃便當（補充：排骨便當）" {
			t.Errorf("clarify estimate got %q, want 晚餐吃便當（補充：排骨便當）", got)
		}
	})
}
