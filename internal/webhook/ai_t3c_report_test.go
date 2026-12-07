package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/storage/database/workout"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

// aiT3cFailingWorkouts 讀取一律回錯的運動 repo（包住真的假件，其餘方法照舊）.
type aiT3cFailingWorkouts struct {
	WorkoutStore
}

func (aiT3cFailingWorkouts) FindByUserBetween(context.Context, string, time.Time, time.Time) ([]workout.Workout, error) {
	return nil, errors.New("boom")
}

// aiT3cLastRaw 夾具最後一則 reply 的原始 JSON.
func aiT3cLastRaw(t *testing.T, f *legacyGoldenFixture) string {
	t.Helper()
	raws := aiT3cRawReplies(t, f)
	if len(raws) == 0 {
		t.Fatal("no reply sent")
	}
	return raws[len(raws)-1]
}

// [F1204-15] show_report：report 封閉值對映既有四個回覆函式（回覆 = 同一夾具隨後直接呼叫該函式的回覆）；
// 前置不成立或值不在表內 → Declined → 問答；讀取失敗與按鈕同一句.
func TestShowReportRoute(t *testing.T) {
	uid := fromUser["userId"]
	direct := map[string]func(f *legacyGoldenFixture){
		"today_stats": func(f *legacyGoldenFixture) { f.h.replyTodayStats(context.Background(), uid, "tok") },
		"week_stats":  func(f *legacyGoldenFixture) { f.h.replyWeekStats(context.Background(), uid, "tok") },
		"today_meals": func(f *legacyGoldenFixture) { f.h.replyToday(context.Background(), uid, "tok") },
		"profile":     func(f *legacyGoldenFixture) { f.h.replyProfile(context.Background(), uid, "tok") },
	}
	cases := []struct{ id, text, report string }{
		{"D14-a", "週統計", "week_stats"},
		{"D14-b", "今天消耗", "today_stats"},
		{"D14-c", "熱量收支", "today_stats"},
		{"D14-d", "我的資料", "profile"},
		{"D4", "今天吃了什麼", "today_meals"},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			if isFixedCommand(tc.text) {
				t.Fatalf("%q is a fixed command and never reaches the classifier", tc.text)
			}
			f, c := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowReport, intent.ConfidenceHigh, map[string]string{"report": tc.report}))
			f.send(t, tc.text)
			if len(f.api.replies) != 1 {
				t.Fatalf("replies = %d, want 1", len(f.api.replies))
			}
			got := aiT3cLastRaw(t, f)
			direct[tc.report](f)
			if want := aiT3cLastRaw(t, f); got != want {
				t.Errorf("reply differs from the existing function's reply:\n got: %s\nwant: %s", got, want)
			}
			if c.count() != 1 || f.qa.count() != 0 || len(f.workouts.Items) != 0 || len(f.meals.Items) != 0 || len(f.profiles.Items) != 0 {
				t.Errorf("classifier=%d qa=%d writes=%d/%d/%d; want 1, 0, no writes",
					c.count(), f.qa.count(), len(f.workouts.Items), len(f.meals.Items), len(f.profiles.Items))
			}
		})
	}

	t.Run("report_not_in_table", func(t *testing.T) {
		for _, args := range []map[string]string{{"report": "monthly"}, {"report": ""}, {}} {
			f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowReport, intent.ConfidenceHigh, args))
			d := aiT3cDecision(intent.ShowReport, intent.ConfidenceHigh, args)
			if got := intentRoutes[intent.ShowReport].Handle(f.h, context.Background(), aiT3cMessage("月統計"), &d); got != routeDeclined {
				t.Errorf("args %v: route = %v, want routeDeclined", args, got)
			}
			if len(f.api.replies) != 0 {
				t.Errorf("args %v: declined route must not reply", args)
			}
		}
	})
	t.Run("repo_nil_declined", func(t *testing.T) {
		nils := []struct {
			name, report string
			unset        func(f *legacyGoldenFixture)
		}{
			{"workout_repo_nil_today_stats", "today_stats", func(f *legacyGoldenFixture) { f.h.workoutRepo = nil }},
			{"workout_repo_nil_week_stats", "week_stats", func(f *legacyGoldenFixture) { f.h.workoutRepo = nil }},
			{"meal_repo_nil_today_meals", "today_meals", func(f *legacyGoldenFixture) { f.h.mealRepo = nil }},
			{"profile_repo_nil_profile", "profile", func(f *legacyGoldenFixture) { f.h.profileRepo = nil }},
		}
		for _, tc := range nils {
			t.Run(tc.name, func(t *testing.T) {
				f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowReport, intent.ConfidenceHigh, map[string]string{"report": tc.report}))
				tc.unset(f)
				d := aiT3cDecision(intent.ShowReport, intent.ConfidenceHigh, map[string]string{"report": tc.report})
				if got := intentRoutes[intent.ShowReport].Handle(f.h, context.Background(), aiT3cMessage("統計"), &d); got != routeDeclined {
					t.Errorf("route = %v, want routeDeclined", got)
				}
				f.send(t, "我想看看我的紀錄")
				if f.qa.count() != 1 {
					t.Errorf("assistant calls = %d, want 1", f.qa.count())
				}
			})
		}
	})
	t.Run("low_confidence_declined", func(t *testing.T) {
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowReport, intent.ConfidenceLow, nil))
		d := aiT3cDecision(intent.ShowReport, intent.ConfidenceLow, map[string]string{"report": "week_stats"})
		if got := intentRoutes[intent.ShowReport].Handle(f.h, context.Background(), aiT3cMessage("週統計"), &d); got != routeDeclined {
			t.Errorf("route = %v, want routeDeclined", got)
		}
		if len(f.api.replies) != 0 {
			t.Errorf("low confidence must not reply")
		}
	})
	t.Run("read_error_same_as_button", func(t *testing.T) {
		f, c := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowReport, intent.ConfidenceHigh, map[string]string{"report": "week_stats"}))
		f.h.workoutRepo = aiT3cFailingWorkouts{WorkoutStore: f.workouts}
		d := aiT3cDecision(intent.ShowReport, intent.ConfidenceHigh, map[string]string{"report": "week_stats"})
		if got := intentRoutes[intent.ShowReport].Handle(f.h, context.Background(), aiT3cMessage("週統計"), &d); got != routeHandled {
			t.Errorf("route = %v, want routeHandled", got)
		}
		got := aiT3cLastRaw(t, f)
		f.h.replyWeekStats(context.Background(), uid, "tok")
		if want := aiT3cLastRaw(t, f); got != want {
			t.Errorf("read-error reply differs from the button's:\n got: %s\nwant: %s", got, want)
		}
		if c.count() != 0 || f.qa.count() != 0 {
			t.Errorf("classifier=%d qa=%d, want 0 and 0", c.count(), f.qa.count())
		}
	})
}

// [F1204-15] show_help：回與「說明」按鈕同一則（helpMessage + helpQuickReplies），問答 0 次；低信心 → Declined.
func TestShowHelpRoute(t *testing.T) {
	for _, text := range []string{"功能", "選單", "help", "?", "使用說明"} {
		t.Run(text, func(t *testing.T) {
			if isFixedCommand(text) {
				t.Fatalf("%q is a fixed command and never reaches the classifier", text)
			}
			f, c := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowHelp, intent.ConfidenceHigh, nil))
			turn := f.send(t, text)

			if len(turn.Replies) != 1 || len(turn.Replies[0]) != 1 {
				t.Fatalf("want one reply with one message, got %+v", turn.Replies)
			}
			msg := turn.Replies[0][0]
			if want := legacyGoldenNormalize(helpMessage); msg.Text != want {
				t.Errorf("text = %q, want helpMessage", msg.Text)
			}
			var wantQuick []string
			for _, it := range helpQuickReplies() {
				wantQuick = append(wantQuick, aiT3cQuickText(t, &it))
			}
			if !slices.Equal(msg.QuickReplies, wantQuick) {
				t.Fatalf("quick replies = %v, want %v", msg.QuickReplies, wantQuick)
			}
			if c.count() != 1 || f.qa.count() != 0 {
				t.Errorf("classifier=%d qa=%d, want 1 and 0", c.count(), f.qa.count())
			}
		})
	}
	t.Run("low_confidence_declined", func(t *testing.T) {
		f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.ShowHelp, intent.ConfidenceLow, nil))
		d := aiT3cDecision(intent.ShowHelp, intent.ConfidenceLow, nil)
		if got := intentRoutes[intent.ShowHelp].Handle(f.h, context.Background(), aiT3cMessage("功能"), &d); got != routeDeclined {
			t.Errorf("route = %v, want routeDeclined", got)
		}
		if len(f.api.replies) != 0 {
			t.Errorf("low confidence must not reply")
		}
	})
}

// aiT3cQuickText 快速回覆項目經 JSON 轉成與夾具解析相同的字串形式.
func aiT3cQuickText(t *testing.T, item *models.QuickReplyItem) string {
	t.Helper()
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal quick reply: %v", err)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("unmarshal quick reply: %v", err)
	}
	return legacyGoldenQuickItem(generic)
}
