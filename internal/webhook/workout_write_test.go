package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/storage/database/workout"
	"chatbot-go/internal/storage/storagetest"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// goldenRecordWorkoutReply [F1203-16] 「跑步 30 分鐘」（體重 60、當日無其他紀錄）在重構前（563f56d）實跑得到的整則回覆 JSON
// （文字全文 + quick reply 按鈕與順序）；重構前後必須逐字相同.
const goldenRecordWorkoutReply = `{"messages":[{"quickReply":{"items":[{"action":{"label":"今日統計","text":"今日統計","type":"message"},"type":"action"},{"action":{"label":"本週統計","text":"本週統計","type":"message"},"type":"action"},{"action":{"label":"刪除這筆","text":"刪除上一筆運動","type":"message"},"type":"action"}]},"text":"✅ 已記錄：跑步 30 分鐘\n消耗約 249 大卡（以體重 60 公斤計算）\n今日運動共消耗 249 大卡","type":"text"}],"replyToken":"tok"}`

// [F1203-16] 16g 一般運動舊路徑的回覆文字與按鈕順序重構前後不變.
func TestRecordWorkoutReplyGolden(t *testing.T) {
	f := newFitnessFixture(t)
	f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 60}
	got := f.say(t, "跑步 30 分鐘")
	if got != goldenRecordWorkoutReply {
		t.Errorf("reply changed.\n got: %s\nwant: %s", got, goldenRecordWorkoutReply)
	}
}

// flakyWorkouts [F1203-16] 可注入 Insert 與 FindByUserBetween 失敗的運動儲存庫.
type flakyWorkouts struct {
	*storagetest.Workouts
	insertErr error
	listErr   error
}

func (f *flakyWorkouts) Insert(ctx context.Context, w *workout.Workout) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	return f.Workouts.Insert(ctx, w)
}

func (f *flakyWorkouts) FindByUserBetween(ctx context.Context, userID string, from, to time.Time) ([]workout.Workout, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.Workouts.FindByUserBetween(ctx, userID, from, to)
}

// writePath 一般運動（規則）與重訓（AI 成功）兩條寫入路徑.
type writePath struct {
	name string
	act  func(h *WebhookHandler, calories float64)
}

func writePaths() []writePath {
	return []writePath{
		{"rule_workout", func(h *WebhookHandler, calories float64) {
			h.recordWorkout(context.Background(), "U1", "tok", &fitness.Parsed{
				Activity: fitness.ActivityByName("跑步"), DurationMin: 30, Calories: calories,
			}, workout.SourceText, workoutDay{})
		}},
		{"strength_ai", func(h *WebhookHandler, _ float64) {
			res := &fitness.StrengthResult{
				Kind: fitness.StrengthKindStrength, Exercises: []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}},
			}
			h.recordStrength(context.Background(), "U1", "tok", res, 30, nil, 0)
		}},
	}
}

func newFlakyFixture(t *testing.T) (*fitnessFixture, *flakyWorkouts) {
	t.Helper()
	f := newFitnessFixture(t)
	f.profiles.Items["U1"] = profile.Profile{UserID: "U1", WeightKG: 60}
	fw := &flakyWorkouts{Workouts: f.workouts}
	f.h.WithFitness(fw, f.profiles)
	return f, fw
}

// seedWorkout 今天已有一筆 200 大卡的紀錄.
func seedWorkout(t *testing.T, f *fitnessFixture) {
	t.Helper()
	now := time.Now()
	if err := f.workouts.Insert(context.Background(), &workout.Workout{
		UserID: "U1", Activity: "走路", DurationMin: 30, Calories: 200, DoneAt: now, CreateTime: now,
	}); err != nil {
		t.Fatal(err)
	}
}

// [F1203-16] 16f Insert 回錯：兩條路徑都回「記錄失敗，請稍後再試」，不含「已記錄」，也沒有寫進資料.
func TestWriteHelperInsertErrorReply(t *testing.T) {
	for _, p := range writePaths() {
		t.Run(p.name, func(t *testing.T) {
			f, fw := newFlakyFixture(t)
			fw.insertErr = errors.New("mongo down")
			p.act(f.h, 0)
			reply := f.api.lastReply(t)
			if !strings.Contains(reply, "記錄失敗，請稍後再試") {
				t.Errorf("reply missing failure sentence: %s", reply)
			}
			if strings.Contains(reply, "已記錄") {
				t.Errorf("reply must not claim recorded: %s", reply)
			}
			if len(f.workouts.Items) != 0 {
				t.Errorf("workouts = %+v, want none", f.workouts.Items)
			}
		})
	}
}

// [F1203-21] 21a 今日合計讀不到：回覆照樣「已記錄」，但不印「今日運動共消耗」（不得印成只有這一筆的錯數字）.
func TestTodayTotalUnknownOmitsLine(t *testing.T) {
	for _, p := range writePaths() {
		t.Run(p.name, func(t *testing.T) {
			f, fw := newFlakyFixture(t)
			seedWorkout(t, f)
			fw.listErr = errors.New("mongo timeout")
			p.act(f.h, 100)
			reply := f.api.lastReply(t)
			if !strings.Contains(reply, "已記錄") {
				t.Errorf("reply missing 已記錄: %s", reply)
			}
			if strings.Contains(reply, "今日運動共消耗") {
				t.Errorf("reply must omit the today-total line when the read failed: %s", reply)
			}
		})
	}
}

// [F1203-21] 21b 讀取成功：印出含舊紀錄的合計（一般運動 200+100=300 大卡；重訓 200+這筆實存的熱量）.
func TestTodayTotalKnownShowsSum(t *testing.T) {
	for _, p := range writePaths() {
		t.Run(p.name, func(t *testing.T) {
			f, _ := newFlakyFixture(t)
			seedWorkout(t, f)
			p.act(f.h, 100)
			reply := f.api.lastReply(t)
			if len(f.workouts.Items) != 2 {
				t.Fatalf("workouts = %+v, want 2", f.workouts.Items)
			}
			added := f.workouts.Items[1].Calories
			if p.name == "rule_workout" && added != 100 {
				t.Fatalf("rule path stored calories = %v, want 100", added)
			}
			want := fmt.Sprintf("今日運動共消耗 %.0f 大卡", 200+added)
			if !strings.Contains(reply, want) {
				t.Errorf("reply missing %q: %s", want, reply)
			}
		})
	}
}
