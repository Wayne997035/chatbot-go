package webhook

import (
	"chatbot-go/internal/intent"
	"slices"
	"testing"
)

const (
	odMeal = "午餐吃了牛肉麵"
	odRun  = "我剛剛去跑步了"
)

// [F1226-40] 分類器選了記錄的項目，但回答說那是別人吃的、別人做的：0 筆，回「先不記錄」.
func TestOthersDidItIsNotRecorded(t *testing.T) {
	card, day := aiT3eLow(intent.LogMeal, intent.LogWorkout), aiT3eHigh(intent.LogWorkout)
	send := func(text, answer string, card, next *intent.Decision) {
		t.Run(answer, func(t *testing.T) {
			f := prCard(t, text, card, next)
			if got := prSend(t, f, answer); got != prNotRecorded {
				t.Errorf("reply = %q, want %q", got, prNotRecorded)
			}
			aiT3eWantNoWrites(t, f)
			aiT3eWantNoState(t, f)
		})
	}
	for _, answer := range []string{
		"是我弟吃的", "是我弟弟吃的", "記第一個，是我同事自己吃的", "那是他喝的", "他們吃的", "是我爸媽吃的", "我弟剛剛吃的", "是我弟 吃的",
		"我爸和我媽吃的", "那是他跟朋友吃的", "跟剛剛一樣是我弟吃的", "他吃的，我幫他問的", "是我弟吃的，幫我弟記",
		"他吃的我幫他問的", "是他吃的不是他買的", "這不是我點的也不是我吃的",
		"不是我吃的", "不是我自己吃的", "不是我啦，不是我吃的", "不是我，是我弟", "是我弟的啦", "不是我的", "不是我😂",
		"是我弟哈哈", "是我弟啦😂", "是我弟^^", "是我弟才對", "我弟偷吃的", "被我弟偷吃了", "我弟拿去吃了", "我弟把它吃了", "我弟幫我吃了",
		"我弟晚餐吃的", "我弟在外面吃的", "我弟又吃了", "這是我弟的午餐", "那是我媽的早餐", "我弟的份", "他的", "是我弟那碗", "我弟喝半糖的", "我弟吃半熟蛋",
		"和牛被我弟吃了", "飯和菜都被我弟吃掉了", "蛋和吐司我弟吃掉了", "外帶那份被我弟吃了", "外帶我弟吃的", "海帶我弟吃了", "飯和那個我弟吃了",
		"不是我吃的 我弟買的", "不是我吃的是我弟買的", "不是我喝的 我弟買去喝", "我弟的 我幫他點的", "不是我的 我弟買的",
	} {
		send(odMeal, answer, card, prAnswer(intent.LogMeal, true, 1))
	}
	send(odMeal, "弟弟吃的", card, prAnswer(intent.LogMeal, false, 1)) // 分類器漏標補充也一樣.
	for _, answer := range []string{"是我弟跑的", "不是我跑的", "是他們跑的，30分鐘", "是我爸跟我媽跑的，30分鐘", "是我弟的，30分鐘", "是我弟 深蹲 3組10下", "是我弟做的", "不是我做的"} {
		send(odRun, answer, card, prAnswer(intent.LogWorkout, true, 2))
	}
	send(odMeal, "兩個都記，是我弟吃的", card, prAnswer(intent.LogMeal, true, 1, 2))
	send(odMeal, "是我弟吃的喔", card, prAnswer(intent.AskQuestion, false, 1)) // 判成提問也要說沒有記.
	send("上週跑步 30分鐘", "第二個，是我弟跑的", day, prAnswer(intent.LogWorkout, true, 2))
	send(prMixed, "第一個，是我弟跑的", day, prAnswer(intent.LogWorkout, true, 1))
}

// 和別人一起的、別人煮的或送的、分著吃的：照舊併進原句.
func TestOthersDidItStillRecords(t *testing.T) {
	merged := func(text, answer, name string, pick int) {
		t.Run(answer, func(t *testing.T) {
			spy := aiT3eSpy(t, name, true)
			f := prCard(t, text, aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(name, true, pick))
			prSend(t, f, answer)
			if want := []string{text + "（補充：" + answer + "）"}; !slices.Equal(spy.texts, want) {
				t.Errorf("route texts = %q, want %q", spy.texts, want)
			}
		})
	}
	for _, answer := range []string{
		"跟我弟一起吃的", "跟我弟 一起吃的", "我媽煮的 很好吃", "跟我那個朋友吃的", "跟這兩個同事吃的", "和我弟弟吃的", "跟我女朋友吃的", "跟爸爸媽媽吃的", "跟大學同學吃的", "跟我的兩個高中同學吃的", "跟公司同事吃的", "跟兩個朋友吃的", "帶小孩吃的", "陪我男朋友吃的",
		"與同事吃的", "我和我弟都吃了", "跟我弟和我妹吃的", "我弟也吃了", "我弟吃了一半", "不是我一個人吃的", "不是我自己一個人吃的", "不是我弟吃的", "不是我女朋友吃的",
		"媽媽煮的", "朋友送的", "其他吃的晚點說", "老闆多送一顆蛋", "在朋友家吃的", "朋友推薦的", "我弟吃剩的", "不是我煮的", "不加辣",
	} {
		merged(odMeal, answer, intent.LogMeal, 1)
	}
	for _, answer := range []string{"跟著老師做的", "40分鐘", "記運動，大概40分鐘左右", "跑步5公里", "跑了一個半小時", "早上跑了快40分鐘", "跑步機 30分鐘", "第二個 40分鐘", "深蹲 3組10下", "我自己跑30分鐘"} {
		merged(odRun, answer, intent.LogWorkout, 2)
	}
}

// 原句沒有運動量、回答補了量又講了認不出的內容：不寫，請使用者整句重傳.
func TestWorkoutAmountWithUnknownWords(t *testing.T) {
	for _, answer := range []string{"是我表哥跑的，30分鐘", "學長跑的 30分鐘", "30分鐘，心跳150", "學長做的 深蹲 3組10下", "深蹲 60公斤 5下 3組 是我表哥"} {
		t.Run(answer, func(t *testing.T) {
			f := prCard(t, odRun, aiT3eLow(intent.LogMeal, intent.LogWorkout), prAnswer(intent.LogWorkout, true, 2))
			if got := prSend(t, f, answer); got != prClash {
				t.Errorf("reply = %q, want %q", got, prClash)
			}
			aiT3eWantNoWrites(t, f)
		})
	}
}

// 剛記的那一餐：加點與改份量的卡也不得因為別人吃的而改到它.
func TestOthersDidItLeavesTheLastMeal(t *testing.T) {
	withArg := func(name, key, value string) *intent.Decision {
		d := aiT3eLow(name, intent.LogMeal)
		d.Args[key] = value
		return d
	}
	for _, tt := range []struct {
		name, text string
		card       *intent.Decision
	}{
		{intent.AddToMeal, "再加一杯珍奶", withArg(intent.AddToMeal, "food", "一杯珍奶")},
		{intent.AdjustPortion, "剛剛那個只吃一半", withArg(intent.AdjustPortion, "portion", "half")},
	} {
		for answer, want := range map[string]string{
			"是我弟喝的": prNotRecorded, "不是我喝的": prNotRecorded, "是我弟喝的，不要記": prNotRecorded, "是我弟啦哈哈": prNotRecorded,
			"是表哥喝的": prClash, "我弟喝了一半": prClash, "還有一顆蛋": prClash,
		} {
			t.Run(tt.name+"/"+answer, func(t *testing.T) {
				f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
				f.say(t, odMeal)
				if len(f.meals.Items) != 1 {
					t.Fatalf("premise: meals = %d, want 1", len(f.meals.Items))
				}
				before := f.meals.Items[0]
				f.setDecision(tt.card)
				f.say(t, tt.text)
				if st := aiT3eState(t, f.h); st == nil {
					t.Fatalf("premise: no clarify card: %s", f.api.lastReply(t))
				}
				f.setDecision(prAnswer(tt.name, true, 1))
				if got := prSend(t, f, answer); got != want {
					t.Errorf("reply = %q, want %q", got, want)
				}
				if after := f.meals.Items[0]; len(f.meals.Items) != 1 || len(after.Items) != len(before.Items) || after.Total != before.Total {
					t.Errorf("meals = %+v, want the first meal unchanged: %+v", f.meals.Items, before)
				}
			})
		}
	}
}

// 只是在選、或重講原句的回答照常執行；不要、或多講了別的就不動上一餐.
func TestLastMealPickedByTyping(t *testing.T) {
	arg := func(name, key, value string) *intent.Decision {
		d := aiT3eLow(name, intent.LogMeal)
		d.Args[key] = value
		return d
	}
	for _, tt := range []struct {
		text    string
		card    *intent.Decision
		yes, no []string
	}{
		{
			"再加一杯珍奶", arg(intent.AddToMeal, "food", "一杯珍奶"),
			[]string{"1", "好", "加", "要加", "幫我加", "加一下", "加入", "加進去", "加進上一餐，謝謝", "加珍奶", "再加一杯珍奶", "好，加珍奶", "加1杯珍奶", "加一杯", "加第一個", "加這一個"},
			[]string{"不要加", "不加", "再加一顆蛋", "加？", "加到昨天那餐", "加到前天", "加兩杯珍奶", "加半杯珍奶", "加一大杯珍奶", "加兩個", "兩杯珍奶", "加珍奶兩杯", "兩個", "要兩個", "兩個加進去"},
		},
		{ // 原句本來就有「不」字，「不加」也不是在重講原句.
			"喝不夠 再加一杯珍奶", arg(intent.AddToMeal, "food", "一杯珍奶"), []string{"加"}, []string{"不加"},
		},
		{ // 名字裡的數字不是數量.
			"再加三明治", arg(intent.AddToMeal, "food", "一個三明治"), []string{"加三明治", "加一個三明治"}, []string{"加兩個三明治"},
		},
		{ // 只挑其中一樣：卡上是整份一起加.
			"再加一顆蛋跟一杯豆漿", arg(intent.AddToMeal, "food", "一顆蛋跟一杯豆漿"),
			[]string{"加", "加蛋跟豆漿", "兩個都加", "兩個一起加"},
			[]string{"只加蛋", "好，只加蛋", "只要加豆漿", "加蛋", "加豆漿"},
		},
		{
			"剛剛那個只吃一半", arg(intent.AdjustPortion, "portion", "half"),
			[]string{"1", "好", "改", "改一下", "調整", "對改份量", "一半", "改一半"},
			[]string{"不用改", "改兩倍", "改？", "改昨天的", "只改雞腿", "改兩個"},
		},
	} {
		run := func(answer string, want bool) {
			t.Run(tt.text+"/"+answer, func(t *testing.T) {
				f := newAiT3eFix(t, aiT3eHigh(intent.LogMeal))
				f.say(t, odMeal)
				before := f.meals.Items[0]
				f.setDecision(tt.card)
				f.say(t, tt.text)
				f.setDecision(prAnswer(tt.card.Intent, true, 1))
				got := prSend(t, f, answer)
				if len(f.meals.Items) != 1 || (f.meals.Items[0].Total != before.Total) != want {
					t.Errorf("meals = %+v, want changed = %v; reply = %q", f.meals.Items, want, got)
				}
			})
		}
		for _, answer := range tt.yes {
			run(answer, true)
		}
		for _, answer := range tt.no {
			run(answer, false)
		}
	}
}

// 上得了反問卡的寫入項目都要在 othersMatter，或在這裡寫明為什麼不用：新增一種寫入而沒想過「別人做的」就變紅.
func TestOthersMatterCoversEveryWrite(t *testing.T) {
	exempt := map[string]string{
		intent.UpdateProfile:     "回答多講任何內容都請使用者重傳",
		intent.EditRecord:        "只出確認卡，按確認才改",
		intent.WeatherWarningOn:  "開關通知，不是誰吃的或誰做的",
		intent.WeatherWarningOff: "同上",
		intent.QuakeOn:           "同上",
		intent.QuakeOff:          "同上",
	}
	for name := range intentClarifyLabels {
		if othersMatter[name] == (exempt[name] != "") {
			t.Errorf("%s: must be in exactly one of othersMatter and the exemptions", name)
		}
	}
}
