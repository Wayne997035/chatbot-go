package webhook

import (
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/storage/storagetest"
	"strings"
	"testing"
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
