package webhook

import (
	"chatbot-go/internal/storage/database/workout"
	"chatbot-go/internal/storage/storagetest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	strengthAnswerNone  = `{"kind":"none"}`
	strengthAnswerOther = `{"kind":"other"}`
)

// strengthAnswerOf 一個動作的重訓回答（total_minutes 由呼叫端指定）.
func strengthAnswerOf(exercisesJSON string, totalMinutes int) string {
	return `{"kind":"strength","exercises":[` + exercisesJSON + `],"total_minutes":` + strconv.Itoa(totalMinutes) + `,"comment":"整體量適中。"}`
}

// [F1203-06] AC-13 AI 說不是重訓：不記運動、不回教學句、落到問答；AI 答了非重訓（Kind 非空）與「AI 失敗」要分開處理.
func TestNonWorkoutSetsSentenceFallsThroughToQA(t *testing.T) {
	t.Run("sofa sentence with kind none", func(t *testing.T) {
		f := newStrengthFixture(t, strengthAnswerNone)

		reply := f.send(t, "我買了兩組沙發")

		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
		if reply == workoutGuideMessage || len(f.qa.asked) != 1 {
			t.Errorf("must fall through to QA once, not the guide: reply=%q qa=%d", reply, len(f.qa.asked))
		}
	})
	t.Run("squat 3 sets with kind none is not recorded", func(t *testing.T) {
		f := newStrengthFixture(t, strengthAnswerNone)

		f.send(t, "深蹲 3組")

		if len(f.workouts.Items) != 0 {
			t.Errorf("an AI answer of none must not be turned into a 3-minute record: %+v", f.workouts.Items)
		}
		if len(f.qa.asked) != 1 {
			t.Errorf("qa calls = %d, want 1", len(f.qa.asked))
		}
	})
	t.Run("squat 3 sets with AI failure is recorded by the set count", func(t *testing.T) {
		f := newStrengthFixture(t)

		f.send(t, "深蹲 3組")

		w := f.oneWorkout(t)
		if w.Activity != "重訓" || w.DurationMin != 3 || w.Source != workout.SourceText {
			t.Errorf("workout = %+v, want 重訓 3 分 Source=text", w)
		}
	})
}

// [F1203-06] AC-14 含「吃」的句子不叫重訓 AI（PassesGate 先擋）.
func TestMealWithSetsWordSkipsStrengthAI(t *testing.T) {
	f := newStrengthFixture(t, strengthSampleAnswer)

	f.send(t, "我吃了兩組壽司")

	if n := f.fake.callCount(); n != 0 {
		t.Errorf("strength completer calls = %d, want 0", n)
	}
	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %+v, want none", f.workouts.Items)
	}
}

// [F1203-06] AC-15 沒有重訓訊號（動作詞或重訓/划船）的句子，AI 失敗也不能被組數規則記成運動.
func TestFallbackRequiresStrengthSignal(t *testing.T) {
	f := newStrengthFixture(t)

	f.send(t, "我買了兩組沙發")

	if len(f.workouts.Items) != 0 {
		t.Errorf("workouts = %+v, want none (2 sets of sofa is not a workout)", f.workouts.Items)
	}
	if len(f.qa.asked) != 1 {
		t.Errorf("qa calls = %d, want 1", len(f.qa.asked))
	}
}

// [F1203-06] AC-16 重訓句型不送第三方地名服務；真的地名照舊送.
func TestStrengthPhraseNotSentToGeocoder(t *testing.T) {
	tests := []struct {
		text      string
		wantCalls []string
	}{
		{"深蹲 3組10下", nil},
		{"深蹲 3組", nil},
		// [F1203-56] SE-R2-01 身體資料問句不送第三方地名服務（R1-01 的問句守門讓它們落到單打地名路徑）.
		{"體重70嗎", nil},
		{"身高170嗎", nil},
		// 單位型身體數字同樣不外送；單獨的「女」不擋（正對照）.
		{"65公斤嗎", nil},
		{"175公分嗎", nil},
		{"30歲嗎", nil},
		// [F1204-09] 單打短句一律不送地名服務（決策 ca1567e6）：原本「女王頭」「中山」會送，現在 0 次.
		{"女王頭", nil},
		{"中山", nil},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			geo := bareGeo()
			f := newBareFixture(t, geo, answerJSON("none", "", "high"), true)
			f.h.WithFitness(&storagetest.Workouts{}, storagetest.NewProfiles())

			f.say(t, tt.text)

			if !slices.Equal(geo.calls, tt.wantCalls) {
				t.Errorf("geocoder calls = %v, want %v", geo.calls, tt.wantCalls)
			}
		})
	}
}

// [F1203-06] AC-17 問句不叫 AI、不記，落問答.
// [F1203-37] 帶紀錄訊號的未來日句（「明天要練深蹲 3組」「明天去划船 兩組」）：原斷言「落問答（qa=1）」依決策 c153cd5f 改成
// 回「這次沒有記錄」固定句、qa=0、strength AI=0、無寫入（明說沒記，免得使用者以為有記）.
func TestStrengthSkipsPlanAndQuestion(t *testing.T) {
	t.Run("question goes to QA", func(t *testing.T) {
		f := newStrengthFixture(t, strengthSampleAnswer)

		f.send(t, "深蹲3組要怎麼做？")

		if n := f.fake.callCount(); n != 0 || len(f.workouts.Items) != 0 {
			t.Errorf("AI calls = %d workouts = %+v, want 0 and none", n, f.workouts.Items)
		}
		if len(f.qa.asked) != 1 {
			t.Errorf("qa calls = %d, want 1", len(f.qa.asked))
		}
	})
	for _, text := range []string{"明天要練深蹲 3組", "明天去划船 兩組"} {
		t.Run("future day plan gets the not-recorded sentence: "+text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)

			reply := f.send(t, text)

			if reply != dayFutureMessage || f.fake.callCount() != 0 || len(f.qa.asked) != 0 || len(f.workouts.Items) != 0 {
				t.Errorf("reply = %q AI calls = %d qa = %d workouts = %+v, want the not-recorded sentence, 0 AI, 0 qa, none recorded",
					reply, f.fake.callCount(), len(f.qa.asked), f.workouts.Items)
			}
		})
	}
}

// [F1203-12] AC-23 既有運動句的行為與 7a36084 一字相同（黃金值錄自改前 7a36084 的實際輸出）；AI 一律 0 次.
func TestStrengthRegressionTable(t *testing.T) {
	tests := []struct {
		text     string
		activity string // 空 = 不記運動
		minutes  float64
		reply1   string // 回覆的首行（空 = 不檢查）
		qa       int    // 落到問答的次數
	}{
		{"重訓 1小時", "重訓", 60, "✅ 已記錄：重訓 60 分鐘", 0},
		{"跑步 30 分鐘", "跑步", 30, "✅ 已記錄：跑步 30 分鐘", 0},
		{"重訓", "", 0, "重訓多久呢？", 0},
		{"划船", "", 0, "划船多久呢？", 0},
		{"划船機 20 分鐘", "划船", 20, "✅ 已記錄：划船 20 分鐘", 0},
		{"打了一場球", "", 0, "", 1}, // [F1203-38] 沒有紀錄訊號：不回教學句，落問答（決策 3dba7147 第 3 項）
		{"下班去划了二十分鐘船", "", 0, workoutGuideMessage, 0},
		{"跑了三組 每組400公尺", "跑步", 2, "✅ 已記錄：跑步 2 分鐘・0.4 公里", 0},
		{"走馬瀨", "", 0, "", 1},
		{"今天適合跑步嗎？", "", 0, "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)

			reply := f.send(t, tt.text)

			if n := f.fake.callCount(); n != 0 {
				t.Errorf("strength completer calls = %d, want 0", n)
			}
			if tt.activity == "" {
				if len(f.workouts.Items) != 0 {
					t.Errorf("workouts = %+v, want none", f.workouts.Items)
				}
			} else if w := f.oneWorkout(t); w.Activity != tt.activity || w.DurationMin != tt.minutes || w.Source != workout.SourceText {
				t.Errorf("workout = %+v, want %s %v 分 Source=text", w, tt.activity, tt.minutes)
			}
			if tt.reply1 != "" && !strings.HasPrefix(reply, tt.reply1) {
				t.Errorf("reply = %q, want prefix %q", reply, tt.reply1)
			}
			if len(f.qa.asked) != tt.qa {
				t.Errorf("qa calls = %d, want %d", len(f.qa.asked), tt.qa)
			}
		})
	}
}

// [F1203-13] AC-27 規則抓得到時間的組數句也交給 AI：記成重訓（不是「划船 2 分鐘」），明細與評價都在.
func TestRuleRecordableSetsSentenceGoesToAI(t *testing.T) {
	tests := []struct {
		text    string
		sets    string
		minutes float64
	}{
		{"划船 兩組10下 休息2分鐘", `{"name":"划船","sets":2,"reps":10}`, 2},
		{"划船 三組10下 休息2分鐘", `{"name":"划船","sets":3,"reps":10}`, 3},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthAnswerOf(tt.sets, 0))

			reply := f.send(t, tt.text)

			if n := f.fake.callCount(); n != 1 {
				t.Errorf("completer calls = %d, want 1", n)
			}
			w := f.oneWorkout(t)
			if w.Activity != "重訓" || w.Source != workout.SourceAI || len(w.Details) != 1 || w.DurationMin != tt.minutes {
				t.Errorf("workout = %+v, want 重訓 %v 分 Source=ai Details=1 (not 划船 2 分鐘)", w, tt.minutes)
			}
			mustContainAll(t, reply, "依組數估算", "💬")
		})
	}
}

// [F1203-13] AC-28 句中有總時間的組數句：照 AI 判讀的總時間 60 分記、有明細與評價、不標依組數估算.
func TestStrengthHourPlusSetsUsesTotalMinutes(t *testing.T) {
	f := newStrengthFixture(t, strengthAnswerOf(`{"name":"深蹲","sets":5},{"name":"臥推","sets":4}`, 60))

	reply := f.send(t, "重訓1小時 深蹲5組 臥推4組")

	w := f.oneWorkout(t)
	if w.Activity != "重訓" || w.DurationMin != 60 || w.Calories != 300 || w.Source != workout.SourceAI || len(w.Details) != 2 {
		t.Errorf("workout = %+v, want 重訓 60 分 300 大卡 Source=ai Details=2 (not the 9-set estimate)", w)
	}
	mustContainAll(t, reply, "💬")
	mustNotContainAny(t, reply, "依組數估算")
}

// [F1203-13] AC-29 同一句 AI 失敗：退回規則本來會記的結果（60 分、無明細、無評價），不走組數退路.
func TestStrengthSetsSentenceAIFailureKeepsRuleResult(t *testing.T) {
	f := newStrengthFixture(t)

	reply := f.send(t, "重訓1小時 深蹲5組 臥推4組")

	w := f.oneWorkout(t)
	if w.Activity != "重訓" || w.DurationMin != 60 || w.Calories != 300 || w.Source != workout.SourceText || len(w.Details) != 0 {
		t.Errorf("workout = %+v, want the rule result 重訓 60 分 300 大卡 Source=text Details=0 (not 9 minutes)", w)
	}
	mustNotContainAny(t, reply, "💬", "AI 暫時無法分析")
	if n := f.fake.callCount(); n != 1 {
		t.Errorf("completer attempts = %d, want 1", n)
	}
}

// [F1203-13] AI 答了合法的非重訓（kind other）：交棒了的規則句照規則記，不回教學句、不吞.
func TestStrengthNonStrengthAnswerKeepsRuleResult(t *testing.T) {
	f := newStrengthFixture(t, strengthAnswerOther)

	reply := f.send(t, "划船 兩組10下 休息2分鐘")

	if n := f.fake.callCount(); n != 1 {
		t.Errorf("completer calls = %d, want 1", n)
	}
	w := f.oneWorkout(t)
	if w.Activity != "划船" || w.DurationMin != 2 || w.Source != workout.SourceText || len(w.Details) != 0 {
		t.Errorf("workout = %+v, want 划船 2 分 Source=text Details=0", w)
	}
	if reply == workoutGuideMessage {
		t.Errorf("must not be the teaching sentence: %s", reply)
	}
	mustNotContainAny(t, reply, "💬")
}

// [F1203-13] AC-30 交棒條件不成立的規則句（計畫、含吃）：與 7a36084 相同各記 1 筆划船 2 分鐘、AI 0 次，不能變 0 筆.
func TestHandOffNeverDropsRecordableSentence(t *testing.T) {
	// [F1203-37] 原第二句「明天划船…」是未來日計畫（決策 fc5d2c03）：不再記成今天，改由 TestFutureDayPlanNotRecorded 釘住.
	// [F1203-56] 原第一句問句「划船 兩組10下 休息2分鐘？」依決策 c372af46（問句一律交給問答、不記錄）移到
	// TestSportQuestionWithAmountGoesToAssistant；這裡其餘各列仍守「交棒條件不成立時不丟句」.
	for _, text := range []string{"吃完飯划船 兩組10下 休息2分鐘"} {
		t.Run(text, func(t *testing.T) {
			f := newStrengthFixture(t, strengthSampleAnswer)

			f.send(t, text)

			w := f.oneWorkout(t)
			if w.Activity != "划船" || w.DurationMin != 2 || w.Source != workout.SourceText {
				t.Errorf("workout = %+v, want 划船 2 分 Source=text", w)
			}
			if n := f.fake.callCount(); n != 0 {
				t.Errorf("completer calls = %d, want 0", n)
			}
		})
	}
}
