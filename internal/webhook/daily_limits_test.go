package webhook

import (
	"chatbot-go/internal/storage/database/workout"
	"chatbot-go/internal/storage/storagetest"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type limitCase struct {
	name string
	get  func(DailyLimits) int64
	set  func(*DailyLimits, int64)
	want int64
}

// limitCases 七個上限方法與它們的預設（舊常數）.
func limitCases() []limitCase {
	return []limitCase{
		{"question", DailyLimits.question, func(l *DailyLimits, v int64) { l.Question = v }, 50},
		{"photo", DailyLimits.photo, func(l *DailyLimits, v int64) { l.Photo = v }, 30},
		{"intent", DailyLimits.intent, func(l *DailyLimits, v int64) { l.Intent = v }, 300},
		{"mealText", DailyLimits.mealText, func(l *DailyLimits, v int64) { l.MealText = v }, 60},
		{"recordEdit", DailyLimits.recordEdit, func(l *DailyLimits, v int64) { l.RecordEdit = v }, 40},
		{"geocode", DailyLimits.geocode, func(l *DailyLimits, v int64) { l.Geocode = v }, 60},
		{"strength", DailyLimits.strength, func(l *DailyLimits, v int64) { l.Strength = v }, 20},
	}
}

// [F1203-24] 零值（與負值）= 預設，逐項等於 50/30/300/60/40/60/20（意圖判斷 [F1204-08] 由 60 改 300，決策 2c44f4c4）.
func TestDailyLimitsDefaults(t *testing.T) {
	for _, g := range limitCases() {
		t.Run(g.name, func(t *testing.T) {
			if got := g.get(DailyLimits{}); got != g.want {
				t.Errorf("default = %d, want %d", got, g.want)
			}
			neg := DailyLimits{}
			g.set(&neg, -3)
			if got := g.get(neg); got != g.want {
				t.Errorf("negative must fall back to default: got %d, want %d", got, g.want)
			}
		})
	}
	if questionDailyLimit != 50 || photoDailyLimit != 30 || intentDailyLimit != 300 || textMealDailyLimit != 60 ||
		editDailyLimit != 40 || barePlaceDailyLimit != 60 || strengthDailyLimit != 20 {
		t.Error("default constants drifted from 50/30/300/60/40/60/20")
	}
	// [F1204-08] 分類逾時預設 5 秒（字面值；0 與負值都回預設），設了就用設的.
	for _, in := range []time.Duration{0, -time.Second} {
		if got := (DailyLimits{IntentTimeout: in}).intentTimeout(); got != 5*time.Second {
			t.Errorf("intentTimeout(%v) = %v, want default 5s", in, got)
		}
	}
	if got := (DailyLimits{IntentTimeout: 8 * time.Second}).intentTimeout(); got != 8*time.Second {
		t.Errorf("configured intentTimeout = %v, want 8s", got)
	}
}

// [F1203-24] 只設一項只改那一項，其他維持預設.
func TestDailyLimitsIndependent(t *testing.T) {
	for i, target := range limitCases() {
		t.Run(target.name, func(t *testing.T) {
			var l DailyLimits
			target.set(&l, 3)
			for j, g := range limitCases() {
				want := g.want
				if i == j {
					want = 3
				}
				if got := g.get(l); got != want {
					t.Errorf("%s = %d, want %d", g.name, got, want)
				}
			}
		})
	}
}

// [F1203-24] 問答上限 2：第 3 次不呼叫 AI，回覆印生效值 2（不是 50）.
func TestLimitsOverrideQuestionMessage(t *testing.T) {
	f := newQAFixture(t, "晚餐可以選雞胸肉沙拉。")
	f.h.WithLimits(DailyLimits{Question: 2})

	f.say(t, "晚餐吃什麼比較好")
	f.say(t, "晚餐吃什麼比較好")
	reply := f.say(t, "晚餐吃什麼比較好")

	if len(f.ai.asked) != 2 {
		t.Errorf("QA calls = %d, want 2", len(f.ai.asked))
	}
	if !strings.Contains(reply, "已達 2 次上限") || strings.Contains(reply, "50") {
		t.Errorf("reply must show the effective limit 2: %s", reply)
	}
}

// [F1203-24] 照片上限 2、修改上限 2：被擋時回覆印生效值.
func TestLimitsOverridePhotoAndEditMessage(t *testing.T) {
	t.Run("photo", func(t *testing.T) {
		api := newLineAPI(t, append(jpegHeader, make([]byte, 64)...))
		h, c := newFoodHandler(api.client, lunchJSON, &storagetest.Meals{})
		h.WithLimits(DailyLimits{Photo: 2})

		for range 3 {
			h.handleMessage(context.Background(), imageEvent())
		}

		if c.images != 2 {
			t.Errorf("analyzed images = %d, want 2", c.images)
		}
		if reply := api.lastReply(t); !strings.Contains(reply, "已達 2 張上限") || strings.Contains(reply, "30") {
			t.Errorf("reply must show the effective limit 2: %s", reply)
		}
	})
	t.Run("recordEdit", func(t *testing.T) {
		f := newEditFixture(t)
		f.h.WithLimits(DailyLimits{RecordEdit: 2})
		f.seedMeal(t, "U1", "麵包", 120, time.Now().Add(-time.Minute))
		f.plan.answers = []string{planNone, planNone, planNone}

		f.sayAs(t, "U1", "算錯了")
		f.sayAs(t, "U1", "算錯了")
		reply := f.sayAs(t, "U1", "算錯了")

		if got := f.planner.calls.Load(); got != 2 {
			t.Errorf("planner calls = %d, want 2", got)
		}
		if !strings.Contains(reply, "（2 次）") || strings.Contains(reply, "40") {
			t.Errorf("reply must show the effective limit 2: %s", reply)
		}
	})
}

// [F1203-24] 意圖、打字記餐、單打地名各設 2：各只被叫 2 次.
func TestLimitsOverrideIntentMealGeocode(t *testing.T) {
	t.Run("intent", func(t *testing.T) {
		f := newIntentFixture(t, answerJSON("none", "", "high"))
		f.h.assistant = nil
		f.h.WithLimits(DailyLimits{Intent: 2})
		for i := range 3 {
			f.say(t, fmt.Sprintf("我想請問地震通知的事情%d", i)) // [F1204-07] 不同的句子：同句快取命中不計次
		}
		if got := f.ai.count(); got != 2 {
			t.Errorf("intent AI calls = %d, want 2", got)
		}
	})
	t.Run("mealText", func(t *testing.T) {
		f := newMealFixture(t, noodleText, noodleText, noodleText)
		f.h.WithLimits(DailyLimits{MealText: 2})
		for i := range 3 {
			f.say(t, fmt.Sprintf("午餐吃了牛肉麵第%d號", i))
		}
		if len(f.ai.reqs) != 2 {
			t.Errorf("estimate calls = %d, want 2", len(f.ai.reqs))
		}
	})
	t.Run("geocode", func(t *testing.T) {
		// [F1204-09] 單打短句不再送地名服務（決策 ca1567e6），聊天路徑沒有地名服務次數可數；設定值仍映射到 geocode()，
		// 舊的「好喔好喔送 2 次」斷言改成：設了 2 就是 2、沒設是預設；同一句送 3 次地名服務 0 次.
		if got := (DailyLimits{Geocode: 2}).geocode(); got != 2 {
			t.Errorf("geocode limit = %d, want 2", got)
		}
		geo := bareGeo()
		f := newBareFixture(t, geo, answerJSON("none", "", "high"), true)
		f.h.WithLimits(DailyLimits{Geocode: 2})
		for range 3 {
			f.say(t, "好喔好喔")
		}
		if len(geo.calls) != 0 {
			t.Errorf("geocoder calls = %d, want 0 (bare short text never leaves the process)", len(geo.calls))
		}
	})
}

// [F1203-24] 重訓上限 2：第 3 句不叫 AI，依組數退路記成 text.
func TestLimitsOverrideStrength(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)
	f.h.WithLimits(DailyLimits{Strength: 2})

	f.send(t, strengthSample)
	f.send(t, strengthSample)
	reply := f.send(t, strengthSample)

	if n := f.fake.callCount(); n != 2 {
		t.Errorf("completer calls = %d, want 2", n)
	}
	last := f.workouts.Items[len(f.workouts.Items)-1]
	if len(f.workouts.Items) != 3 || last.Source != workout.SourceText {
		t.Errorf("third message must use the set-count fallback: n=%d last=%+v", len(f.workouts.Items), last)
	}
	mustContainAll(t, reply, "AI 暫時無法分析")
	if got := f.h.StrengthDailyLimit(); got != 2 {
		t.Errorf("StrengthDailyLimit() = %d, want 2", got)
	}
}
