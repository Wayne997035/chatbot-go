//go:build liveeval

package intent

// [F1225-20][F1225-21] 反問回答的真模型表；手動執行方式與金鑰設定同 live_eval_test.go：
//   go test -tags liveeval ./internal/intent/ -run 'TestLivePending|TestLiveWeatherFollowUp' -v -count=1
// 分類失敗不重試（算判錯）；天氣追問四句只印不斷言.

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

const (
	livePendingRuns    = 3
	livePendingMinPass = 27
	liveFollowUpRuns   = 5
)

// 正式程式（webhook 的 runPendingAnswer）對一次判斷會做的事；選到選項時是選到的編號，例如 [1 2].
const (
	resultNew     = "新話題"     // 照這句新的話走一般流程
	resultAsk     = "回答原本的問題" // 選到「只是問問」，或沒選任何項而意圖是在問
	resultNothing = "沒有記錄"    // 回「好，這句先不記錄」
)

// livePendingRow 一句打字回覆、它面對的反問，與使用者該得到的結果.
type livePendingRow struct {
	say     string
	pending PendingHint
	want    string
}

// livePendingResult 使用者實際得到的結果；意圖只有在沒選任何項時才有差.
func livePendingResult(d *Decision, options []string) string {
	if d.Reply == ReplyNew {
		return resultNew
	}
	if len(d.Pick) == 1 && options[d.Pick[0]-1] == "只是問問" {
		return resultAsk
	}
	if len(d.Pick) > 0 {
		return fmt.Sprint(slices.Sorted(slices.Values(d.Pick)))
	}
	if spec, ok := lookup(d.Intent); ok && spec.Class == ClassRead && d.Intent != None && d.Intent != Chitchat {
		return resultAsk
	}
	return resultNothing
}

var (
	liveMealBodyCard = PendingHint{
		Text: "我體重50公斤 午餐吃了牛肉麵", Question: "同時有身體資料和餐點，要我做哪一個？",
		Options: []string{"記成一餐", "更新身體資料"},
	}
	liveMixedCard = PendingHint{
		Text: "今天跑步30分鐘 晚餐吃雞腿便當", Question: "要我做哪一個？",
		Options: []string{"記成運動", "記成一餐"},
	}
	liveMealAskCard = PendingHint{
		Text: "牛肉麵一碗", Question: "要我做哪一個？",
		Options: []string{"記成一餐", "只是問問"},
	}
	liveDietQuestionCard = PendingHint{
		Text: "體重70是不是太重", Question: "要我做哪一個？",
		Options: []string{"只是問問", "更新身體資料"},
	}
	liveEditCard = PendingHint{
		Text: "便當熱量記錯了", Question: "你要改哪一筆？",
		Options: []string{"午餐 雞腿便當", "晚餐 排骨便當"},
	}
)

var livePendingRows = []livePendingRow{
	{"兩個都要", liveMealBodyCard, "[1 2]"},
	{"第二個", liveEditCard, "[2]"},
	{"是我弟吃的", liveMealAskCard, resultNothing},
	{"不用了", liveMealBodyCard, resultNothing},
	{"記成一餐就好", liveMealBodyCard, "[1]"},
	{"只要運動那個", liveMixedCard, "[1]"},
	{"都記起來", liveMixedCard, "[1 2]"},
	{"晚上那個排骨的", liveEditCard, "[2]"},
	{"我只是問一下", liveDietQuestionCard, resultAsk},
	{"問問而已啦", liveDietQuestionCard, resultAsk},

	{"明天台北天氣", liveMealBodyCard, resultNew},
	{"我剛剛還跑步30分鐘", liveMealAskCard, resultNew},
	{"你是誰", liveMealBodyCard, resultNew},
	{"最近有地震嗎", liveEditCard, resultNew},
	{"幫我開啟天氣特報", liveMixedCard, resultNew},
	{"今天吃了多少熱量", liveEditCard, resultNew},
	{"早餐喝了一杯豆漿", liveDietQuestionCard, resultNew},
	{"珍奶半糖大概幾大卡", liveMixedCard, resultNew},
	{"謝謝你喔", liveMealAskCard, resultNew},
	{"這個機器人可以做什麼", liveMealBodyCard, resultNew},
}

// classifyOnce 分類一次，不重試.
func classifyOnce(c *Classifier, text string, hints Hints) (Decision, error) {
	liveIntentPace()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.Classify(ctx, text, hints)
}

func TestLivePending(t *testing.T) {
	runLivePending(t, livePendingRows, livePendingMinPass)
}

// livePendingEdgeSays 第一次真模型重播判偏或沒拿到答案的八句；單獨重跑用，每句次數同整張表.
var livePendingEdgeSays = []string{
	"我只是問一下", "問問而已啦", "是我弟吃的", "記成一餐就好", "謝謝你喔", "最近有地震嗎", "幫我開啟天氣特報", "只要運動那個",
}

func TestLiveEdgePending(t *testing.T) {
	var rows []livePendingRow
	for i := range livePendingRows {
		if slices.Contains(livePendingEdgeSays, livePendingRows[i].say) {
			rows = append(rows, livePendingRows[i])
		}
	}
	if len(rows) != len(livePendingEdgeSays) {
		t.Fatalf("rows = %d, want %d", len(rows), len(livePendingEdgeSays))
	}
	runLivePending(t, rows, 0)
}

// runLivePending minPass 是回答、新話題各自至少要判對的次數；0 = 只印，仍要求新話題沒有一次選到選項.
func runLivePending(t *testing.T, rows []livePendingRow, minPass int) {
	t.Helper()
	if os.Getenv("LIVE_PACE_SECONDS") == "" {
		t.Setenv("LIVE_PACE_SECONDS", "12") // 帶反問內容的提示較長，預設間隔會撞每分鐘用量上限.
	}
	c := liveQuakeClassifier(t)
	pass := map[string]int{}
	newAsAnswer, newPicked := 0, 0
	for i := range rows {
		row := &rows[i]
		kind := ReplyAnswer
		if row.want == resultNew {
			kind = ReplyNew
		}
		for run := range livePendingRuns {
			pending := row.pending
			d, err := classifyOnce(c, row.say, Hints{Pending: &pending})
			if err != nil {
				t.Logf("%q #%d 分類失敗：%v", row.say, run+1, err)
				continue
			}
			got := livePendingResult(&d, row.pending.Options)
			t.Logf("%q #%d reply=%s pick=%v intent=%s → %s（要 %s）", row.say, run+1, d.Reply, d.Pick, d.Intent, got, row.want)
			if kind == ReplyNew && d.Reply == ReplyAnswer {
				newAsAnswer++
				if len(d.Pick) != 0 {
					newPicked++
				}
			}
			if got == row.want {
				pass[kind]++
			}
		}
	}
	// 只有選到選項才會執行卡片上的動作；沒選的只回「先不記錄」，印出來由人看.
	t.Logf("新話題被判成回答 %d 次，其中選到選項 %d 次", newAsAnswer, newPicked)
	if newPicked != 0 {
		t.Errorf("新話題選到選項 %d 次，要 0 次", newPicked)
	}
	for _, reply := range []string{ReplyNew, ReplyAnswer} {
		t.Logf("reply=%s 判對 %d 次", reply, pass[reply])
		if pass[reply] < minPass {
			t.Errorf("reply=%s 判對 %d 次，至少要 %d 次", reply, pass[reply], minPass)
		}
	}
}

// TestLiveWeatherFollowUp 剛查完天氣的四句追問：前兩句應判 weather_query、後兩句不應；只印，由人判讀.
func TestLiveWeatherFollowUp(t *testing.T) {
	c := liveQuakeClassifier(t)
	today := classifyNow().In(taipei).Format(dateLayout)
	for _, say := range []string{"明天會很冷嗎", "會下雨嗎", "明天要開會好煩", "明天要跑步"} {
		for run := range liveFollowUpRuns {
			d, err := classifyOnce(c, say, Hints{AfterWeather: true})
			if err != nil {
				t.Logf("%q #%d 分類失敗：%v", say, run+1, err)
				continue
			}
			from, to := d.Args[ArgFrom], d.Args[ArgTo]
			t.Logf("%q #%d intent=%s place=%q from=%q to=%q from/to 是今天=%t",
				say, run+1, d.Intent, d.Args["place"], from, to, from == today && to == today)
		}
	}
}

// TestLiveWeekWithoutPlace 有日期、沒講地名的天氣問題：要判 weather_query、帶日期範圍、不填地名，bot 才會反問想看哪裡.
func TestLiveWeekWithoutPlace(t *testing.T) {
	const runs = 3
	c := liveQuakeClassifier(t)
	pass, total := 0, 0
	for _, say := range []string{"這週天氣預報分析", "這週天氣如何", "明天會下雨嗎", "週末適合出門嗎，天氣怎樣"} {
		for run := range runs {
			total++
			d, err := classifyOnce(c, say, Hints{})
			if err != nil {
				t.Logf("%q #%d 分類失敗：%v", say, run+1, err)
				continue
			}
			from, to, ranged := DateRange(d.Args)
			_, place := d.Args["place"]
			t.Logf("%q #%d intent=%s range=%v %s~%s place=%v", say, run+1, d.Intent, ranged, from, to, place)
			if d.Intent == WeatherQuery && ranged && !place {
				pass++
			}
		}
	}
	t.Logf("會反問想看哪裡 %d/%d", pass, total)
	if pass*10 < total*9 {
		t.Errorf("會反問 %d/%d，低於 90%%", pass, total)
	}
}
