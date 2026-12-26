// Package intent 判斷一則沒被任何規則接住的聊天訊息想做什麼（[F30-60]）.
//
// [F1204-04] 提示詞由註冊表產生（registry.go / prompt.go）、輸出解析是封閉契約（parse.go）；本檔只剩分類器與退路用的舊閘門.
// webhook 只依賴 Classify，拿到的是驗證過的 Decision（封閉意圖＋信心＋封閉 args）；AI 輸出的任何字串都不得當回覆文字、userID、地區或文件 ID 使用.
package intent

import (
	"chatbot-go/internal/ai"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Completer AI 生成（*ai.Router 實作）；與 fitness.Completer 同形.
type Completer interface {
	Complete(ctx context.Context, req *ai.Request) ai.Result
}

// 意圖（封閉列舉；模型輸出不在這份清單內一律丟棄）.
const (
	ListSubscriptions = "list_subscriptions"
	WeatherWarningOn  = "weather_warning_on"
	WeatherWarningOff = "weather_warning_off"
	QuakeOn           = "quake_on"
	QuakeOff          = "quake_off"
	WeatherQuery      = "weather_query"
	// EditRecord 客人要改或刪自己的紀錄；只決定要不要叫修改規劃器，本身沒有寫入權限.
	// [F33-17] 註冊於 registry.go（不帶 args）.
	EditRecord = "edit_record"
	// LogMeal [F32-05] 使用者說自己已經吃或喝了什麼、或要求記下一餐.
	LogMeal = "log_meal"
	// LogWorkout [F32-05] 使用者說自己做了運動或要記運動.
	LogWorkout = "log_workout"
	None       = "none"
)

// 信心；意圖列舉見上方與 registry.go.
const (
	ConfidenceHigh     = "high"
	ConfidenceLow      = "low"
	intentPromptMarker = "JSON"
)

// 分類失敗的原因類別（只給 log 用；不含使用者文字）.
var (
	// ErrUnavailable AI 沒有給出任何結果（逾時、全部供應商失敗、未啟用）.
	ErrUnavailable = errors.New("intent: ai unavailable")
	// ErrInvalidOutput AI 有回答但不符合格式.
	ErrInvalidOutput = errors.New("intent: invalid output")
)

// Hints [F1204-04] 送進分類器的旗標（隱私：不送 userID、紀錄、對話歷史）.
// [F1225-20] 自由文字只有 Pending：上一句使用者自己打的字與那張卡的問句、選項.
type Hints struct {
	// LastTurnOfferedEdit 上一輪助理剛提議「要不要改成…」；使用者回「好」「要」時才能判成 edit_record.
	LastTurnOfferedEdit bool
	// AfterWeather [F1215-67] 上一輪剛回了天氣預報；只換地點的追問（「那士林呢」）才判得出是在查天氣.
	AfterWeather bool
	// Pending [F1225-20] 剛反問過使用者時非 nil，輸出多 reply、pick、add 三欄.
	Pending *PendingHint
}

// classifyAttemptTimeout 分類請求單次嘗試的上限：卡死的第一家 2.5 秒後換下一家，5 秒階段預算內最多兩次嘗試.
const classifyAttemptTimeout = 2500 * time.Millisecond

// editOfferHint LastTurnOfferedEdit 為真時附在使用者訊息後的固定句（程式常數，不含使用者輸入）.
const editOfferHint = "\n旗標：上一輪助理剛提議要修改紀錄；使用者的「好」「要」「對」這類肯定短句是同意修改，判 edit_record。"

// afterWeatherHint [F1215-67] AfterWeather 為真時附在使用者訊息後的固定句（程式常數，不含使用者輸入）.
// [F1221-05] 只換時間或地點的追問都判 weather_query：地點填 place、時間填 from / to.
// [F1225-23] 問冷熱、下雨、帶傘、適不適合出門也算；沒講時間也沒講地點時填今天.
// [F1225-24] 沒填 place 時由 webhook 沿用上次地點.
const afterWeatherHint = "\n旗標：上一輪使用者剛查過天氣；沒講地點的天氣追問也判 weather_query，包含換地點、換時間（例如「那士林呢」「那明天呢」），" +
	"以及問冷熱、下雨、要不要帶傘、適不適合出門（例如「明天會很冷嗎」「明天適合出門嗎」）；" +
	"place 填句中地點原文（沒有就不填），時間用 from、to，沒講時間也沒講地點時 from、to 都填今天。沒有在問天氣的（講打算或心情、記飲食運動、問自己的紀錄）照常判。"

// classifyNow 取得「現在」；套件層變數，測試可換.
var classifyNow = time.Now

// taipei 台灣時區（照 internal/nutrition/day.go）；載入失敗時用固定 +8.
var taipei = loadTaipei()

func loadTaipei() *time.Location {
	if loc, err := time.LoadLocation("Asia/Taipei"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*60*60)
}

// weekdayNames 依 time.Weekday 排列（週日 = 0）.
var weekdayNames = [...]string{"日", "一", "二", "三", "四", "五", "六"}

// todayLine [F1221-05] 分類 Prompt 最前面的一行：台灣日期、星期與日期對照. 模型自己推算「這週」會算錯
// （實測週一問「這週」回上週六到這週五），所以常用的範圍都由程式算好給它照抄.
func todayLine(now time.Time) string {
	local := now.In(taipei)
	day := func(n int) time.Time { return local.AddDate(0, 0, n) }
	span := func(from, to time.Time) string { return from.Format(dateLayout) + "～" + to.Format(dateLayout) }
	week := make([]string, 0, 7)
	for i := range 7 {
		week = append(week, day(i).Format(dateLayout)+"（"+weekdayNames[day(i).Weekday()]+"）")
	}
	monday := -(int(local.Weekday()) + 6) % 7 // 這週一離今天幾天（週一 = 0、週日 = -6）
	nextMonth := time.Date(local.Year(), local.Month()+1, 1, 0, 0, 0, 0, taipei)
	return "今天是 " + local.Format(dateLayout) + "（星期" + weekdayNames[local.Weekday()] + "）。日期對照：明天 " +
		day(1).Format(dateLayout) + "；後天 " + day(2).Format(dateLayout) + "；今天起七天 " + strings.Join(week, "、") +
		"；這週 " + span(day(monday), day(monday+6)) + "；這週末 " + span(day(monday+5), day(monday+6)) +
		"；下週 " + span(day(monday+7), day(monday+13)) + "；下個月 " + span(nextMonth, nextMonth.AddDate(0, 1, -1)) + "\n"
}

// nowLine [F1223-12] 接在使用者訊息之後的現在時刻行：「剛剛」可能跨日、日期對照沒有昨天與前天，所以由程式算好給模型照抄.
func nowLine(now time.Time) string {
	local := now.In(taipei)
	return "\n現在時刻 " + local.Format("15:04") + "；一小時前是 " + local.Add(-time.Hour).Format(quakeTimeLayout) +
		"；昨天 " + local.AddDate(0, 0, -1).Format(dateLayout) + "；前天 " + local.AddDate(0, 0, -2).Format(dateLayout) + "。"
}

// Classifier 把訊息分類成意圖.
type Classifier struct {
	completer Completer
}

// New 建立分類器；completer 為 nil 時回傳 nil（AI 未啟用）.
func New(c Completer) *Classifier {
	if c == nil {
		return nil
	}
	return &Classifier{completer: c}
}

// intentHintWords [F30-60] 閘門的提示詞：訊息含任一詞才可能是「想操作通知或查天氣」；唯一一份，提示詞與測試都不另存副本.
// [F32-04] 末尾「吃」「喝」讓長句記餐訊息（「今天中午吃…晚餐則吃…」）進得了意圖 AI；
// 只加這兩字：不加「餐」（午餐/早餐開頭的句子規則已先接住，加了只讓「餐廳」「餐具」白花 AI）、
// 不加「便當」（多半是點餐或問價，記餐句幾乎必帶吃/喝）。代價：含吃/喝又沒被規則接住的訊息每則多 1 次意圖 AI 呼叫。
var intentHintWords = []string{
	"天氣", "氣象", "下雨", "氣溫", "溫度", "降雨", "通知", "特報", "警報", "警告",
	"地震", "海嘯", "訂閱", "推播", "提醒", "開啟", "關閉", "打開", "取消", "停止",
	// [F33-17] 改紀錄的提示詞：粗篩「值得花一次分類呼叫」，不決定改什麼（分類器沒有寫入權限）.
	// 「你要直接更新正確啦」9 字、沒有天氣類提示詞，不加這些進不了分類器.
	"紀錄", "記錄", "熱量", "大卡", "卡路里", "kcal", "份量", "公克", "重新", "更新", "修改", "更正", "修正",
	"改成", "改為", "刪", "算錯", "不對", "少算", "多算", "漏", "應該比", "應該是", "其實", "裡面有", "有加", "加了",
	"太少", "太多", "太低", "太高", "低估", "高估",
	"吃", "喝",
	// [F34-26] 時段字：「中午 黑麥酸種麵包兩個手掌大小」沒有吃/喝字眼，不加進不了分類器（user 決策：有明說早上/中午/晚上就要分得出來）.
	// 只加閘門、不放寬 LooksLikeMealLog；代價：含時段字的一般聊天每則多 1 次意圖呼叫，佔每日 intentDailyLimit.
	"早上", "中午", "下午", "晚上", "早餐", "午餐", "晚餐", "宵夜", "消夜", "點心", "下午茶",
}

// PassesGate [F30-60][F36-03] 只看提示詞，含任一詞才過.
// [F1204-04] AI 先判斷後，打字訊息不再靠它決定要不要問分類 AI；現在只由 AI 不可用時的退路（legacySteps，router.go）
// 與重訓判斷（strength_handler.go）使用.
func PassesGate(text string) bool {
	text = strings.ReplaceAll(strings.TrimSpace(text), "臺", "台")
	lower := strings.ToLower(text)
	for _, w := range intentHintWords {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

// Classify 呼叫 AI 一次並驗證輸出；逾時由呼叫端的 ctx 決定. 錯誤只有 ErrUnavailable / ErrInvalidOutput 兩類.
func (c *Classifier) Classify(ctx context.Context, text string, hints Hints) (Decision, error) {
	if c == nil || c.completer == nil {
		return Decision{}, ErrUnavailable
	}
	quoted, err := json.Marshal(text) // 當成 JSON 字串資料，使用者文字無法跳出這個引號
	if err != nil {
		return Decision{}, ErrInvalidOutput
	}
	now := classifyNow() // [F1223-12] 兩行用同一個現在時間.
	prompt := todayLine(now) + "使用者訊息（JSON 字串）：" + string(quoted) + nowLine(now)
	prompt += flagLines(hints)
	parse := parserFor(text, hints.Pending) // Accept 與最後解析用同一份契約.
	res := c.completer.Complete(ctx, &ai.Request{
		System: BuildPrompt(),
		Prompt: prompt,
		JSON:   true,
		Accept: func(answer string) bool {
			_, ok := parse(normalizeTai(answer))
			return ok
		},
		AttemptTimeout: classifyAttemptTimeout,
	})
	if !res.OK() {
		return Decision{}, ErrUnavailable
	}
	out, ok := parse(normalizeTai(res.Text))
	if !ok {
		return Decision{}, ErrInvalidOutput
	}
	out.Provider, out.Model = res.Provider, res.Model
	return out, nil
}

// flagLines 接在使用者訊息之後的旗標句；反問內容排最前面.
func flagLines(hints Hints) string {
	var lines string
	if hints.Pending != nil {
		lines = pendingLine(hints.Pending)
	}
	if hints.LastTurnOfferedEdit {
		lines += editOfferHint
	}
	if hints.AfterWeather {
		lines += afterWeatherHint
	}
	return lines
}

// parserFor [F1225-21] 沒有反問用 Parse，有反問用 parsePending.
func parserFor(text string, pending *PendingHint) func(raw string) (Decision, bool) {
	if pending == nil {
		return func(raw string) (Decision, bool) { return Parse(raw, text) }
	}
	options := len(pending.Options)
	return func(raw string) (Decision, bool) { return parsePending(raw, text, options) }
}

// normalizeTai [F302-01] 與 webhook 對原文的轉換相同（臺→台）：呼叫端送進來的原文已經轉過，模型卻常把地名寫回「臺北」，
// 不轉的話 args.place 比不上原文子字串、整筆被當成無效輸出. 只在解析前對模型輸出做，不改使用者原文.
func normalizeTai(s string) string { return strings.ReplaceAll(s, "臺", "台") }
