package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/models"
	"chatbot-go/internal/richmenu"
	"chatbot-go/internal/storage/database/meal"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// aiT2Quoted 固定句裡以「」引用的指令文法（helpMessage、staleDeleteConfirmMessage 由程式產生）.
var aiT2Quoted = regexp.MustCompile(`「([^」]+)」`)

// aiT2ButtonSources [F1204-05] 程式產生的按鈕文字與固定句文法：各按鈕建構函式的實際輸出、圖片選單、確認卡的 displayText、固定句裡引用的指令.
// 這份來源只讀建構函式與固定句，不讀 fixedCommandWords，所以表內多出來的字串（別名）在這裡找不到.
func aiT2ButtonSources(t *testing.T) map[string]bool {
	t.Helper()
	src := map[string]bool{}
	add := func(texts ...string) {
		for _, s := range texts {
			src[s] = true
		}
	}
	add(richmenu.Buttons()...)
	for _, items := range [][]models.QuickReplyItem{
		statsQuickReplies(), activityQuickReplies(), foodQuickReplies(), helpQuickReplies(), weatherQuickReplies(),
		durationQuickReplies(fitness.ActivityRunning), durationQuickReplies(fitness.ActivityWalking), durationQuickReplies("重訓"),
		confirmQuickReplies("確認刪除", keywordConfirmDelete),
		{finishQuickReply()},
	} {
		add(messageButtonTexts(items)...)
	}
	// 剛記的一餐下方的按鈕：份量不是 1 倍才有「原本份量」、沒有店家才有「在哪吃的」；聊天改紀錄啟用時有「修正這筆」.
	h := newEditFixture(t).h
	for _, m := range []*meal.Meal{
		{Source: meal.SourceText, Scale: 0.5}, {Source: meal.SourcePhoto, Place: &meal.Place{Name: "店"}},
	} {
		add(messageButtonTexts(h.mealActions(m))...)
	}
	// 確認卡的 postback 按鈕 displayText = 打字確認／取消的全等字串.
	if card := confirmCard("摘要", "nonce"); card.QuickReply != nil {
		for _, it := range card.QuickReply.Items {
			add(it.Action.DisplayText)
		}
	}
	// 運動記好後的「刪除這筆」按鈕、通知設定卡的開關按鈕、刪除資料確認卡：內嵌在 handler 回覆裡，從實際回覆讀.
	f := newLegacyGoldenFixture(t)
	for _, text := range []string{"跑步 30分鐘", keywordDeleteData} {
		f.send(t, text)
		add(quickReplyTexts(t, f.api)...)
	}
	// 固定句裡程式自己引用的指令.
	for _, msg := range []string{helpMessage, staleDeleteConfirmMessage, weatherPromptMessage} {
		for _, m := range aiT2Quoted.FindAllStringSubmatch(msg, -1) {
			add(m[1])
		}
	}
	return src
}

// [F1204-05] 表內每個字串都要能在某個按鈕建構函式或固定句的輸出找到；找不到 = 別名偷渡回表（決策 bff7edca-3）.
func TestFixedCommandsAreProgramGenerated(t *testing.T) {
	src := aiT2ButtonSources(t)
	if len(fixedCommandWords) < 20 {
		t.Fatalf("fixed command table has only %d entries, the table is not built", len(fixedCommandWords))
	}
	for word := range fixedCommandWords {
		if !src[word] {
			t.Errorf("fixed command %q is not produced by any button constructor or fixed message (typed alias smuggled into the table?)", word)
		}
	}
	// 正對照：來源集合本身能抓到別名——手打別名在來源裡一個都不該出現.
	for _, alias := range []string{"功能", "選單", "help", "週統計", "今天消耗", "我的資料", "使用說明", "只吃一半", "半份", "問AI", "我只吃了一半"} {
		if src[alias] {
			t.Errorf("source set contains the typed alias %q: the check would not catch an alias in the table", alias)
		}
	}
}

// [F1204-05] 手打別名一律不是固定指令（先經 AI）；按鈕實際送出的那一個字才是.
func TestFixedCommandsAreProgramGeneratedAliases(t *testing.T) {
	buttonWords := map[string]bool{
		keywordHelp: true, keywordToday: true, keywordWeek: true, keywordAsk: true, keywordTodayMeals: true, keywordOriginal: true,
		// 「問 ai」落在程式產生的「問 」前綴文法上（內容 = ai）；handleAskKeyword 仍先查 askAliases，行為與以前相同.
		"問 ai": true,
	}
	var aliases []string
	for _, set := range []map[string]bool{helpAliases, todayAliases, weekAliases, profileAliases, askAliases, todayMealAliases} {
		for k := range set {
			aliases = append(aliases, k)
		}
	}
	for k := range portionScales {
		aliases = append(aliases, k)
	}
	slices.Sort(aliases)
	for _, k := range aliases {
		if got, want := isFixedCommand(k), buttonWords[k]; got != want {
			t.Errorf("isFixedCommand(%q) = %v, want %v (only the exact button word may skip AI)", k, got, want)
		}
	}
}

// [F1204-05] 固定指令的判斷：全等、前綴文法（有內容才算）、選地區卡片；加一個字或空前綴都不是.
func TestIsFixedCommand(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{keywordToday, true},
		{keywordLogWorkout, true},
		{keywordConfirm, true},
		{keywordCancel, true},
		{keywordConfirmDelete, true},
		{keywordDeleteData, true},
		{keywordFixThis, true},
		{keywordWeatherWarningOff, true},
		{keywordQuakeOff, true},
		{"跑步", true},
		{"3公里", true},
		{"90分鐘", true},
		{"問 今天會下雨嗎", true},
		{"記錄：牛肉麵", true},
		{"選擇台北市", true},
		{"完成訂閱", true},
		{"今日統計嗎", false},
		{"今日統計 ", false},
		{"請問今日統計", false},
		{"取消這筆嗎", false},
		{"功能", false},
		{"help", false},
		{"?", false},
		{"週統計", false},
		{"問 ", false},
		{"問", false},
		{"問：天氣", false},
		{"記錄：", false},
		{"記錄 牛肉麵", false},
		{"再加一杯珍奶", false},
		{"選擇火星", false},
		{"", false},
		{"今天天氣如何", false},
	}
	for _, tt := range tests {
		t.Run(strings.ReplaceAll(tt.text, " ", "_"), func(t *testing.T) {
			if got := isFixedCommand(tt.text); got != tt.want {
				t.Errorf("isFixedCommand(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}
