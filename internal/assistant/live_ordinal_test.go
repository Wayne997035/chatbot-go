//go:build liveeval

package assistant

// 「第 N 餐」的真模型重播：照正式環境的供應商設定呼叫真的 AI；平常的 go test 與 CI 不會編進來，手動執行：
//   go test -tags liveeval ./internal/assistant/ -run TestLiveEditOrdinal

import (
	"chatbot-go/internal/storage/database/meal"
	"context"
	"testing"
	"time"
)

const liveOrdinalRuns = 5

// liveOrdinalMeals 今天四餐（早餐 08:00、午餐 12:00、下午茶 15:00、晚餐 18:00），每餐都有芹菜；now 是今天 20:00.
func liveOrdinalMeals(now time.Time) []meal.Meal {
	at := func(id, mealType, other string, hour int) meal.Meal {
		m := meal.Meal{
			ID: id, UserID: "U1", Version: 1, MealType: mealType, Source: meal.SourceText,
			EatenAt: now.Add(time.Duration(hour-20) * time.Hour),
			Items: []meal.FoodItem{
				{Name: other, Portion: "1份", Nutrients: meal.Nutrients{Calories: 400}},
				{Name: "芹菜", Portion: "1份", Nutrients: meal.Nutrients{Calories: 20}},
			},
		}
		m.CreateTime = m.EatenAt
		m.Recalc()
		return m
	}
	return []meal.Meal{
		at("breakfast", "breakfast", "蛋餅", 8),
		at("lunch", "lunch", "雞腿便當", 12),
		at("tea", "snack", "紅豆湯", 15),
		at("dinner", "dinner", "牛肉麵", 18),
	}
}

// TestLiveEditOrdinal [F1225-13] 每句跑 liveOrdinalRuns 次，每次都要出提議且改到指定那一餐；出候選卡不算過.
func TestLiveEditOrdinal(t *testing.T) {
	router, order := liveRouter(t)
	now := liveRegroupNow()
	for _, c := range []struct{ say, want string }{
		{"第二餐的芹菜拿掉", "lunch"},
		{"第一餐改成 300 大卡", "breakfast"},
	} {
		t.Run(c.say, func(t *testing.T) {
			for run := 1; run <= liveOrdinalRuns; run++ {
				tc := &editCase{name: "ordinal", say: c.say, meals: liveOrdinalMeals(now)}
				a := liveEditAssistant(t, router, order, "", tc, now)
				livePace()
				out, err := a.PlanEdit(context.Background(), "U1", c.say)
				if err != nil {
					t.Fatalf("PlanEdit: %v", err)
				}
				t.Logf("第 %d 次 Outcome: kind=%d reason=%q%s", run, out.Kind, out.Reason, describeOutcome(out))
				if !isProposal(out) || out.Proposal.RecordID != c.want {
					t.Errorf("紅：第 %d 次沒有出 %s 那一餐的提議%s", run, c.want, describeOutcome(out))
				}
			}
		})
	}
}
