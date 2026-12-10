package assistant

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/storage/database/meal"
	"chatbot-go/internal/storage/database/workout"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// [F1203-43][F1203-44] 分析類追問（「我是要你分析」）：承接剛記的紀錄、上文不明就由程式反問（決策 3dba7147）.
// 全部是純規則加已讀資料：不叫 AI、不新增查詢. 正式環境 12-03 18:11：剛記一筆重訓，問「我是要你分析」卻得到整天飲食分析.

// analysisContextWindow 「上文」的窗口：最近一筆紀錄寫入時間在這之內才算承接；與 history 的 TTL（historyTTL）同值.
const analysisContextWindow = 30 * time.Minute

// analysisAskBackText 反問固定句（程式組，不經模型；模型會自己挑方向，正是要避免的）.
const analysisAskBackText = "想分析哪一部分?"

// Option [F1203-44] 反問的快速選項：Label 是按鈕字（≤20 字），Text 是點了送出的原文.
type Option struct{ Label, Text string }

// 反問選項的字；Text 一律是「有明確對象」的分析句，送回來不會再被判成裸分析（TestAskBackOptionTextsAreNeverBare）.
const (
	optionWorkoutText = "分析今天的運動"
	optionMealText    = "分析今天的飲食"
	optionOverallText = "分析今天整體"
	optionWeekText    = "分析這週"
)

var (
	// analysisTriggers 分析類追問的觸發詞.
	analysisTriggers = []string{"分析", "檢討", "評估", "點評"}
	// analysisFillers 贅詞；去掉觸發詞與贅詞後剩 0 個字才算「裸」。長的在前（Replacer 依參數順序比對）.
	// 詞表是規則式：漏詞的後果是多一次模型回答（現狀行為），不是壞掉.
	analysisStripper = strings.NewReplacer(
		"我是要你", "", "我要你", "", "我想要", "", "我想", "", "我要", "",
		"幫我", "", "幫忙", "", "麻煩", "", "給我", "", "請", "",
		"一下", "", "看看", "", "一次", "", "可以", "",
		"吧", "", "啦", "", "喔", "", "啊", "", "嘛", "", "嗎", "", "再", "",
		"分析", "", "檢討", "", "評估", "", "點評", "",
	)
	// weekWords 問「這一週」的說法.
	weekWords = []string{"這週", "本週", "這周", "本周", "這星期", "七天", "7天"}
	// sportWords 問運動的說法.
	sportWords = []string{"運動", "重訓", "訓練", "健身"}
	// foodWords 句中同時問飲食時不替客人縮成運動.
	foodWords = []string{"飲食", "吃", "餐", "熱量", "大卡"}
)

// isAnalysisQuestion 含分析類觸發詞、且不是「重新分析」（規則 3 與 reestimateRule 用它要求重估食物熱量，不能被攔）.
func isAnalysisQuestion(q string) bool {
	if strings.Contains(q, "重新") {
		return false
	}
	for _, w := range analysisTriggers {
		if strings.Contains(q, w) {
			return true
		}
	}
	return false
}

// isBareAnalysis [F1203-43] 裸分析追問：去掉觸發詞、贅詞、標點與空白後沒有任何內容（沒說要分析什麼）.
// 「我是要你分析」「分析一下」「幫我分析」→ true；「分析一下這週」「分析牛肉麵」「重新分析」→ false.
func isBareAnalysis(q string) bool {
	if !isAnalysisQuestion(q) {
		return false
	}
	rest := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return -1
		}
		return r
	}, analysisStripper.Replace(q))
	return rest == ""
}

// scopeTopicBlock [F1203-43] 有明確範圍的分析（不裸）加一行主題：問本週 → 本週；只問運動 → 運動(今天)；其餘不加.
func scopeTopicBlock(q string) string { return scopeTopic(q, false) }

// scopeTopic [F1209-17] lookup = 名單內（有【查詢結果】）：不加「運動(今天)」——它會把「分析昨天的運動」硬標成今天，
// 日期由模型依【查詢結果】判斷；名單外（lookup=false）與 scopeTopicBlock 逐字相同.
func scopeTopic(q string, lookup bool) string {
	if !isAnalysisQuestion(q) || isBareAnalysis(q) {
		return ""
	}
	switch {
	case containsAny(q, weekWords):
		return "\n【分析主題】本週\n"
	case containsAny(q, sportWords) && !containsAny(q, foodWords) && !lookup:
		return "\n【分析主題】運動(今天)\n"
	}
	return ""
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// analysisRecords statsLines 已讀的近 7 天紀錄（不新增查詢）；沒有資料來源或讀取失敗時是空的.
type analysisRecords struct {
	now        time.Time
	todayStart time.Time
	meals      []meal.Meal
	workouts   []workout.Workout
}

// workoutWrittenAt 紀錄寫入時間；舊資料沒有 CreateTime 才退回 DoneAt.
// 「剛記」看寫入時間而不是運動發生時間：補記昨天的重訓，DoneAt 在昨天、卻是剛剛才記的.
func workoutWrittenAt(w *workout.Workout) time.Time {
	if !w.CreateTime.IsZero() {
		return w.CreateTime
	}
	return w.DoneAt
}

func mealWrittenAt(m *meal.Meal) time.Time {
	if !m.CreateTime.IsZero() {
		return m.CreateTime
	}
	return m.EatenAt
}

// inAnalysisWindow 寫入時間在 now 往前 analysisContextWindow 之內（剛好 30 分鐘算窗口內；時鐘誤差造成的未來時間也算）.
func inAnalysisWindow(now, at time.Time) bool {
	return !at.Before(now.Add(-analysisContextWindow))
}

type topicKind int

const (
	topicAsk topicKind = iota
	topicWorkout
	topicMeal
)

// analysisTopic resolveAnalysisTopic 的結果；Workout、Meal 指向 analysisRecords 內最近那一筆.
type analysisTopic struct {
	Kind    topicKind
	Workout *workout.Workout
	Meal    *meal.Meal
	At      time.Time // 那一筆的寫入時間.
}

// resolveAnalysisTopic [F1203-43] 窗口內只有運動 → workout；只有飲食 → meal；兩類都有或都沒有 → ask.
func resolveAnalysisTopic(rec *analysisRecords) analysisTopic {
	var w *workout.Workout
	var wAt time.Time
	for i := range rec.workouts {
		if at := workoutWrittenAt(&rec.workouts[i]); inAnalysisWindow(rec.now, at) && (w == nil || at.After(wAt)) {
			w, wAt = &rec.workouts[i], at
		}
	}
	var m *meal.Meal
	var mAt time.Time
	for i := range rec.meals {
		if at := mealWrittenAt(&rec.meals[i]); inAnalysisWindow(rec.now, at) && (m == nil || at.After(mAt)) {
			m, mAt = &rec.meals[i], at
		}
	}
	switch {
	case w != nil && m == nil:
		return analysisTopic{Kind: topicWorkout, Workout: w, At: wAt}
	case m != nil && w == nil:
		return analysisTopic{Kind: topicMeal, Meal: m, At: mAt}
	}
	return analysisTopic{Kind: topicAsk}
}

// askBackOptions [F1203-44] 反問的選項，依序：運動、飲食、整體、這週，最多 4 顆.
// 運動／飲食那顆的條件 = 今天（DoneAt、EatenAt 的台北日期）有該類紀錄，或該類有紀錄的寫入時間在窗口內（兩者任一）：
// 補記昨天的運動不在「今天」，但剛記完它，客人問「分析」時運動必須是個選項，否則等於程式替客人挑了別的主題.
func askBackOptions(rec *analysisRecords) []Option {
	var hasWorkout, hasMeal bool
	for i := range rec.workouts {
		w := &rec.workouts[i]
		hasWorkout = hasWorkout || !w.DoneAt.Before(rec.todayStart) || inAnalysisWindow(rec.now, workoutWrittenAt(w))
	}
	for i := range rec.meals {
		m := &rec.meals[i]
		hasMeal = hasMeal || !m.EatenAt.Before(rec.todayStart) || inAnalysisWindow(rec.now, mealWrittenAt(m))
	}
	opts := make([]Option, 0, 4)
	if hasWorkout {
		opts = append(opts, Option{Label: optionWorkoutText, Text: optionWorkoutText})
	}
	if hasMeal {
		opts = append(opts, Option{Label: optionMealText, Text: optionMealText})
	}
	return append(opts,
		Option{Label: optionOverallText, Text: optionOverallText},
		Option{Label: optionWeekText, Text: optionWeekText})
}

// minutesAgo 取整分鐘（不足一分鐘算 0）；未來時間算 0.
func minutesAgo(now, at time.Time) int {
	if d := now.Sub(at); d > 0 {
		return int(d / time.Minute)
	}
	return 0
}

// topicBlock [F1203-43] 放在【問題】前的主題區塊；ask 時為空字串（呼叫端已走反問）.
func (t *analysisTopic) topicBlock(rec *analysisRecords) string {
	switch t.Kind {
	case topicWorkout:
		others := make([]string, 0, len(rec.workouts))
		for i := range rec.workouts {
			if w := &rec.workouts[i]; w != t.Workout && !w.DoneAt.Before(rec.todayStart) {
				others = append(others, fitness.DescribeForAnalysis(w))
			}
		}
		other := "沒有"
		if len(others) > 0 {
			other = strings.Join(first(others, 6), "、")
		}
		return fmt.Sprintf("\n【分析主題】運動。剛記錄的是：%s（%d 分鐘前）。今天其他運動：%s\n",
			fitness.DescribeForAnalysis(t.Workout), minutesAgo(rec.now, t.At), other)
	case topicMeal:
		others := make([]string, 0, len(rec.meals))
		for i := range rec.meals {
			if m := &rec.meals[i]; m != t.Meal && !m.EatenAt.Before(rec.todayStart) {
				others = append(others, describeMeal(m))
			}
		}
		other := "沒有"
		if len(others) > 0 {
			other = strings.Join(first(others, 6), "、")
		}
		return fmt.Sprintf("\n【分析主題】飲食。剛記錄的是：%s（%d 分鐘前）。今天其他餐：%s\n",
			describeMeal(t.Meal), minutesAgo(rec.now, t.At), other)
	}
	return ""
}

// describeMeal 一餐的品項與已記錄熱量，例「牛肉麵 650 大卡（共 650 大卡）」；沒有品項熱量的舊資料只給品名.
func describeMeal(m *meal.Meal) string {
	names := make([]string, 0, len(m.Items))
	for i := range m.Items {
		if m.Items[i].Calories > 0 {
			names = append(names, fmt.Sprintf("%s %.0f 大卡", m.Items[i].Name, m.Items[i].Calories))
			continue
		}
		names = append(names, m.Items[i].Name)
	}
	desc := strings.Join(first(names, 12), "＋")
	if desc == "" {
		desc = "（沒有品名）"
	}
	if m.Total.Calories > 0 {
		desc += fmt.Sprintf("（共 %.0f 大卡）", m.Total.Calories)
	}
	return desc
}

// analysisRule10 [F1203-43] 規則 10：收到【分析主題】時以該主題為主；與規則 3（照值引用、不重算）並存，不放寬它.
const analysisRule10 = `10. 「使用者資料」之後若有【分析主題】，這一句是分析類追問，以該主題為主：` +
	`運動主題依動作明細說明練到的部位、組數與訓練量（可用明細的組數×次數×重量自己加總）、和今天其他運動的關係、下次建議，飲食只在與運動相關時一句帶過（例如蛋白質補充）；` +
	`飲食主題以那一餐為主，運動只在相關時帶過；本週主題看近 7 天的紀錄；` +
	`不得因為今天沒有飲食紀錄就改分析飲食或反問有沒有吃；明細沒有重量就不講訓練量噸數、明講重量沒有記錄，沒有記錄的數據不要編。`
