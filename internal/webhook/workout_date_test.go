package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// [F1214-20][F1214-21][F1214-22] 運動句接上日期規則的端到端測試.
// 今天釘 2026-12-14（週一）12:00 台北；預期值（日期、首行、固定句）由規格與 GTD 決策推，不由實作觀測.

const (
	// workoutTooOldReply 與 dayTooOldMessage 同字：這裡寫字面值，常數被改掉時這個測試會紅.
	workoutTooOldReply = "只能補記今天起往前 14 天內的紀錄"
	// 「上週去健身房好累」沒有紀錄訊號：在 G2-C 提交（41e8a4a）上實測的回覆；日期規則接線前後必須相同.
	workoutChatBaselineRule = "助理的回答"
	workoutChatBaselineAI   = "問答的回答"
	workoutChatBaselineCls  = 1
)

var workoutDateNow = time.Date(2026, 12, 14, 12, 0, 0, 0, nutrition.Taipei)

// workoutPath 三條運動路徑：rule = 規則（AI 關）、strength = 重訓、ai = 分類 AI 判 log_workout.
type workoutPath string

const (
	pathRule     workoutPath = "rule"
	pathStrength workoutPath = "strength"
	pathAI       workoutPath = "ai"
)

// workoutPathRun 在 path 對應的夾具上送一句話，回傳寫入的紀錄與最後一則回覆文字.
func workoutPathRun(t *testing.T, path workoutPath, now time.Time, text string) (items []workout.Workout, reply string) {
	t.Helper()
	if path == pathAI {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = now
		f.say(t, text)
		got, _ := lastMessage(t, f.api)["text"].(string)
		return f.workouts.Items, got
	}
	f := newStrengthFixture(t)
	f.setNow(now)
	got := f.send(t, text)
	return f.workouts.Items, got
}

func TestWorkoutBackdatedLastWeekday(t *testing.T) {
	march := time.Date(2026, 3, 18, 12, 0, 0, 0, nutrition.Taipei) // 週三
	tests := []struct {
		name      string
		path      workoutPath
		now       time.Time
		text      string
		wantDay   string
		wantLabel string
	}{
		{"rule last wednesday", pathRule, workoutDateNow, "上週三跑步 30分鐘", "2026-12-09", "已記錄：12/9 的"},
		{"strength last wednesday", pathStrength, workoutDateNow, "上週三深蹲 60公斤 5下 3組", "2026-12-09", "已記錄：12/9 的"},
		{"ai last wednesday", pathAI, workoutDateNow, "上週三跑步 30分鐘", "2026-12-09", "已記錄：12/9 的"},
		{"rule three days ago", pathRule, workoutDateNow, "三天前跑步 30分鐘", "2026-12-11", "已記錄：12/11 的"},
		{"rule three days ago by 大前天", pathRule, workoutDateNow, "大前天跑步 30 分鐘", "2026-12-11", "已記錄：12/11 的"},
		// pinned-march：時鐘釘在 3/18（週三），結果不同於真實時鐘的任何一天，守「dayRoute / 規則路徑用的是注入的時鐘」.
		{"pinned-march rule", pathRule, march, "上週三跑步 30分鐘", "2026-03-11", "已記錄：3/11 的"},
		{"pinned-march strength", pathStrength, march, "上週三深蹲 60公斤 5下 3組", "2026-03-11", "已記錄：3/11 的"},
		{"pinned-march ai", pathAI, march, "上週三跑步 30分鐘", "2026-03-11", "已記錄：3/11 的"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, reply := workoutPathRun(t, tt.path, tt.now, tt.text)
			if len(items) != 1 {
				t.Fatalf("workouts = %+v, want exactly 1 (reply %q)", items, reply)
			}
			if got := taipeiDay(&items[0]); got != tt.wantDay {
				t.Errorf("day = %s, want %s", got, tt.wantDay)
			}
			if got := firstLine(reply); !strings.Contains(got, tt.wantLabel) {
				t.Errorf("first line = %q, want it to contain %q", got, tt.wantLabel)
			}
		})
	}
}

// vagueCardState 斷言 userID U1 的狀態是日期反問卡，回傳它.
func vagueCardState(t *testing.T, h *WebhookHandler) *conversation.State {
	t.Helper()
	st, err := h.convManager.Get(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestWorkoutVagueAsksDay(t *testing.T) {
	for _, path := range []workoutPath{pathRule, pathAI} {
		for _, text := range []string{"上週跑步 30分鐘", "週三跑步 30分鐘", "週三晚上跑步 30 分鐘"} {
			t.Run(string(path)+" "+text, func(t *testing.T) {
				var (
					items []workout.Workout
					reply string
					st    *conversation.State
				)
				if path == pathAI {
					f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
					f.now = workoutDateNow
					f.say(t, text)
					items, st = f.workouts.Items, aiT3eState(t, f.h)
					reply, _ = lastMessage(t, f.api)["text"].(string)
				} else {
					f := newStrengthFixture(t)
					f.setNow(workoutDateNow)
					reply = f.send(t, text)
					items, st = f.workouts.Items, vagueCardState(t, f.h)
				}
				if len(items) != 0 {
					t.Errorf("workouts = %+v, want 0", items)
				}
				want := "是哪一天？" // 規則路徑的問句不加原句.
				if path == pathAI {
					want = "「" + text + "」是哪一天？"
				}
				if reply != want {
					t.Errorf("reply = %q, want %q", reply, want)
				}
				if st == nil || st.Type != conversation.TypeDayClarify || st.DayClarify == nil || st.DayClarify.Intent != intent.LogWorkout {
					t.Errorf("state = %+v, want day_clarify with log_workout", st)
				}
			})
		}
	}

	// 沒有紀錄訊號的閒聊：行為與接線前（G2-C 提交 41e8a4a）相同，不出日期卡.
	t.Run("rule chat without a record signal is unchanged", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		reply := f.send(t, "上週去健身房好累")
		if reply != workoutChatBaselineRule {
			t.Errorf("reply = %q, want the pre-change reply %q", reply, workoutChatBaselineRule)
		}
		if st := vagueCardState(t, f.h); st != nil {
			t.Errorf("state = %+v, want none (no date card)", st)
		}
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want 0", f.workouts.Items)
		}
	})
	t.Run("ai chat without a record signal is unchanged", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = workoutDateNow
		f.say(t, "上週去健身房好累")
		if reply, _ := lastMessage(t, f.api)["text"].(string); reply != workoutChatBaselineAI {
			t.Errorf("reply = %q, want the pre-change reply %q", reply, workoutChatBaselineAI)
		}
		if st := aiT3eState(t, f.h); st != nil {
			t.Errorf("state = %+v, want none (no date card)", st)
		}
		if f.cls.count() != workoutChatBaselineCls || len(f.workouts.Items) != 0 {
			t.Errorf("classifier calls = %d workouts = %d, want %d/0", f.cls.count(), len(f.workouts.Items), workoutChatBaselineCls)
		}
	})
}

func TestWorkoutDayClarifyPickWritesThatDay(t *testing.T) {
	f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
	f.now = workoutDateNow
	f.say(t, "上週跑步 30分鐘")
	if text, _ := lastMessage(t, f.api)["text"].(string); text != "「上週跑步 30分鐘」是哪一天？" {
		t.Fatalf("first reply = %q, want the date card", text)
	}
	callsBefore := f.cls.count()
	repliesBefore := len(f.api.replies)

	f.tapButton("12/10")

	if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-10" {
		t.Fatalf("workouts = %+v, want 1 on 2026-12-10", f.workouts.Items)
	}
	if st := aiT3eState(t, f.h); st != nil {
		t.Errorf("state = %+v, want cleared", st)
	}
	if got := f.cls.count(); got != callsBefore {
		t.Errorf("classifier calls = %d, want %d (no extra call on the pick)", got, callsBefore)
	}
	if len(f.api.replies) != repliesBefore+1 {
		t.Errorf("replies = %d, want %d (exactly one answer, no second card)", len(f.api.replies), repliesBefore+1)
	}
	if text, _ := lastMessage(t, f.api)["text"].(string); prUnquoted(text) == "是哪一天？" || !strings.Contains(firstLine(text), "已記錄：12/10 的") {
		t.Errorf("last reply = %q, want a 12/10 recorded reply", text)
	}
}

func TestWorkoutDayClarifyThenStrengthSets(t *testing.T) {
	lastText := func(f *aiT3eFix) string {
		text, _ := lastMessage(t, f.api)["text"].(string)
		return text
	}
	wantState := func(t *testing.T, f *aiT3eFix, want conversation.StateType) {
		t.Helper()
		if st := aiT3eState(t, f.h); st == nil || st.Type != want {
			t.Fatalf("state = %+v, want %s", st, want)
		}
	}
	wantDone := func(t *testing.T, f *aiT3eFix) {
		t.Helper()
		if len(f.workouts.Items) != 1 || taipeiDay(&f.workouts.Items[0]) != "2026-12-10" {
			t.Fatalf("workouts = %+v, want 1 on 2026-12-10 (date kept through the sets question)", f.workouts.Items)
		}
		if st := aiT3eState(t, f.h); st != nil {
			t.Errorf("state = %+v, want cleared", st)
		}
	}

	// 規格 Risk 3：卡片先出（有紀錄訊號 10下），按了日期之後句子還缺組數 → 回問組數 → 答完記到 12/10.
	t.Run("card first, then the sets question", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = workoutDateNow
		f.say(t, "上週槓鈴 20公斤 空槓 10下")
		if got := lastText(f); got != "「上週槓鈴 20公斤 空槓 10下」是哪一天？" {
			t.Fatalf("first reply = %q, want the date card", got)
		}
		f.tapButton("12/10")
		if got := lastText(f); got != "「12/10 槓鈴 20公斤 空槓 10下」"+strengthSetsAskMessage {
			t.Fatalf("after the pick reply = %q, want the sets question", got)
		}
		wantState(t, f, conversation.TypeStrengthSets)
		if len(f.workouts.Items) != 0 {
			t.Fatalf("workouts = %+v, want 0 before the sets answer", f.workouts.Items)
		}
		f.tapButton("3組")
		wantDone(t, f)
	})
	// 沒有紀錄訊號（只有重量）的句子不出卡、先問組數；答完（有了訊號）才出卡，按日期後記到那天.
	t.Run("sets question first, then the card", func(t *testing.T) {
		f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
		f.now = workoutDateNow
		f.say(t, "上週深蹲 60公斤")
		if got := lastText(f); got != "「上週深蹲 60公斤」"+strengthSetsAskMessage {
			t.Fatalf("first reply = %q, want the sets question (no record signal, no card yet)", got)
		}
		f.tapButton("3組")
		if got := lastText(f); got != "是哪一天？" {
			t.Fatalf("after the sets answer reply = %q, want the date card", got)
		}
		wantState(t, f, conversation.TypeDayClarify)
		f.tapButton("12/10")
		wantDone(t, f)
	})
}

func TestWorkoutTooOldFixedReply(t *testing.T) {
	for _, path := range []workoutPath{pathRule, pathAI} {
		// [F1215-02] 59231199 ①：單獨「上個月」不是標準寫法（改問是哪一天）；太舊的標準寫法用「上個月10號」（= 11/10）.
		for _, text := range []string{"11/29 跑步 30分鐘", "上個月10號跑步 30分鐘"} {
			t.Run(string(path)+" "+text, func(t *testing.T) {
				if path == pathAI {
					f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
					f.now = workoutDateNow
					f.say(t, text)
					reply, _ := lastMessage(t, f.api)["text"].(string)
					if reply != workoutTooOldReply || len(f.workouts.Items) != 0 || f.strength.calls != 0 {
						t.Errorf("reply = %q workouts = %d strengthAI = %d, want the too-old sentence / 0 / 0", reply, len(f.workouts.Items), f.strength.calls)
					}
					return
				}
				f := newStrengthFixture(t, strengthSampleAnswer)
				f.setNow(workoutDateNow)
				reply := f.send(t, text)
				if reply != workoutTooOldReply || len(f.workouts.Items) != 0 || f.fake.callCount() != 0 {
					t.Errorf("reply = %q workouts = %d strengthAI = %d, want the too-old sentence / 0 / 0", reply, len(f.workouts.Items), f.fake.callCount())
				}
			})
		}
	}
}

func TestWorkoutNextPeriodE2E(t *testing.T) {
	t.Run("future and note sentences", func(t *testing.T) {
		for _, text := range []string{
			"下個星期三跑步 30分鐘", "下個禮拜跑步 30分鐘",
			"跑步 30分鐘 下週末", "跑步 30分鐘 下週三。", "跑步 30分鐘 下週三！", "跑步 30分鐘（下週三）",
		} {
			items, reply := workoutPathRun(t, pathRule, workoutDateNow, text)
			if len(items) != 0 || reply != dayFutureMessage {
				t.Errorf("%q: workouts = %d reply = %q, want 0 / dayFutureMessage", text, len(items), reply)
			}
		}
	})
	tests := []struct {
		path    workoutPath
		text    string
		wantDay string
	}{
		{pathRule, "今天跑步 30分鐘，比賽在下週三。", "2026-12-14"},
		{pathRule, "昨天跑步 30分鐘，比賽在下週三！", "2026-12-13"},
		{pathStrength, "今天深蹲 60公斤 5下 3組，比賽在下週末", "2026-12-14"},
		{pathRule, "下週的比賽 我今天跑步30分鐘", "2026-12-14"},            // [F1224-32]
		{pathStrength, "下週的比賽 我昨天深蹲 60公斤 5下 3組", "2026-12-13"}, // [F1224-32]
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			items, reply := workoutPathRun(t, tt.path, workoutDateNow, tt.text)
			if len(items) != 1 || taipeiDay(&items[0]) != tt.wantDay {
				t.Errorf("workouts = %+v (reply %q), want 1 on %s", items, reply, tt.wantDay)
			}
		})
	}
}

// putWorkoutState 直接放一筆對話狀態（不經 askDuration），回傳夾具.
func putWorkoutState(t *testing.T, st *conversation.State) *strengthFixture {
	t.Helper()
	f := newStrengthFixture(t)
	f.setNow(workoutDateNow)
	if err := f.h.convManager.Set(context.Background(), "U1", st); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPendingDurationKeepsDay(t *testing.T) {
	t.Run("duration answer keeps the offset", func(t *testing.T) {
		f := putWorkoutState(t, &conversation.State{
			Type: conversation.TypeWorkoutDuration, Workout: &conversation.PendingWorkout{Activity: "跑步", DayOffset: -1},
		})
		f.send(t, "30分鐘")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-13" || w.Activity != "跑步" || w.DurationMin != 30 {
			t.Errorf("workout = %+v (day %s), want 跑步 30 分 on 2026-12-13", w, taipeiDay(&w))
		}
	})
	// 真的會走到 recordWorkout 的「有金額、算不出熱量 → 問多久」（fitness_handler.go 的 askDuration 呼叫之一）的輸入：
	// 探針見 evidence-g2w/g2w-probe441.txt（游泳 1公里 沒有時間與體重可算）.
	t.Run("amount without calories asks how long then keeps the day", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.setNow(workoutDateNow)
		if reply := f.send(t, "昨天游泳 1公里"); reply != "游泳多久呢？" {
			t.Fatalf("first reply = %q, want 游泳多久呢？", reply)
		}
		if st := vagueCardState(t, f.h); st == nil || st.Type != conversation.TypeWorkoutDuration || st.Workout == nil || st.Workout.DayOffset != -1 {
			t.Fatalf("state = %+v, want workout_duration with DayOffset -1", st)
		}
		f.send(t, "30分鐘")
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-13" || w.Activity != "游泳" {
			t.Errorf("workout = %+v (day %s), want 游泳 on 2026-12-13", w, taipeiDay(&w))
		}
	})
	t.Run("confirm keeps the offset", func(t *testing.T) {
		f := putWorkoutState(t, &conversation.State{
			Type: conversation.TypeWorkoutConfirm, Workout: &conversation.PendingWorkout{Activity: "跑步", DurationMin: 30, DayOffset: -5},
		})
		f.send(t, keywordConfirm)
		w := f.oneWorkout(t)
		if taipeiDay(&w) != "2026-12-09" {
			t.Errorf("workout day = %s, want 2026-12-09", taipeiDay(&w))
		}
	})
}

func TestPendingDurationOldStateDefaultsToday(t *testing.T) {
	var st conversation.State
	if err := json.Unmarshal([]byte(`{"type":"workout_duration","regions":null,"workout":{"activity":"跑步"}}`), &st); err != nil {
		t.Fatal(err)
	}
	f := putWorkoutState(t, &st)
	f.send(t, "30分鐘")
	w := f.oneWorkout(t)
	if taipeiDay(&w) != "2026-12-14" || w.DurationMin != 30 {
		t.Errorf("workout = %+v (day %s), want 30 min on 2026-12-14", w, taipeiDay(&w))
	}
}

// tooOldPhraseRun 在規則與 AI 兩條運動路徑送 text，斷言回固定句、0 筆寫入.
func tooOldPhraseRun(t *testing.T, text string) {
	t.Helper()
	for _, path := range []workoutPath{pathRule, pathAI} {
		t.Run(string(path)+" "+text, func(t *testing.T) {
			if path == pathAI {
				f := newAiT3eFix(t, aiT3eHigh(intent.LogWorkout))
				f.now = workoutDateNow
				f.say(t, text)
				reply, _ := lastMessage(t, f.api)["text"].(string)
				if reply != workoutTooOldReply || len(f.workouts.Items) != 0 {
					t.Errorf("reply = %q workouts = %d, want the too-old sentence / 0", reply, len(f.workouts.Items))
				}
				return
			}
			f := newStrengthFixture(t, strengthSampleAnswer)
			f.setNow(workoutDateNow)
			reply := f.send(t, text)
			if reply != workoutTooOldReply || len(f.workouts.Items) != 0 {
				t.Errorf("reply = %q workouts = %d, want the too-old sentence / 0", reply, len(f.workouts.Items))
			}
		})
	}
}

// [F1214-31] 「一個月前」整句沒有其他日期 → 固定句、不寫入.
// [F1215-03] 59231199 ①：「一個月前」不是標準寫法（改問是哪一天）；太舊的標準寫法用「30天前」.
func TestWorkoutOldPhraseTooOld(t *testing.T) {
	tooOldPhraseRun(t, "30天前跑步30分鐘")
}

// [F1214-32] 「105天前」整串讀成 105 → 固定句、不寫入（不得讀成 5 天前）.
func TestWorkoutDaysAgoTooOld(t *testing.T) {
	tooOldPhraseRun(t, "105天前跑步30分鐘")
}
