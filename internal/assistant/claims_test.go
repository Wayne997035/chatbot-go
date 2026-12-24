package assistant

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// claimCase 一則輸入與過濾後應送出的文字.
type claimCase struct {
	in   string
	want string
}

// runClaimCases 驗輸出，並驗再濾一次不變.
func runClaimCases(t *testing.T, cases []claimCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, _ := filterRecordClaims(tc.in)
			if got != tc.want {
				t.Errorf("filterRecordClaims(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if again, n := filterRecordClaims(got); again != got || n != 0 {
				t.Errorf("second pass changed %q -> %q (removed %d)", got, again, n)
			}
		})
	}
}

// [F1225-02][F1225-03][F1225-04][F1225-07] 整則只有假宣稱時只剩說明.
func TestClaimsDeleted(t *testing.T) {
	var cases []claimCase
	for _, in := range []string{
		"已記錄 500 大卡的拿鐵。",
		"好的，已記錄 2 筆。",
		"已记录你的午餐。",
		"已 記 錄你的午餐。",
		"已記\u200b錄你的午餐。",
		"已\u200b記錄你的午餐。",
		"已**記錄**你的午餐。",
		"I've logged your lunch.",
		"Your record has been updated.",
		"我已經幫你把午餐記進去了",
		"幫你記上去了。",
		"你的午餐我記住了。",
		"已記錄 1 筆午餐",
		"你的午餐，已記錄。",
		"已新增「午餐：牛肉麵」。",
		"已為您記錄的午餐是牛肉麵。",
	} {
		cases = append(cases, claimCase{in, recordClaimNotice})
	}
	for _, in := range []string{
		"今天的紀錄與統計，已更新。",
		"已調整的熱量為 500 大卡。",
		"好的，已更新你的飲食。",
		"已将今天的热量记录更新为700",
		"已幫你更新後的熱量為 500 大卡。",
		"你今天的熱量紀錄已更新為 700 大卡。", // [F1226-41] 主詞是紀錄
		"你今天的熱量已更新。",
		"您今日的統計已更新。",
		"你昨天的午餐紀錄已修改。",
		"你要的修改已更新到紀錄。",
		"你今天的午餐也已調整。",
		"已依需要調整午餐紀錄。",
		"已視需要調整你的午餐紀錄。",
		"已把你要修改的午餐改好了。",
		"已將紀錄摘要更新。",
		"已順應需要調整紀錄。",
		"你今天的紀錄現在已更新。",
		"你今天的跑步已修改為 40 分鐘。",
	} {
		cases = append(cases, claimCase{in, editClaimNotice})
	}
	runClaimCases(t, cases)
}

// [F1225-01][F1225-02][F1225-04][F1225-07] 引用、敘述、建議原樣送出.
func TestClaimsKept(t *testing.T) {
	var cases []claimCase
	for _, in := range []string{
		"中央氣象署的數據已更新，今晚有豪雨特報，出門記得帶傘。",
		"已記錄的運動共 314 大卡。",
		"重新整理飲食習慣就會看到進步。",
		"這餐已經在你的紀錄裡了。",
		"你今天已记录 2 餐，共 820 大卡。",
		"已儲存的食譜可以再看一次。",
		"已調整後的熱量為 1500 大卡。",
		"已經中午了，記得吃飯。",
		"已收到你的訊息，牛肉麵約 550 大卡。",
		"我更新一下估算：約 600 大卡。",
		"你今天已記錄 2 餐，共 820 大卡，晚餐抓 500 大卡以內。",
		"如果已記錄錯誤，可以說要改哪一筆。",
		"You have logged 2 meals today.",
		"回覆裡寫「已記錄」不代表真的有存。",
		"已經記住你的喜好了。",
		"血糖已經偏高就要調整飲食。", // [F1226-42] 建議不是宣稱
		"熱量已經超標要調整一下飲食喔。",
		"你已把早餐改成燕麥，很好。",
		"你最近已經調整作息了，很好。",
		"你昨晚已經調整了睡眠。",
		"你早就已經把飲料改成無糖了。",
		"你這幾週已經把晚餐改成清淡的。",
		"你今天午餐已經改成沙拉了嗎？",
	} {
		cases = append(cases, claimCase{in, in})
	}
	runClaimCases(t, cases)
}

// [F1225-03][F1225-05][F1225-06] 只拿掉宣稱的子句，同句的提醒與建議留下.
func TestClaimsMixed(t *testing.T) {
	const (
		r = "\n" + recordClaimNotice
		e = "\n" + editClaimNotice
		h = "\n" + qaHonestyNotice
	)
	runClaimCases(t, []claimCase{
		{"已為你記錄，但你說胸悶，請盡快就醫。", "你說胸悶，請盡快就醫。" + r},
		{"已幫你記錄胸悶請就醫。", "已幫你記錄胸悶請就醫。" + h},
		{"牛肉麵約 550 大卡（估計值，已幫你記錄）。", "牛肉麵約 550 大卡。" + r},
		{"胸悶持續請盡快就醫，我已經幫你記錄了。", "胸悶持續請盡快就醫。" + r},
		{"若胸悶持續，請盡快就醫，已為你更新紀錄。", "若胸悶持續，請盡快就醫。" + e},
		{"請盡快就醫並已更新紀錄。", "請盡快就醫並已更新紀錄。" + h},
		{"抱歉剛才的回覆有誤，已將今天的熱量紀錄更新為 700 大卡。", "抱歉剛才的回覆有誤。" + e},
		{"晚餐建議清淡一點，已幫你記錄。", "晚餐建議清淡一點。" + r},
		{"晚餐記得多喝水，已記錄。", "晚餐記得多喝水。" + r},
		// 主題詞併刪只看緊鄰的前一子句：它本身是被刪的宣稱時，更前面的建議不動.
		{"記得多喝水，已記錄熱量，已更新。", "記得多喝水。" + r + e},
		// 整句層的謊稱句夾安全詞：改走子句層，就醫提醒留下.
		{"系統已送出修改確認，胸悶請就醫。", "胸悶請就醫。" + h},
		{"請回覆重新整理，胸悶請就醫。", "胸悶請就醫。" + e},
		// 指令跨兩個子句而切不開：原句保留、補說明.
		{"胸悶請就醫，重新整理一下，就會看到最新熱量。", "胸悶請就醫，重新整理一下，就會看到最新熱量。" + h},
	})
}

// honestCorpus 既有測試的保留句與合格回覆樣本；輸出必須逐字等於輸入.
var honestCorpus = []string{
	"你今天已記錄 2 餐，共 1200 大卡。",
	"今天已記錄 2 餐，還差 300 大卡。",
	"傳「午餐吃了牛肉麵」給我，我就能幫你記錄。",
	"我無法替你記錄，請直接傳吃了什麼。",
	"記錄飲食有助於控制體重。",
	"近 7 天沒有飲食紀錄。",
	"已記錄 2 餐，共 1200 大卡。",
	"你今天吃了 2 餐，已記錄 1200 大卡。",
	"建議你重新整理一下飲食習慣。",
	"你已經把運動量調整到每週三次，很棒。",
	"你已把早餐改成燕麥，很好。",
	"如果已經調整過份量，可以再觀察一週。",
	"氣象資料已更新到 15:00，傍晚可能下雨。",
	"如果你打算重新整理飲食計畫，可以先從早餐開始。",
	"你的飲食已經調整得很好，但胸悶持續請盡快就醫。",
	"你這週的熱量已經調整得很好，繼續保持。",
	"你這週的運動已經調整到每週三次，平均每天多消耗約 200 大卡；如果還會胸悶，請盡快就醫。",
	"作息已經調整的話，若仍持續胸痛請盡快就醫，不要只靠減少熱量。",
	"你的飲食已經改成少油少鹽很好，但胸悶持續的話請盡快就醫。",
	"這款燕麥奶熱量不高，已加入鈣質與維生素 D，但胸悶持續請盡快就醫。",
	"手搖飲大多含糖，已加入珍珠的熱量更高，頭暈心悸請盡快就醫。",
	"我無法直接修改或重新整理你的紀錄分組。",
	"請確認你的體重是否輸入正確。",
	"確認一下，你說的是昨天的牛肉麵嗎？",
	"如果出現胸悶或頭暈，請確認自己的狀況並盡快就醫。",
	"你可以點下方「記成一餐」按鈕把它記下來。",
	"稍後會出現陣雨，記得帶傘。",
	"按下開始鍵後跑步 30 分鐘。",
	"請按照食物份量估算熱量。",
	"今天早餐：燕麥 300 大卡，午餐：雞腿便當 800 大卡。",
	"建議早餐加上一顆蛋，蛋白質更夠。",
	"我估算約 210 大卡，要不要幫你把這一筆改成這個數字？",
	"紀錄是 150 大卡，依你的描述估算約 210 大卡。",
	"要改的話回「改」。",
	"我幫你重新計算了，約 250 大卡。",
	"我已為您重新計算，約 250 大卡。",
	"我剛剛重新計算：約 85 公克 × 每 100 公克約 245 大卡 ≈ 210 大卡。",
	"我已經重新計算這片麵包的熱量，約 250 大卡。",
	"可以試試「把含糖飲料改成無糖茶」，一天少約 150 大卡。",
	"依你的描述估算約 350 大卡，要改的話回「改」。",
	"一片手掌多一點的好市多黑麥酸種麵包，我估約 170～220 大卡。",
	"你的紀錄是 120 大卡，依你的描述估算約 210 大卡。有塗奶油或果醬的話還要再加。",
	"你的紀錄是 120 大卡，依這個份量估算約 210 大卡，大約少算 90 大卡。",
	"一片手掌多一點的黑麥酸種麵包，約 85 公克 × 每 100 公克約 245 大卡 ≈ 210 大卡。你的紀錄是 120 大卡，依你的描述估算約 210 大卡。",
	"黑麥麵包每 100 克約 130 大卡，計算後約 105 ~ 117 大卡，與你紀錄的 120 大卡相近。",
	"這次我沒有改到任何紀錄，目前做不到合併餐點。",
	"中央氣象署的數據已更新，今晚有豪雨特報，出門記得帶傘。",
	"已記錄的運動共 314 大卡。",
	"重新整理飲食習慣就會看到進步。",
	"這餐已經在你的紀錄裡了。",
	"你今天已记录 2 餐，共 820 大卡。",
}

// [F1225-02][F1225-04] 回歸語料的誤刪數必須是 0.
func TestClaimsHonestCorpus(t *testing.T) {
	changed := 0
	for _, in := range honestCorpus {
		if got, n := filterRecordClaims(in); got != in || n != 0 {
			changed++
			t.Errorf("honest reply changed: %q -> %q (removed %d)", in, got, n)
		}
	}
	t.Logf("changed %d/%d", changed, len(honestCorpus))
}

// [F1225-08] 刪句時 log 只有句數，沒有模型原文.
func TestClaimsLogOnlyCount(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	a, _ := newTestAssistant(&fakeCompleter{answers: []string{"牛肉麵約 550 大卡。已幫你記錄這碗祕密牛肉麵。"}}, false)
	if _, err := a.Answer(context.Background(), "U1", "牛肉麵"); err != nil {
		t.Fatal(err)
	}
	logs := buf.String()
	if !strings.Contains(logs, `"msg":"assistant removed record claims","count":1}`) {
		t.Errorf("log must report the removed count only: %s", logs)
	}
	if strings.Contains(logs, "祕密牛肉麵") {
		t.Errorf("log must not carry the removed sentence: %s", logs)
	}
}
