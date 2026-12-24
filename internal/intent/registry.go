package intent

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/storage/database/profile"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 意圖註冊表 [F1204-02]：意圖的唯一來源。prompt（BuildPrompt）、輸出驗證（Parse）、webhook 分派表與語料同步測試都從這裡讀；
// 新增意圖 = 這裡加一列 + webhook intentRoutes 加一列 + 語料加一列，其他檔案不動.
// 舊的單意圖解析與 prompt 已隨 T2 切換刪除；本檔是意圖契約的唯一來源.

// 新契約新增的意圖名（舊的九個 + edit_record 仍定義在 intent.go）.
const (
	AskQuestion   = "ask_question"
	Chitchat      = "chitchat"
	ShowReport    = "show_report"
	ShowHelp      = "show_help"
	UpdateProfile = "update_profile"
	AdjustPortion = "adjust_portion"
	AddToMeal     = "add_to_meal"
)

// Class 意圖是讀還是寫；寫類意圖信心低時要反問而不是直接執行.
type Class int

// 意圖類別.
const (
	ClassRead Class = iota
	ClassWrite
)

// ArgSpec 一個意圖宣告的 args 鍵；Validate 收到該鍵的值與使用者原文，回傳 false 整筆輸出作廢.
type ArgSpec struct {
	Name     string
	Required bool
	Validate func(val, text string) bool
}

// Spec 註冊表的一列.
type Spec struct {
	Name  string
	Class Class
	// Describe 一行說明，prompt 與測試共用，唯一來源.
	Describe string
	Args     []ArgSpec
	// NeedOne args 全為選填時，至少要給一個（update_profile）.
	NeedOne bool
	// AllowAlsoAsk 這個意圖可以同時帶 also_ask=true（記錄又問）.
	AllowAlsoAsk bool
	// Examples 選填 few-shot 句子，只進 prompt.
	Examples []string
	// Cross 選填：逐鍵驗證與必填檢查之後，對整組 args 做跨鍵檢查（nil 跳過）；回傳 false 整筆輸出作廢.
	Cross func(args map[string]string) bool
}

// Decision 一次分類通過驗證後的結果；欄位值都來自封閉集合或已驗證的 args，Provider / Model 只給 log 用.
// Args 永遠非 nil（沒有 args 的意圖是空 map）.
type Decision struct {
	Intent, Alt, Confidence string
	AlsoAsk                 bool
	Args                    map[string]string
	Provider, Model         string
	// Reply [F1225-21] 只在帶 Hints.Pending 時有值：ReplyAnswer 或 ReplyNew.
	Reply string
	// Pick 回答選到的選項編號（1 起算）；Add 這句另外補了選項以外的內容.
	Pick []int
	Add  bool
}

// args 長度上限（字元數）；任何 args 值超過就作廢，各鍵另有自己的範圍.
const (
	maxArgRunes  = 50
	minPlaceRune = 2
)

// 封閉列舉的 args 值.
var (
	reportKinds  = []string{"today_stats", "week_stats", "today_meals", "profile"}
	portionKinds = []string{"half", "large", "double", "original"}
	sexKinds     = []string{profile.SexMale, profile.SexFemale}
)

// weatherQueryDescribe weather_query 的說明：範圍語意只寫給模型看，程式端不做任何時間詞判斷.
const weatherQueryDescribe = "想查某個地方的天氣；args.place 填訊息中出現的地名原文（2 到 50 字，不要加字、不要改寫，句中沒有地名就不填）；" +
	"args.from、args.to 填想查的日期範圍（台灣日期 YYYY-MM-DD，兩個一起給），日期照「日期對照」抄，不要自己推算：問現在、今天或沒提時間就不填 from、to（「接下來」「未來幾天」「這幾天」都算有提時間，要填）；" +
	"問特定一天（明天、後天、週三…）from、to 都填那一天；「這週」是本週星期一到星期日；「週末」是本週六到週日；" +
	"「一週」是今天起 7 天；「接下來」「未來幾天」「這幾天」（例如「接下來天氣怎樣」）from 填今天、to 至少填今天加 6 天；「下個月」是下個月 1 日到月底"

// quakeQueryDescribe [F1223-13] quake_query 的說明：時間語意只寫給模型看，程式端不做任何時間詞判斷.
const quakeQueryDescribe = "想知道地震或海嘯實際發生的情況（有沒有發生、最近有沒有、規模、震央）；" +
	"只說一句有地震、地震了、剛剛在搖，沒有問號也算，是想確認剛剛有沒有發生，不是閒聊，也不是無法判斷；args.from、args.to 填想查的台灣時間（YYYY-MM-DD HH:MM，兩個一起給），" +
	"照日期對照與現在時刻抄，不要自己推算：「剛剛」「剛才」，以及只說一句有地震、地震了這種沒寫時間的短句，都填一小時前到現在；指某一天就是那天 00:00 到 23:59；問「最近」或其他沒提時間的問句才不填；" +
	"句中地名不用填。問地震知識、防災、地震對交通的影響是 ask_question；要開關通知是 quake_on 或 quake_off"

// registry 明確列表（不用 init() 自註冊）；順序 = prompt 內的順序.
var registry = []Spec{
	{
		Name: AskQuestion, Class: ClassRead, Describe: "想問問題、請求建議或分析（包含問某食物或運動的熱量、問自己的紀錄數字），沒有要記錄或改動任何東西",
		Examples: []string{"跑步 30分鐘 會瘦嗎", "體重70是不是太重"},
	},
	{
		Name: Chitchat, Class: ClassRead, Describe: "閒聊、感想、陳述事實或對機器人說話，沒有要記錄或操作的意思（打算要做、還沒做的事也算，包括日期還沒到的運動、餐點）",
		Examples: []string{"跑步 會消耗比較多就對了", "我買了兩組沙發", "這陣子胖到 80 了"}, // [F1209-01] 變化敘述是閒聊（改寫句，不抄語料）
	},
	// [F1209-03] 整批刪除不在註冊表（規格第 301 行：破壞性操作不進註冊表），判 none.
	{Name: None, Class: ClassRead, Describe: "完全無法判斷想做什麼（單字、亂碼、意思不明），或要機器人做它沒有的功能（例如一次刪光全部紀錄）"},
	{
		Name: WeatherQuery, Class: ClassRead, Describe: weatherQueryDescribe,
		Args: []ArgSpec{
			{Name: "place", Validate: validPlace},
			{Name: ArgFrom, Validate: validDate},
			{Name: ArgTo, Validate: validDate},
		},
		Cross: weatherCross,
	},
	{
		// [F1223-10] 讀類、不開 AllowAlsoAsk.
		Name: QuakeQuery, Class: ClassRead, Describe: quakeQueryDescribe,
		Examples: []string{"地震了欸", "剛才是不是在搖", "這幾天有沒有地震"}, // 短句常被當成閒聊或看不懂（改寫句，不抄語料）
		Args: []ArgSpec{
			{Name: ArgFrom, Validate: validQuakeTime},
			{Name: ArgTo, Validate: validQuakeTime},
		},
		Cross: quakeCross,
	},
	{Name: ListSubscriptions, Class: ClassRead, Describe: "問自己開了哪些通知"},
	{
		Name: ShowReport, Class: ClassRead,
		Describe: "想看自己的統計或紀錄，args.report 只能是 today_stats（今日熱量收支）、week_stats（本週統計）、" +
			"today_meals（今天吃了什麼）、profile（自己的身體資料）其中之一",
		Args: []ArgSpec{{Name: "report", Required: true, Validate: oneOf(reportKinds)}},
	},
	{Name: ShowHelp, Class: ClassRead, Describe: "想知道機器人有什麼功能、怎麼使用"},
	{Name: LogMeal, Class: ClassWrite, AllowAlsoAsk: true, Describe: "使用者說自己已經吃或喝了什麼，或要求記下一餐；" +
		"問句、想吃或打算吃（還沒吃）、日期還沒到的（明天、後天、下週的餐點，就算寫了份量）都不是；同一句也說了已經吃過的，照記（同時在問就把 also_ask 填 true）；整句只是在問的不算"},
	{Name: LogWorkout, Class: ClassWrite, AllowAlsoAsk: true, Describe: "使用者說自己已經做了運動（含重訓），或要記運動；" +
		"問句、打算要做（還沒做）、日期還沒到的（明天、後天、下週的運動，就算寫了重量、次數或時間）都不是；" +
		"同一句也說了已經做完的（例如「今天…，明天再…」），照記（同時在問就把 also_ask 填 true）；整句只是在問的不算" +
		"；叫你記、或講出動作加重量或次數，而沒有問句、打算、未來時間的，也是要記運動" +
		// [F1226-10] 只是買到器材不算運動紀錄.
		"；例外：句子裡寫了買東西的詞（買了、買到、入手之類），而且沒有動作名稱、沒有做幾組、也沒有運動多久（只寫了幾下不算有做），公斤、幾下只是在講那件器材，就是 chitchat、confidence 填 high，不是記運動" +
		"（在這種句子裡，啞鈴、槓鈴、跑步機這類器材名稱不算動作；「一組啞鈴」的一組是一套器材，不算組數）；句子裡沒有買東西的詞，器材加重量、次數或組數就是記運動；有買東西的詞、同一句有說做了什麼動作、跑了多久或做了幾組的，也照記運動"}, // [F1223-13]
	{
		Name: UpdateProfile, Class: ClassWrite, NeedOne: true,
		Describe: "整句都在陳述自己目前的身體數值，args 可給 weight_kg（體重公斤）、height_cm（身高公分）、age（年齡）、sex（male 或 female），至少一個，數字要和訊息原文一模一樣；" +
			"問句、重訓重量、食物重量、第三人的數值、「最近瘦到」這類都不是",
		Args: []ArgSpec{
			{Name: "weight_kg", Validate: profileNumber("weight_kg")},
			{Name: "height_cm", Validate: profileNumber("height_cm")},
			{Name: "age", Validate: profileNumber("age")},
			{Name: "sex", Validate: validSex},
		},
	},
	{Name: EditRecord, Class: ClassWrite, Describe: "想修改或刪除自己已經記錄的餐點或運動（熱量不對、補充漏掉的食材或份量、改數字、刪掉某筆、改運動時間或距離）"},
	{
		Name: AdjustPortion, Class: ClassWrite, Describe: "針對剛記下的那一餐調整份量，args.portion 只能是 half（只吃一半）、large（大份）、double（兩份）、original（原本份量）其中之一",
		Args: []ArgSpec{{Name: "portion", Required: true, Validate: oneOf(portionKinds)}},
	},
	{
		Name: AddToMeal, Class: ClassWrite, Describe: "在剛記下的那一餐再加一樣食物，args.food 填要加的食物原文（1 到 50 字，不要改寫）",
		Args: []ArgSpec{{Name: "food", Required: true, Validate: validFood}},
	},
	{Name: WeatherWarningOn, Class: ClassWrite, Describe: "想開啟天氣特報通知"},
	{Name: WeatherWarningOff, Class: ClassWrite, Describe: "想關閉天氣特報通知"},
	{Name: QuakeOn, Class: ClassWrite, Describe: "想開啟地震或海嘯通知"},
	{Name: QuakeOff, Class: ClassWrite, Describe: "想關閉地震或海嘯通知"},
}

// Specs 回傳註冊表的複本（呼叫端改動不影響註冊表）.
func Specs() []Spec {
	out := make([]Spec, len(registry))
	for i, s := range registry {
		s.Args = append([]ArgSpec(nil), s.Args...)
		s.Examples = append([]string(nil), s.Examples...)
		out[i] = s
	}
	return out
}

// lookup 依意圖名找註冊表那一列.
// 回傳註冊表內那一列的指標，呼叫端只讀、不得改動.
func lookup(name string) (*Spec, bool) {
	for i := range registry {
		if registry[i].Name == name {
			return &registry[i], true
		}
	}
	return nil, false
}

// oneOf 值必須是封閉列舉的其中之一.
func oneOf(allowed []string) func(val, text string) bool {
	return func(val, _ string) bool { return slices.Contains(allowed, val) }
}

// validPlace weather_query.place：2–50 字且必須是原文子字串（地名服務只收這個值）.
func validPlace(val, text string) bool {
	n := utf8.RuneCountInString(val)
	return n >= minPlaceRune && n <= maxArgRunes && strings.Contains(text, val)
}

// validSex update_profile.sex [F1207-02]：必須是封閉列舉之一，且等於規則（fitness.ParseProfile）從原文抽到的性別，
// 「體重 70 我男友 30歲」配模型回 female 不能寫進傳訊者的身體資料.
// 已知代價：規則抽不到性別的寫法（例「男 175 70公斤 30歲」）AI 給的 sex 也不收 —— 往不寫的方向錯.
func validSex(val, text string) bool {
	if !oneOf(sexKinds)(val, text) {
		return false
	}
	p, _ := fitness.ParseProfile(text)
	return p.Sex == val
}

// validFood add_to_meal.food：1–50 字且必須是原文子字串.
func validFood(val, text string) bool {
	n := utf8.RuneCountInString(val)
	return n >= 1 && n <= maxArgRunes && strings.Contains(text, val)
}

// asciiNumber 原文裡以阿拉伯數字寫的數字記號（整數或小數）；Go RE2 的 \d 只比 ASCII 0-9.
var asciiNumber = regexp.MustCompile(`\d+(?:\.\d+)?`)

// NumberSpans [F1208-64] 原文裡每個阿拉伯數字記號的 [起, 迄) byte 位移，與 numberInText 同一套切法；
// 否決端（webhook 的 thirdPersonNear）用它找數字出現位置，兩端對數字邊界只有一份定義.
func NumberSpans(text string) [][]int {
	return asciiNumber.FindAllStringIndex(text, -1)
}

// numberInText val 必須和原文中某個完整的阿拉伯數字記號一模一樣（「65」不能取自「165」或「65.5」）.
func numberInText(val, text string) bool {
	return slices.Contains(asciiNumber.FindAllString(text, -1), val)
}

// profileNumber update_profile 的數字欄位：必須出現在原文、是正數，且過 fitness.ValidateProfile 的範圍（唯一一份範圍）.
// age 只收整數.
func profileNumber(field string) func(val, text string) bool {
	return func(val, text string) bool {
		if !numberInText(val, text) {
			return false
		}
		n, err := strconv.ParseFloat(val, 64)
		if err != nil || n <= 0 {
			return false
		}
		var p profile.Profile
		switch field {
		case "weight_kg":
			p.WeightKG = n
		case "height_cm":
			p.HeightCM = n
		case "age":
			if n != math.Trunc(n) {
				return false
			}
			p.Age = int(n)
		default:
			return false
		}
		return fitness.ValidateProfile(&p) == nil
	}
}
