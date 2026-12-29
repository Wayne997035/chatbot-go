package intent

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// aiT1Raw 組一筆「欄位全給」的模型輸出；args 是 JSON 物件字面量.
func aiT1Raw(intent, alt, conf string, alsoAsk bool, args string) string {
	ask := "false"
	if alsoAsk {
		ask = "true"
	}
	return `{"intent":"` + intent + `","confidence":"` + conf + `","alt":"` + alt + `","also_ask":` + ask + `,"args":` + args + `}`
}

// [F1204-02] TestParseClosedContract 守住封閉輸出契約：欄位缺漏、多鍵、未註冊意圖、also_ask 出現在非記錄意圖、args 超長、
// 數字不在原文等任何一項不符，整筆作廢（ok=false）；合法輸出 ok=true 且欄位等於輸入.
func TestParseClosedContract(t *testing.T) {
	long51 := strings.Repeat("山", 51)
	long50 := strings.Repeat("山", 50)

	valid := []struct {
		name string
		raw  string
		text string
		want Decision
	}{
		{
			"log_meal high", aiT1Raw(LogMeal, "", "high", false, `{}`), "午餐吃了牛肉麵",
			Decision{Intent: LogMeal, Confidence: ConfidenceHigh, Args: map[string]string{}},
		},
		{
			"log_workout also_ask", aiT1Raw(LogWorkout, "", "high", true, `{}`), "今天跑步 30分鐘 消耗多少",
			Decision{Intent: LogWorkout, Confidence: ConfidenceHigh, AlsoAsk: true, Args: map[string]string{}},
		},
		{
			"low with alt", aiT1Raw(LogWorkout, UpdateProfile, "low", false, `{}`), "跑步 30分鐘 體重 70",
			Decision{Intent: LogWorkout, Alt: UpdateProfile, Confidence: ConfidenceLow, Args: map[string]string{}},
		},
		{
			"weather_query place substring", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"日月潭"}`), "日月潭天氣",
			Decision{Intent: WeatherQuery, Confidence: ConfidenceHigh, Args: map[string]string{"place": "日月潭"}},
		},
		{
			"weather_query place 50 runes", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"`+long50+`"}`), long50,
			Decision{Intent: WeatherQuery, Confidence: ConfidenceHigh, Args: map[string]string{"place": long50}},
		},
		{
			"weather_query declares place/from/to", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"內湖","from":"2026-12-21","to":"2026-12-27"}`), "內湖這週天氣",
			Decision{Intent: WeatherQuery, Confidence: ConfidenceHigh, Args: map[string]string{"place": "內湖", "from": "2026-12-21", "to": "2026-12-27"}},
		},
		{
			"weather_query empty place means not given",
			aiT1Raw(WeatherQuery, "", "high", false, `{"place":"","from":"2026-12-22","to":"2026-12-22"}`), "明天會下雨嗎",
			Decision{Intent: WeatherQuery, Confidence: ConfidenceHigh, Args: map[string]string{"from": "2026-12-22", "to": "2026-12-22"}},
		},
		{
			"quake_query empty range means not given", aiT1Raw(QuakeQuery, "", "high", false, `{"from":"","to":""}`), "有地震嗎",
			Decision{Intent: QuakeQuery, Confidence: ConfidenceHigh, Args: map[string]string{}},
		},
		{
			"update_profile number as string", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"65","sex":"male"}`), "我65公斤 男",
			Decision{Intent: UpdateProfile, Confidence: ConfidenceHigh, Args: map[string]string{"weight_kg": "65", "sex": "male"}},
		},
		{
			"update_profile number as json number", aiT1Raw(UpdateProfile, "", "high", false, `{"height_cm":175,"age":30}`), "身高175 30歲",
			Decision{Intent: UpdateProfile, Confidence: ConfidenceHigh, Args: map[string]string{"height_cm": "175", "age": "30"}},
		},
		{
			"show_report enum", aiT1Raw(ShowReport, "", "high", false, `{"report":"week_stats"}`), "週統計",
			Decision{Intent: ShowReport, Confidence: ConfidenceHigh, Args: map[string]string{"report": "week_stats"}},
		},
		{
			"adjust_portion enum", aiT1Raw(AdjustPortion, "", "high", false, `{"portion":"half"}`), "我只吃了一半",
			Decision{Intent: AdjustPortion, Confidence: ConfidenceHigh, Args: map[string]string{"portion": "half"}},
		},
		{
			"add_to_meal food substring", aiT1Raw(AddToMeal, "", "high", false, `{"food":"一杯珍奶"}`), "再加一杯珍奶",
			Decision{Intent: AddToMeal, Confidence: ConfidenceHigh, Args: map[string]string{"food": "一杯珍奶"}},
		},
		{
			"wrapped in prose", "好的：\n```json\n" + aiT1Raw(Chitchat, "", "low", false, `{}`) + "\n```", "看來運動不夠多",
			Decision{Intent: Chitchat, Confidence: ConfidenceLow, Args: map[string]string{}},
		},
		{
			"none low", aiT1Raw(None, AskQuestion, "low", false, `{}`), "男",
			Decision{Intent: None, Alt: AskQuestion, Confidence: ConfidenceLow, Args: map[string]string{}},
		},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			got, ok := Parse(tc.raw, tc.text)
			if !ok {
				t.Fatalf("Parse(%q) ok=false, want true", tc.raw)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Parse(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
		text string
	}{
		{"no braces", "我覺得是 log_meal", "午餐吃了牛肉麵"},
		{"not json", `{intent: log_meal}`, "午餐吃了牛肉麵"},
		{"missing intent", `{"confidence":"high","alt":"","also_ask":false,"args":{}}`, "x"},
		{"missing confidence", `{"intent":"log_meal","alt":"","also_ask":false,"args":{}}`, "x"},
		{"missing alt", `{"intent":"log_meal","confidence":"high","also_ask":false,"args":{}}`, "x"},
		{"missing also_ask", `{"intent":"log_meal","confidence":"high","alt":"","args":{}}`, "x"},
		{"missing args", `{"intent":"log_meal","confidence":"high","alt":"","also_ask":false}`, "x"},
		{"args null", `{"intent":"log_meal","confidence":"high","alt":"","also_ask":false,"args":null}`, "x"},
		{"args not object", `{"intent":"log_meal","confidence":"high","alt":"","also_ask":false,"args":[]}`, "x"},
		{"extra top-level key", `{"intent":"log_meal","confidence":"high","alt":"","also_ask":false,"args":{},"note":"hi"}`, "x"},
		{"trailing second object", aiT1Raw(LogMeal, "", "high", false, `{}`) + ` {"x":1}`, "x"},
		{"unregistered intent", aiT1Raw("delete_all", "", "high", false, `{}`), "x"},
		{"delete_data is not an intent", aiT1Raw("delete_data", "", "high", false, `{}`), "x"},
		{"unregistered alt", aiT1Raw(LogMeal, "delete_all", "low", false, `{}`), "x"},
		{"alt equals intent", aiT1Raw(LogMeal, LogMeal, "low", false, `{}`), "x"},
		{"confidence medium", aiT1Raw(LogMeal, "", "medium", false, `{}`), "x"},
		{"confidence uppercase", aiT1Raw(LogMeal, "", "HIGH", false, `{}`), "x"},
		{"also_ask is a string", `{"intent":"log_meal","confidence":"high","alt":"","also_ask":"true","args":{}}`, "x"},
		{"also_ask on ask_question", aiT1Raw(AskQuestion, "", "high", true, `{}`), "x"},
		{"also_ask on weather_query", aiT1Raw(WeatherQuery, "", "high", true, `{"place":"日月潭"}`), "日月潭"},
		{"also_ask on update_profile", aiT1Raw(UpdateProfile, "", "high", true, `{"weight_kg":"65"}`), "65公斤"},
		{"extra args key on no-arg intent", aiT1Raw(AskQuestion, "", "high", false, `{"x":"y"}`), "x"},
		{"extra args key beside declared", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"日月潭","country":"TW"}`), "日月潭"},
		{"fourth key beside place/from/to", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"內湖","from":"2026-12-21","to":"2026-12-27","days":"7"}`), "內湖這週天氣"},
		{"required arg missing", aiT1Raw(WeatherQuery, "", "high", false, `{}`), "日月潭"},
		{"empty place and nothing else", aiT1Raw(WeatherQuery, "", "high", false, `{"place":""}`), "日月潭"},
		{"empty place and half a range", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"","from":"2026-12-22","to":""}`), "明天會下雨嗎"},
		{"empty key beside an undeclared one", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"日月潭","from":"","country":"TW"}`), "日月潭"},
		{"arg value is bool", aiT1Raw(WeatherQuery, "", "high", false, `{"place":true}`), "日月潭"},
		{"arg value is nested object", aiT1Raw(WeatherQuery, "", "high", false, `{"place":{"a":"日月潭"}}`), "日月潭"},
		{"place 51 runes", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"`+long51+`"}`), long51},
		{"place 1 rune", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"山"}`), "山"},
		{"place not in text", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"阿里山"}`), "日月潭天氣"},
		{"place with control char", aiT1Raw(WeatherQuery, "", "high", false, `{"place":"日月\u0000潭"}`), "日月\x00潭"},
		{"food not in text", aiT1Raw(AddToMeal, "", "high", false, `{"food":"珍珠奶茶"}`), "再加一杯珍奶"},
		{"food empty", aiT1Raw(AddToMeal, "", "high", false, `{"food":""}`), "再加一杯珍奶"},
		{"food 51 runes", aiT1Raw(AddToMeal, "", "high", false, `{"food":"`+long51+`"}`), long51},
		{"report outside enum", aiT1Raw(ShowReport, "", "high", false, `{"report":"all_data"}`), "x"},
		{"portion outside enum", aiT1Raw(AdjustPortion, "", "high", false, `{"portion":"triple"}`), "x"},
		{"update_profile only empty args", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"","age":""}`), "體重 70"},
		{"update_profile no args", aiT1Raw(UpdateProfile, "", "high", false, `{}`), "體重 70"},
		{"update_profile number not in text", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"65"}`), "我最近瘦了"},
		{"update_profile number only a substring of a longer number", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"65"}`), "身高165"},
		{"update_profile number in decimal tail", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"5"}`), "體重65.5"},
		{"update_profile weight below range", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"20"}`), "我20公斤"},
		{"update_profile weight above range", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"301"}`), "我301公斤"},
		{"update_profile height below range", aiT1Raw(UpdateProfile, "", "high", false, `{"height_cm":"99"}`), "身高99"},
		{"update_profile age above range", aiT1Raw(UpdateProfile, "", "high", false, `{"age":"101"}`), "101歲"},
		{"update_profile age zero", aiT1Raw(UpdateProfile, "", "high", false, `{"age":"0"}`), "0歲"},
		{"update_profile age decimal", aiT1Raw(UpdateProfile, "", "high", false, `{"age":"30.5"}`), "30.5歲"},
		{"update_profile number is not arabic", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"六十五"}`), "我六十五公斤"},
		{"update_profile sex outside enum", aiT1Raw(UpdateProfile, "", "high", false, `{"sex":"other"}`), "x"},
		{"update_profile one bad of two", aiT1Raw(UpdateProfile, "", "high", false, `{"weight_kg":"65","age":"31"}`), "我65公斤 30歲"},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if got, ok := Parse(tc.raw, tc.text); ok {
				t.Fatalf("Parse(%q, %q) = %+v ok=true, want ok=false", tc.raw, tc.text, got)
			}
		})
	}
}

// [F1204-02] TestAiT1RegistryShape 註冊表本身的結構：名稱唯一、Describe 單行非空、必要欄位齊全、Specs() 回傳複本.
func TestAiT1RegistryShape(t *testing.T) {
	specs := Specs()
	if len(specs) == 0 {
		t.Fatal("Specs() is empty")
	}
	seen := map[string]bool{}
	for _, s := range specs {
		if s.Name == "" || seen[s.Name] {
			t.Errorf("spec name %q empty or duplicated", s.Name)
		}
		seen[s.Name] = true
		if s.Describe == "" || strings.ContainsAny(s.Describe, "\r\n") {
			t.Errorf("spec %s Describe must be a non-empty single line, got %q", s.Name, s.Describe)
		}
		for _, a := range s.Args {
			if a.Name == "" || a.Validate == nil {
				t.Errorf("spec %s has an arg without name or validator: %+v", s.Name, a.Name)
			}
		}
		if s.AllowAlsoAsk && s.Class != ClassWrite {
			t.Errorf("spec %s allows also_ask but is not a write intent", s.Name)
		}
	}
	for _, want := range []string{AskQuestion, Chitchat, None, LogMeal, LogWorkout, UpdateProfile, EditRecord, QuakeOff} {
		if !seen[want] {
			t.Errorf("registry misses %q", want)
		}
	}
	// 破壞性操作不進註冊表.
	for _, banned := range []string{"delete_data", "delete_meal", "delete_workout"} {
		if seen[banned] {
			t.Errorf("registry must not contain destructive intent %q", banned)
		}
	}

	specs[0].Name = "mutated"
	specs[0].Args = append(specs[0].Args, ArgSpec{Name: "mutated"})
	if again := Specs(); again[0].Name == "mutated" || len(again[0].Args) != len(Specs()[0].Args) {
		t.Fatal("Specs() must return a copy; caller mutation leaked into the registry")
	}
}

// [F1204-02] TestAiT1BuildPromptFromRegistry prompt 由註冊表產生：含每個意圖名與 Describe、每個 args 鍵、輸出格式，且穩定.
func TestAiT1BuildPromptFromRegistry(t *testing.T) {
	p := BuildPrompt()
	if p == "" {
		t.Fatal("BuildPrompt() is empty")
	}
	for _, s := range Specs() {
		if !strings.Contains(p, s.Name) {
			t.Errorf("prompt misses intent name %q", s.Name)
		}
		if !strings.Contains(p, s.Describe) {
			t.Errorf("prompt misses Describe of %s", s.Name)
		}
		for _, a := range s.Args {
			if !strings.Contains(p, a.Name) {
				t.Errorf("prompt misses arg %q of %s", a.Name, s.Name)
			}
		}
		for _, e := range s.Examples {
			if !strings.Contains(p, e) {
				t.Errorf("prompt misses example %q of %s", e, s.Name)
			}
		}
	}
	for _, field := range []string{`"intent"`, `"confidence"`, `"alt"`, `"also_ask"`, `"args"`, "high", "low", intentPromptMarker} {
		if !strings.Contains(p, field) {
			t.Errorf("prompt misses output-format token %s", field)
		}
	}
	if BuildPrompt() != p {
		t.Error("BuildPrompt() is not deterministic")
	}
}

// TestPromptT5WriteGuards [F1209-01][F1209-02][F1209-03][F1209-05][F1209-06][F1209-07][F1209-19] 規則 5–7 在 prompt 裡（GTD:2be6d39c）.
func TestPromptT5WriteGuards(t *testing.T) {
	p := BuildPrompt()
	for _, want := range []string{
		"瘦到、胖到、掉到、變成",                                                 // F1209-01
		"這陣子胖到 80 了",                                                  // F1209-01 範例
		"只講自己目前的數值或性別",                                                // F1209-05
		"就是 update_profile，照常填 high",                                  // F1209-05
		"單獨一個「男」「女」不算",                                                // F1209-05 W26「男」規格 0 寫入
		"背包、啞鈴、食物的重量不算身體數值",                                           // F1209-07 W37 背包句
		"有已經做了的運動（跑步、走路、游泳、騎車、重訓都算",                                   // F1209-19 W49 打算要做的不算
		"intent 填 log_workout、confidence 填 high，也不要降成 low",            // F1209-07
		"只有吃喝的東西 → intent 填 log_meal、confidence 填 high",               // F1209-06
		"三種都有 → intent 填 log_meal、confidence 填 low、alt 填 log_workout", // F1209-07 W52
		"不是 edit_record，填 none",                                       // F1209-03
		"例如一次刪光全部紀錄",                                                  // F1209-03 none 說明
	} {
		if !strings.Contains(p, want) {
			t.Errorf("BuildPrompt lacks %q", want)
		}
	}
	if strings.Contains(p, "有運動（跑步") { // F1209-19 第 3 版的運動子句不得回流
		t.Error("BuildPrompt still has the version 3 workout clause without 已經做了的")
	}
	if strings.Contains(p, "confidence 填 low、alt 填 update_profile") { // F1209-07 第 2 版的低信心句不得回流
		t.Error("BuildPrompt still asks for confidence low with alt update_profile")
	}
}

// TestPromptT5RowsNotLeaked [F1209-04] T5 驗收語料的原句不得原樣進 prompt：放進去，T5 量到的是背題不是分類能力.
func TestPromptT5RowsNotLeaked(t *testing.T) {
	p := BuildPrompt()
	ids := map[string]bool{"W39": true, "W44": true, "W51": true, "D11": true, // F1209-04
		"W14": true, "W17": true, "W19": true, "W20": true, "W25": true, "W30": true, "M12": true, // F1209-05 / F1209-06 範例鄰近的列
		"W37": true, "W52": true, "C36": true, "C56": true, // F1209-07 範例鄰近的列
		"W49": true} // F1209-19 範例鄰近的列
	seen := 0
	for _, r := range loadCorpusRows(t) {
		if !ids[r["id"]] {
			continue
		}
		seen++
		if strings.Contains(p, r["text"]) {
			t.Errorf("corpus row %s text %q appears verbatim in BuildPrompt", r["id"], r["text"])
		}
	}
	if seen != len(ids) {
		t.Fatalf("found %d of %d corpus rows; ids changed?", seen, len(ids))
	}
}

// [F1226-10] TestPromptPurchaseRule 記運動的說明分得出「只是買到器材」與「真的做了」，且驗收句不原樣進 prompt.
func TestPromptPurchaseRule(t *testing.T) {
	d := describeOf(t, LogWorkout)
	for _, want := range []string{"器材名稱不算動作", "同一句有說做了什麼動作", "沒有買東西的詞"} {
		if !strings.Contains(d, want) {
			t.Errorf("log_workout Describe lacks %q", want)
		}
	}
	corpus := map[string]string{}
	for _, r := range loadCorpusRows(t) {
		corpus[r["id"]] = r["text"]
	}
	sentences := []string{
		"剛買了啞鈴 做了 3組10下彎舉", "我買了跑步機 跑了30分鐘", "剛買到啞鈴 做了10下彎舉", "入手新槓 臥推 60公斤 5組", "入手20公斤啞鈴 10下",
	}
	for _, id := range []string{"W53", "W54", "W42", "W58"} {
		if corpus[id] == "" {
			t.Fatalf("corpus lacks %s", id)
		}
		sentences = append(sentences, corpus[id])
	}
	p := BuildPrompt()
	for _, s := range sentences {
		if strings.Contains(p, s) {
			t.Errorf("sentence %q appears verbatim in BuildPrompt", s)
		}
	}
}

// [F1208-64] TestNumberSpans 守住數字記號切法：小數整段一個記號（65.5.3 → 65.5 與 3）、句尾「.」不吞、整數自成一個記號.
func TestNumberSpans(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"dotted_tail", "朋友體重65.5.3", []string{"65.5", "3"}},
		{"empty", "", []string{}},
		{"trailing_dot", "朋友體重80.", []string{"80"}},
		{"plain_integer", "165", []string{"165"}},
		{"two_numbers", "朋友身高165，我65公斤", []string{"165", "65"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := []string{}
			for _, sp := range NumberSpans(tt.text) {
				got = append(got, tt.text[sp[0]:sp[1]])
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("NumberSpans(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// [F1221-04] TestValidDate 日期值必須是 YYYY-MM-DD 且是真實存在的日期.
func TestValidDate(t *testing.T) {
	tests := []struct {
		val  string
		want bool
	}{
		{"2026-12-21", true},
		{"2028-02-29", true},
		{"2026-02-30", false},
		{"2026-1-5", false},
		{"20261221", false},
		{"2026-12-21 ", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.val, func(t *testing.T) {
			if got := validDate(tt.val, ""); got != tt.want {
				t.Errorf("validDate(%q) = %v, want %v", tt.val, got, tt.want)
			}
		})
	}
}

// describeOf 取註冊表內某意圖的說明.
func describeOf(t *testing.T, name string) string {
	t.Helper()
	spec, ok := lookup(name)
	if !ok {
		t.Fatalf("intent %q is not registered", name)
	}
	return spec.Describe
}

// [F1223-13] TestQuakeDescribeTeachesRange quake_query 的說明教模型用 from、to 表示時間，並分得出知識問題與開關通知.
func TestQuakeDescribeTeachesRange(t *testing.T) {
	d := describeOf(t, QuakeQuery)
	for _, want := range []string{"args.from", "args.to", "一小時前", "ask_question", "quake_on"} {
		if !strings.Contains(d, want) {
			t.Errorf("quake_query Describe lacks %q: %q", want, d)
		}
	}
}

// [F1223-13] TestNewDescribesHaveNoCorpusSentence 本次動到的兩個說明不得含語料原句（4 字以上），否則真模型量到的是背題.
func TestNewDescribesHaveNoCorpusSentence(t *testing.T) {
	rows := loadCorpusRows(t)
	for _, name := range []string{QuakeQuery, LogWorkout} {
		d := describeOf(t, name)
		for _, r := range rows {
			if utf8.RuneCountInString(r["text"]) >= 4 && strings.Contains(d, r["text"]) {
				t.Errorf("%s Describe contains corpus row %s text %q", name, r["id"], r["text"])
			}
		}
	}
}

// [F1223-13] TestDescribesPinned 兩個說明的整句字面副本：改一個字就要回來看真模型結果.
func TestDescribesPinned(t *testing.T) {
	tests := []struct{ name, want string }{
		{
			QuakeQuery,
			"想知道地震或海嘯實際發生的情況（有沒有發生、最近有沒有、規模、震央）；" +
				"只說一句有地震、地震了、剛剛在搖，沒有問號也算，是想確認剛剛有沒有發生，不是閒聊，也不是無法判斷；args.from、args.to 填想查的台灣時間（YYYY-MM-DD HH:MM，兩個一起給），照日期對照與現在時刻抄，不要自己推算：「剛剛」「剛才」，以及只說一句有地震、地震了這種沒寫時間的短句，都填一小時前到現在；指某一天就是那天 00:00 到 23:59；問「最近」或其他沒提時間的問句才不填；句中地名不用填。問地震知識、防災、地震對交通的影響是 ask_question；要開關通知是 quake_on 或 quake_off",
		},
		{
			LogWorkout,
			"使用者說自己已經做了運動（含重訓），或要記運動；問句、打算要做（還沒做）、日期還沒到的（明天、後天、下週的運動，就算寫了重量、次數或時間）都不是；同一句也說了已經做完的（例如「今天…，明天再…」），照記（同時在問就把 also_ask 填 true）；整句只是在問的不算" +
				"；叫你記、或講出動作加重量或次數，而沒有問句、打算、未來時間的，也是要記運動" +
				"；例外：句子裡寫了買東西的詞（買了、買到、入手之類），而且沒有動作名稱、沒有做幾組、也沒有運動多久（只寫了幾下不算有做），公斤、幾下只是在講那件器材，就是 chitchat、confidence 填 high，不是記運動" +
				"（在這種句子裡，啞鈴、槓鈴、跑步機這類器材名稱不算動作；「一組啞鈴」的一組是一套器材，不算組數）；句子裡沒有買東西的詞，器材加重量、次數或組數就是記運動；有買東西的詞、同一句有說做了什麼動作、跑了多久或做了幾組的，也照記運動",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := describeOf(t, tt.name); got != tt.want {
				t.Errorf("%s Describe = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}
