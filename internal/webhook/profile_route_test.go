package webhook

import (
	"chatbot-go/internal/models"
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/storage/storagetest"
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// wpProfileLiftAnswer 重訓 AI 的固定回答（解析正確與否不是這組測試要看的）.
var wpProfileLiftAnswer = strengthAnswerOf(`{"name":"臥推","sets":1,"reps":5,"weight_kg":50}`, 0)

// wpProfileSeedWeight 先放一筆體重 70 的身體資料，之後斷言它沒被動到.
func wpProfileSeedWeight(t *testing.T, f *strengthFixture) {
	t.Helper()
	f.profiles.Items[fromUser["userId"]] = profile.Profile{UserID: fromUser["userId"], WeightKG: 70}
}

// wpProfileUntouched 斷言身體資料仍是種子（體重 70）、沒有被改.
func wpProfileUntouched(t *testing.T, f *strengthFixture, input string) {
	t.Helper()
	got := f.profiles.Items[fromUser["userId"]]
	if got.WeightKG != 70 || got.HeightCM != 0 || got.Age != 0 || got.Sex != "" {
		t.Errorf("%q changed the profile: %+v", input, got)
	}
}

// [F1203-48] 帶重量單位的重訓句不是身體資料：運動記下來、身體資料不動、回覆不說「身體資料」（規格 Input table 列 1-7、12、35）.
func TestLiftWithWeightIsWorkoutNotProfile(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"row1 bench 50 kg 5 reps", "臥推 50公斤 5下"},
		{"row2 squat 60kg 5 sets", "深蹲 60kg 5組"},
		{"row3 deadlift 100 3x5", "硬舉 100公斤 3組5下"},
		{"row4 upper-case KG", "臥推 50KG 5下"},
		{"row5 mixed-case Kg", "臥推 50Kg 5下"},
		{"row6 full-width digits", "臥推 ５０公斤 ５下"},
		{"row7 chinese numerals", "深蹲 六十公斤 5組"},
		{"row12 chest day", "今天練胸 臥推 60公斤 4組8下 上斜 40公斤 3組10下"},
		{"row35 spaced digits", "深蹲 80 公斤 3 組 5 下"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t, wpProfileLiftAnswer)
			wpProfileSeedWeight(t, f)

			reply := f.send(t, tt.input)

			f.oneWorkout(t)
			wpProfileUntouched(t, f, tt.input)
			mustNotContainAny(t, reply, "身體資料", "已更新")
		})
	}
}

// [F1203-48] 整句都是身體資料、或有明寫關鍵字且不是運動/餐點句時照舊更新（規格 Input table 列 15-25、40、41）.
func TestBodyDataSentencesStillUpdateProfile(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  profile.Profile
	}{
		{"row15 keyword weight", "體重 70", profile.Profile{WeightKG: 70}},
		{"row16 keyword weight unit", "體重70公斤", profile.Profile{WeightKG: 70}},
		{"row17 now 65 kg", "我現在 65公斤", profile.Profile{WeightKG: 65}},
		{"row18 I 65 kg", "我65公斤", profile.Profile{WeightKG: 65}},
		{"row19 bare 65kg", "65kg", profile.Profile{WeightKG: 65}},
		{"row21 keyword height", "身高 175", profile.Profile{HeightCM: 175}},
		{"row22 height unit", "175公分", profile.Profile{HeightCM: 175}},
		{"row23 age", "我30歲", profile.Profile{Age: 30}},
		{"row24 age and sex", "我 30歲 男", profile.Profile{Age: 30, Sex: profile.SexMale}},
		{"row25 sex keyword", "性別 女", profile.Profile{Sex: profile.SexFemale}},
		{"row40 weight and height", "我 65公斤 175公分", profile.Profile{WeightKG: 65, HeightCM: 175}},
		{"row41 keyword plus chatter", "體重 70 我男友 30歲", profile.Profile{WeightKG: 70}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t)

			reply := f.send(t, tt.input)

			got := f.profiles.Items[fromUser["userId"]]
			if !strings.Contains(reply, "已更新") ||
				got.WeightKG != tt.want.WeightKG || got.HeightCM != tt.want.HeightCM || got.Age != tt.want.Age || got.Sex != tt.want.Sex {
				t.Errorf("%q: profile = %+v, want %+v; reply: %s", tt.input, got, tt.want, reply)
			}
			if len(f.workouts.Items) != 0 {
				t.Errorf("%q recorded workouts: %+v", tt.input, f.workouts.Items)
			}
		})
	}
}

// [F1203-48] 不是身體資料的句子一律不寫身體資料（規格 Input table 列 26-29、31、39）.
func TestNonBodySentencesNeverUpdateProfile(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"row26 bare sex", "男"},
		{"row27 meal grams", "午餐 雞胸肉 200公克"},
		{"row28 meal one kg", "午餐吃了一公斤草莓"},
		{"row29 food weight", "晚餐吃了50公斤的西瓜"},
		{"row31 boyfriend age", "我男友 30歲 請我吃飯"},
		{"row39 described weight", "我最近瘦到 65公斤"},
		// 以下幾列的記錄行為屬於 F 節（回問組數、1下照記），這裡只斷言「不寫身體資料」.
		{"row13 lift without count", "我今天深蹲60公斤"},
		{"row34 one rep deadlift", "硬舉 140kg 1下"},
		{"row36 gym sentence", "我健身房練深蹲 蹲了 100kg"},
		{"row42 bought dumbbells", "我買了 20公斤啞鈴"},
		{"row43 a moment then squat", "做一下深蹲 60公斤"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStrengthFixture(t)
			wpProfileSeedWeight(t, f)

			f.send(t, tt.input)

			wpProfileUntouched(t, f, tt.input)
		})
	}
}

// [F1203-50] 重訓句同時寫了體重關鍵字：只記運動，回覆尾端提醒身體資料沒更新；沒有關鍵字的運動句不加提醒.
func TestLiftWithKeywordRecordsWorkoutWithNote(t *testing.T) {
	t.Run("row14 AI path lift then keyword", func(t *testing.T) {
		f := newStrengthFixture(t, wpProfileLiftAnswer)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "今天深蹲 60公斤 5下 體重 70")

		f.oneWorkout(t)
		mustContainAll(t, reply, profileNotUpdatedNote)
		wpProfileUntouched(t, f, "row14")
	})
	t.Run("row20 AI path keyword then lift", func(t *testing.T) {
		f := newStrengthFixture(t, wpProfileLiftAnswer)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "體重 70 公斤 今天臥推 50公斤 5下")

		f.oneWorkout(t)
		mustContainAll(t, reply, profileNotUpdatedNote)
		wpProfileUntouched(t, f, "row20")
	})
	t.Run("rule path lift with duration then keyword", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "今天重訓 深蹲 1小時 體重 70")

		w := f.oneWorkout(t)
		if w.Activity != "重訓" || w.DurationMin != 60 {
			t.Errorf("workout = %+v, want 重訓 60 minutes", w)
		}
		if got := f.fake.callCount(); got != 0 {
			t.Errorf("strength AI calls = %d, want 0 on the rule path", got)
		}
		mustContainAll(t, reply, profileNotUpdatedNote)
		wpProfileUntouched(t, f, "rule path")
	})
	t.Run("row1 lift without keyword has no note", func(t *testing.T) {
		f := newStrengthFixture(t, wpProfileLiftAnswer)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "臥推 50公斤 5下")

		f.oneWorkout(t)
		mustNotContainAny(t, reply, profileNotUpdatedNote)
		wpProfileUntouched(t, f, "row1")
	})
	t.Run("unit weight sport records workout only without note or ask", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "我 65公斤 跑步 30分鐘")

		w := f.oneWorkout(t)
		if w.Activity != "跑步" {
			t.Errorf("workout = %+v, want 跑步", w)
		}
		mustNotContainAny(t, reply, profileNotUpdatedNote, "這句同時有運動和身體資料")
		wpProfileUntouched(t, f, "unit weight sport")
	})
}

// wpProfileMealFixture 記餐設備加上運動與身體資料儲存（體重先放 70）.
func wpProfileMealFixture(t *testing.T, mealTexts ...string) (*mealFixture, *storagetest.Profiles) {
	t.Helper()
	f := newMealFixture(t, mealTexts...)
	profiles := storagetest.NewProfiles()
	profiles.Items[fromUser["userId"]] = profile.Profile{UserID: fromUser["userId"], WeightKG: 70}
	f.h.WithFitness(&storagetest.Workouts{}, profiles)
	return f, profiles
}

// [F1203-55] 體重關鍵字加餐點（規格 Input table 列 30）：記餐點、不動身體資料；只有體重關鍵字照舊更新.
// [F1203-59] 記餐回覆（單餐、多餐、追問）尾端附 profileNotUpdatedNote；答完追問後的記錄回覆與沒有關鍵字的記餐不附.
func TestKeywordWithMealRecordsMealWithNote(t *testing.T) {
	t.Run("row30 meal recorded, profile unchanged", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, noodleText)

		reply := replyTextOf(t, f.say(t, "我體重50公斤 午餐吃了牛肉麵"))

		if len(f.meals.Items) != 1 {
			t.Fatalf("meals = %+v, want exactly 1", f.meals.Items)
		}
		mustContainAll(t, reply, "已記錄", profileNotUpdatedNote)
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
	t.Run("multi-meal reply carries the note", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, shotJSON)

		reply := replyTextOf(t, f.say(t, screenshotText+"\n體重 50"))

		if len(f.meals.Items) != 3 {
			t.Fatalf("meals = %d, want 3", len(f.meals.Items))
		}
		mustContainAll(t, reply, profileNotUpdatedNote)
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
	t.Run("clarify reply carries the note, the answer reply does not", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, bentoClarify, porkBentoText)

		ask := replyTextOf(t, f.say(t, "晚餐吃便當 體重 50"))

		mustContainAll(t, ask, "便當差很多，是哪一種？", profileNotUpdatedNote)
		if len(f.meals.Items) != 0 {
			t.Fatalf("nothing is saved before the answer: %+v", f.meals.Items)
		}
		done := replyTextOf(t, f.say(t, "排骨便當"))
		mustContainAll(t, done, "已記錄")
		mustNotContainAny(t, done, profileNotUpdatedNote)
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
	t.Run("meal without keyword has no note", func(t *testing.T) {
		f, _ := wpProfileMealFixture(t, noodleText)

		reply := replyTextOf(t, f.say(t, "午餐吃了牛肉麵"))

		mustContainAll(t, reply, "已記錄")
		mustNotContainAny(t, reply, profileNotUpdatedNote)
	})
	t.Run("weight keyword alone still updates the profile", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, noodleText)

		reply := f.say(t, "我體重50公斤")

		mustContainAll(t, reply, "已更新")
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 50 {
			t.Errorf("weight = %v, want 50", got)
		}
		if len(f.meals.Items) != 0 || len(f.ai.reqs) != 0 {
			t.Errorf("meals=%d meal AI calls=%d, want 0/0", len(f.meals.Items), len(f.ai.reqs))
		}
	})
	t.Run("keyword prefix before a meal without an eat verb still records the meal", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, porkBentoText)

		reply := replyTextOf(t, f.say(t, "我體重50公斤 晚餐吃便當"))

		if len(f.meals.Items) != 1 {
			t.Fatalf("meals = %+v, want exactly 1", f.meals.Items)
		}
		mustContainAll(t, reply, "已記錄", profileNotUpdatedNote)
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
	t.Run("keyword prefix before an eat-verb sentence records the meal", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, noodleText)

		reply := replyTextOf(t, f.say(t, "我體重50公斤 吃了牛肉麵"))

		if len(f.meals.Items) != 1 {
			t.Fatalf("meals = %+v, want exactly 1", f.meals.Items)
		}
		mustContainAll(t, reply, "已記錄", profileNotUpdatedNote)
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
	t.Run("meal feature off falls to the assistant, profile unchanged", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t)
		f.h.WithNutrition(nil, nil, nil)

		f.say(t, "我體重50公斤 午餐吃了牛肉麵")

		if len(f.meals.Items) != 0 {
			t.Errorf("meals = %+v, want none", f.meals.Items)
		}
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
	t.Run("meal AI says not food falls to the assistant, profile unchanged", func(t *testing.T) {
		f, profiles := wpProfileMealFixture(t, notFoodText)

		f.say(t, "我體重50公斤 午餐吃了牛肉麵")

		if len(f.meals.Items) != 0 {
			t.Errorf("meals = %+v, want none", f.meals.Items)
		}
		if got := profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70 (unchanged)", got)
		}
	})
}

// wpProfileButtons 最後一則回覆的 quick reply：label → 按下去送出的 text（沒有 text 的動作略過）.
func wpProfileButtons(t *testing.T, api *lineAPI) map[string]string {
	t.Helper()
	out := map[string]string{}
	msgs, _ := api.replies[len(api.replies)-1]["messages"].([]any)
	for _, m := range msgs {
		qr, _ := m.(map[string]any)["quickReply"].(map[string]any)
		items, _ := qr["items"].([]any)
		for _, it := range items {
			a, _ := it.(map[string]any)["action"].(map[string]any)
			label, _ := a["label"].(string)
			text, _ := a["text"].(string)
			out[label] = text
		}
	}
	return out
}

// wpProfileNoState 斷言使用者沒有任何對話狀態（反問是無狀態的）.
func wpProfileNoState(t *testing.T, f *strengthFixture) {
	t.Helper()
	if st, err := f.h.convManager.Get(context.Background(), fromUser["userId"]); err != nil || st != nil {
		t.Errorf("conversation state = %+v (err %v), want none", st, err)
	}
}

// [F1203-56] 非重訓運動句加身體資料關鍵字：反問，兩顆按鈕加取消，什麼都不寫、不開狀態（規格列 44、51、M17-M19）.
func TestSportWithKeywordAsksBack(t *testing.T) {
	t.Run("row44 asks with two buttons and writes nothing", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "跑步 30分鐘 體重 70")

		if reply != workoutOrProfileAskMessage {
			t.Fatalf("reply = %q, want the ask message", reply)
		}
		got := wpProfileButtons(t, f.api)
		want := map[string]string{labelRecordWorkout: "跑步 30分鐘", labelUpdateProfile: "體重 70", "取消": keywordCancel}
		if len(got) != len(want) || got[labelRecordWorkout] != want[labelRecordWorkout] ||
			got[labelUpdateProfile] != want[labelUpdateProfile] || got["取消"] != want["取消"] {
			t.Errorf("buttons = %v, want %v", got, want)
		}
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
		wpProfileUntouched(t, f, "row44")
		wpProfileNoState(t, f)
	})
	t.Run("row51 offers only the keyword field", func(t *testing.T) {
		f := newStrengthFixture(t)

		reply := f.send(t, "跑步 30分鐘 身高 175 30歲")

		if reply != workoutOrProfileAskMessage {
			t.Fatalf("reply = %q, want the ask message", reply)
		}
		got := wpProfileButtons(t, f.api)
		if got[labelRecordWorkout] != "跑步 30分鐘 30歲" || got[labelUpdateProfile] != "身高 175" {
			t.Errorf("buttons = %v", got)
		}
		if len(f.workouts.Items) != 0 || len(f.profiles.Items) != 0 {
			t.Errorf("wrote something: workouts=%+v profiles=%+v", f.workouts.Items, f.profiles.Items)
		}
		wpProfileNoState(t, f)
	})
	t.Run("row14 lift sentence is recorded, not asked", func(t *testing.T) {
		f := newStrengthFixture(t, wpProfileLiftAnswer)

		reply := f.send(t, "今天深蹲 60公斤 5下 體重 70")

		f.oneWorkout(t)
		mustNotContainAny(t, reply, workoutOrProfileAskMessage)
	})
	t.Run("M17 button 記成運動 records the run and leaves the profile", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)
		f.send(t, "跑步 30分鐘 體重 70")
		button := wpProfileButtons(t, f.api)[labelRecordWorkout]

		f.send(t, button)

		w := f.oneWorkout(t)
		if w.Activity != "跑步" || w.DurationMin != 30 {
			t.Errorf("workout = %+v, want 跑步 30 minutes", w)
		}
		wpProfileUntouched(t, f, "M17")
	})
	t.Run("M18 button 更新身體資料 updates the profile and records nothing", func(t *testing.T) {
		f := newStrengthFixture(t)
		f.profiles.Items[fromUser["userId"]] = profile.Profile{UserID: fromUser["userId"], WeightKG: 65}
		f.send(t, "跑步 30分鐘 體重 70")
		button := wpProfileButtons(t, f.api)[labelUpdateProfile]

		reply := f.send(t, button)

		mustContainAll(t, reply, "已更新")
		if got := f.profiles.Items[fromUser["userId"]].WeightKG; got != 70 {
			t.Errorf("weight = %v, want 70", got)
		}
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
	})
	t.Run("button 取消 writes nothing", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)
		f.send(t, "跑步 30分鐘 體重 70")
		button := wpProfileButtons(t, f.api)["取消"]

		f.send(t, button)

		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
		wpProfileUntouched(t, f, "cancel")
		wpProfileNoState(t, f)
	})
	t.Run("M19 button text over 300 runes is dropped", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)

		reply := f.send(t, "跑步 30分鐘 體重 70 "+strings.Repeat("好", 320))

		if reply != workoutOrProfileAskMessage {
			t.Fatalf("reply = %q, want the ask message", reply)
		}
		got := wpProfileButtons(t, f.api)
		if _, has := got[labelRecordWorkout]; has {
			t.Errorf("the over-long workout button must be omitted: %v", got)
		}
		if got[labelUpdateProfile] != "體重 70" || got["取消"] != keywordCancel {
			t.Errorf("buttons = %v", got)
		}
		if len(f.workouts.Items) != 0 {
			t.Errorf("workouts = %+v, want none", f.workouts.Items)
		}
	})
	t.Run("SE-04 [F1203-56] button text within 300 runes but over 300 UTF-16 units is dropped", func(t *testing.T) {
		f := newStrengthFixture(t)
		wpProfileSeedWeight(t, f)
		tail := strings.Repeat("😀", 200) // 200 runes, 400 UTF-16 units
		if r, u := utf8.RuneCountInString(tail), models.TextLen(tail); r > 300 || u <= 300 {
			t.Fatalf("setup: %d runes / %d units, want <=300 runes and >300 units", r, u)
		}

		reply := f.send(t, "跑步 30分鐘 體重 70 "+tail)

		if reply != workoutOrProfileAskMessage {
			t.Fatalf("reply = %q, want the ask message", reply)
		}
		got := wpProfileButtons(t, f.api)
		if _, has := got[labelRecordWorkout]; has {
			t.Errorf("the workout button is over LINE's 300 UTF-16 limit and must be omitted: %d units", models.TextLen(got[labelRecordWorkout]))
		}
		if got[labelUpdateProfile] != "體重 70" {
			t.Errorf("buttons = %v", got)
		}
	})
	t.Run("M19 both buttons unusable gives the split message without buttons", func(t *testing.T) {
		f := newStrengthFixture(t)

		long := strings.Repeat("好", 320)
		if !f.h.askWorkoutOrProfile(context.Background(), "tok", long, long) {
			t.Fatal("askWorkoutOrProfile must report the message as handled")
		}

		if reply := replyTextOf(t, f.api.lastReply(t)); reply != workoutOrProfileSplitMessage {
			t.Errorf("reply = %q, want the split message", reply)
		}
		if got := wpProfileButtons(t, f.api); len(got) != 0 {
			t.Errorf("buttons = %v, want none", got)
		}
	})
}

// [F1203-56] 問句不反問、不寫身體資料：落問答（R1-01）。守門只擋「問句且（運動加關鍵字、或整句身體資料）」兩種，其餘分支不動.
func TestQuestionWithBodyKeywordFallsToAssistant(t *testing.T) {
	for _, input := range []string{
		"跑步 30分鐘 體重 70 會瘦嗎",
		"體重 70 公斤 怎麼減肥?",
	} {
		t.Run(input, func(t *testing.T) {
			f := newStrengthFixture(t)
			wpProfileSeedWeight(t, f)

			reply := f.send(t, input)

			if reply == workoutOrProfileAskMessage || strings.Contains(reply, "已更新") {
				t.Errorf("reply = %q, a question must reach the assistant", reply)
			}
			got := wpProfileButtons(t, f.api)
			if _, has := got[labelRecordWorkout]; has {
				t.Errorf("a question must not get ask-back buttons: %v", got)
			}
			if _, has := got[labelUpdateProfile]; has {
				t.Errorf("a question must not get ask-back buttons: %v", got)
			}
			if len(f.workouts.Items) != 0 {
				t.Errorf("workouts = %+v, want none", f.workouts.Items)
			}
			wpProfileUntouched(t, f, input)
			if len(f.qa.asked) != 1 {
				t.Errorf("assistant calls = %d, want 1", len(f.qa.asked))
			}
		})
	}
}

// [F1203-56] 決策 c372af46：問句一律交給問答，不被規則記成運動（跑步 30分鐘 會瘦嗎 PR 前就被記成一筆）；正對照「跑步 30分鐘」同一個 fixture 會記.
func TestSportQuestionWithAmountGoesToAssistant(t *testing.T) {
	tests := []struct {
		input       string
		wantQA      int
		wantWorkout int
	}{
		{"跑步 30分鐘 會瘦嗎", 1, 0},
		{"今天跑步 30分鐘 消耗多少", 1, 0},
		// 原 TestHandOffNeverDropsRecordableSentence 的問句列（AC-30）：依決策 c372af46 問句不記錄，改守在這裡.
		{"划船 兩組10下 休息2分鐘？", 1, 0},
		{"跑步 30分鐘", 0, 1}, // 正對照
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			f := newStrengthFixture(t)
			wpProfileSeedWeight(t, f)

			f.send(t, tt.input)

			if len(f.qa.asked) != tt.wantQA || len(f.workouts.Items) != tt.wantWorkout {
				t.Errorf("qa=%d workouts=%d, want %d/%d", len(f.qa.asked), len(f.workouts.Items), tt.wantQA, tt.wantWorkout)
			}
			if n := f.fake.callCount(); n != 0 {
				t.Errorf("strength AI calls = %d, want 0", n)
			}
			wpProfileUntouched(t, f, tt.input)
			got := wpProfileButtons(t, f.api)
			if _, has := got[labelRecordWorkout]; has {
				t.Errorf("must not ask which to record: %v", got)
			}
		})
	}
}
