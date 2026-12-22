package weather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 本檔是一週天氣分析 AI 請求與驗證.
// internal/weather 不得 import internal/ai（import_guard_test.go），所以 AI 介面用自己的窄型別，由 webhook 端接 *ai.Router.

// WeekCompleter 是 AI 的窄介面.
type WeekCompleter interface {
	// CompleteJSON 送一次要求 JSON 的生成；模型回答先過 accept，不合格由實作換下一個模型；ok=false = AI 不可用 / 全部不合格 / 額度用完.
	CompleteJSON(ctx context.Context, system, prompt string, accept func(text string) bool) (text string, ok bool)
}

// PlaceAnalysis 單一地點的 AI 分析（欄位固定，多 / 少鍵都不合格）.
type PlaceAnalysis struct {
	ID           string   `json:"id"`
	RainDays     []string `json:"rain_days"`
	RainText     string   `json:"rain_text"`
	BestDay      string   `json:"best_day"`
	BestText     string   `json:"best_text"`
	ClothingText string   `json:"clothing_text"`
	OutdoorText  string   `json:"outdoor_text"`
}

// WeekAnalysis 是 AI 回答的整份 JSON.
type WeekAnalysis struct {
	Places []PlaceAnalysis `json:"places"`
}

// WeekAnalysisInput 是程式交給 AI 的一個地點.
type WeekAnalysisInput struct {
	// ID 程式給 AI 的地點 id；Days 是交給 AI 的該地點逐日資料（要求且有資料的天）.
	ID   string
	Days []DayForecast
}

const weekTextMaxRunes = 60

var (
	weekTopKeys   = []string{"places"}
	weekPlaceKeys = []string{"id", "rain_days", "rain_text", "best_day", "best_text", "clothing_text", "outdoor_text"}

	reDateMonthDay = regexp.MustCompile(`(\d{1,2})月(\d{1,2})日`)
	reDateSlash    = regexp.MustCompile(`(\d{1,2})/(\d{1,2})`)
	reDateDay      = regexp.MustCompile(`(\d{1,2})[號日]`)
	reWeekdayWord  = regexp.MustCompile(`(?:週|星期|禮拜)([一二三四五六日天])`)
	reNumber       = regexp.MustCompile(`\d+(?:\.\d+)?`)
)

// ValidateWeekAnalysis [F1221-08] 驗證 AI 回答（C1 鍵與型別、C2 日期集合、C3 文字形式、C4 數字、C5 日期與星期、C6 最適合出門不比雨天更雨，
// 另加相對日詞）. 回 nil = 合格；error 只說哪一條不過，不含 AI 原文.
func ValidateWeekAnalysis(raw string, want []WeekAnalysisInput) error {
	places, err := decodeWeekPlaces(raw)
	if err != nil {
		return err
	}
	if len(places) != len(want) {
		return fmt.Errorf("C1: got %d places, want %d", len(places), len(want))
	}
	byID := make(map[string]*WeekAnalysisInput, len(want))
	for i := range want {
		byID[want[i].ID] = &want[i]
	}
	seen := make(map[string]bool, len(places))
	for i := range places {
		in, ok := byID[places[i].ID]
		if !ok {
			return fmt.Errorf("C1: place %d has an unknown id", i)
		}
		if seen[places[i].ID] {
			return fmt.Errorf("C1: place %d repeats an id", i)
		}
		seen[places[i].ID] = true
		if err := validateWeekPlace(&places[i], in); err != nil {
			return fmt.Errorf("place %d: %w", i, err)
		}
	}
	return nil
}

// hasExactKeys 鍵集合恰好等於 want（不多不少），且每個值都不是 null.
func hasExactKeys(m map[string]json.RawMessage, want []string) bool {
	if len(m) != len(want) {
		return false
	}
	for _, k := range want {
		v, ok := m[k]
		if !ok || strings.TrimSpace(string(v)) == "null" {
			return false
		}
	}
	return true
}

func decodeWeekPlaces(raw string) ([]PlaceAnalysis, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		return nil, errors.New("C1: not a JSON object")
	}
	if !hasExactKeys(top, weekTopKeys) {
		return nil, errors.New("C1: top-level keys do not match")
	}
	var rawPlaces []json.RawMessage
	if err := json.Unmarshal(top["places"], &rawPlaces); err != nil {
		return nil, errors.New("C1: places is not an array")
	}
	places := make([]PlaceAnalysis, 0, len(rawPlaces))
	for i, rp := range rawPlaces {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(rp, &keys); err != nil || !hasExactKeys(keys, weekPlaceKeys) {
			return nil, fmt.Errorf("C1: place %d keys do not match", i)
		}
		var p PlaceAnalysis
		if err := json.Unmarshal(rp, &p); err != nil {
			return nil, fmt.Errorf("C1: place %d has a wrongly typed field", i)
		}
		places = append(places, p)
	}
	return places, nil
}

// weekDayInfo 一個地點的要求日期集合與允許數字集合.
type weekDayInfo struct {
	dates    map[string]*DayForecast
	monthDay map[[2]int]bool
	dayOfMon map[int]bool
	weekdays map[string]bool
	numbers  map[string]bool
}

func newWeekDayInfo(days []DayForecast) *weekDayInfo {
	info := &weekDayInfo{
		dates: map[string]*DayForecast{}, monthDay: map[[2]int]bool{}, dayOfMon: map[int]bool{},
		weekdays: map[string]bool{}, numbers: map[string]bool{},
	}
	for i := range days {
		d := &days[i]
		info.dates[d.Date] = d
		info.weekdays[d.Weekday] = true
		if t, err := time.Parse(weekDateLayout, d.Date); err == nil {
			info.monthDay[[2]int{int(t.Month()), t.Day()}] = true
			info.dayOfMon[t.Day()] = true
		}
		for _, p := range []*float64{d.MinTemp, d.MaxTemp, d.PoP, d.UVI, d.WindSpeed, d.ATMin, d.ATMax} {
			if p != nil {
				info.numbers[fmtNum(math.Abs(*p))] = true
			}
		}
	}
	return info
}

func validateWeekPlace(p *PlaceAnalysis, in *WeekAnalysisInput) error {
	info := newWeekDayInfo(in.Days)
	if err := checkWeekDates(p, info); err != nil {
		return err
	}
	texts := []struct{ label, text string }{
		{"rain_text", p.RainText}, {"best_text", p.BestText}, {"clothing_text", p.ClothingText}, {"outdoor_text", p.OutdoorText},
	}
	for _, t := range texts {
		if err := checkWeekText(t.label, t.text); err != nil {
			return err
		}
		if err := checkWeekFacts(t.label, t.text, info); err != nil {
			return err
		}
	}
	return checkWeekBestDay(p, info)
}

// checkWeekDates C2：rain_days 每個都在要求的日期內且不重複；best_day 空或在日期內且不在 rain_days.
func checkWeekDates(p *PlaceAnalysis, info *weekDayInfo) error {
	rain := make(map[string]bool, len(p.RainDays))
	for _, d := range p.RainDays {
		if info.dates[d] == nil {
			return errors.New("C2: rain_days has a date outside the requested days")
		}
		if rain[d] {
			return errors.New("C2: rain_days repeats a date")
		}
		rain[d] = true
	}
	if p.BestDay == "" {
		return nil
	}
	if info.dates[p.BestDay] == nil {
		return errors.New("C2: best_day is outside the requested days")
	}
	if rain[p.BestDay] {
		return errors.New("C2: best_day is also in rain_days")
	}
	return nil
}

// checkWeekBestDay C6：best_day 的降雨機率不得高於任一 rain_days 日（任一邊沒有值就略過那一對）.
func checkWeekBestDay(p *PlaceAnalysis, info *weekDayInfo) error {
	if p.BestDay == "" {
		return nil
	}
	best := info.dates[p.BestDay]
	for _, d := range p.RainDays {
		rain := info.dates[d]
		if best.PoP == nil || rain.PoP == nil {
			continue
		}
		if *best.PoP > *rain.PoP {
			return errors.New("C6: best_day is rainier than a rain day")
		}
	}
	return nil
}

// checkWeekText C3 與相對日詞：去頭尾空白後非空、不超過 60 字、無換行 / 反引號 / http、不寫今天明天等相對日.
func checkWeekText(label, text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return fmt.Errorf("C3: %s is empty", label)
	}
	if utf8.RuneCountInString(trimmed) > weekTextMaxRunes {
		return fmt.Errorf("C3: %s is longer than %d characters", label, weekTextMaxRunes)
	}
	if strings.ContainsAny(text, "\n\r`") {
		return fmt.Errorf("C3: %s has a line break or backtick", label)
	}
	if strings.Contains(strings.ToLower(text), "http") {
		return fmt.Errorf("C3: %s has a link", label)
	}
	if hasRelativeDay(text) {
		return fmt.Errorf("L9: %s uses a relative day word", label)
	}
	return nil
}

// relativeDayWords 相對日的字詞；不收「前天」（「目前天氣」會被誤擋）.
var relativeDayWords = []string{
	"今天", "明天", "昨天", "今日", "明日", "大後天", "今晚", "明晚", "昨晚", "今早", "明早", "今夜", "明夜", "今明", "明後",
}

// hasRelativeDay 文字含 relativeDayWords 任一，或「後天」後面不是「氣」（之後天氣、雨後天氣不算）.
func hasRelativeDay(text string) bool {
	for _, w := range relativeDayWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	const word = "後天"
	for rest := text; ; {
		i := strings.Index(rest, word)
		if i < 0 {
			return false
		}
		rest = rest[i+len(word):]
		if next, _ := utf8.DecodeRuneInString(rest); next != '氣' {
			return true
		}
	}
}

// toHalfWidth 全形數字與斜線轉半形，避免用全形躲過數字與日期比對.
func toHalfWidth(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '０' && r <= '９':
			return r - '０' + '0'
		case r == '／':
			return '/'
		}
		return r
	}, s)
}

// checkWeekFacts C5 日期寫法與星期都要對得上要求日期；C4 拿掉日期寫法後剩下的數字都要出自交給 AI 的資料.
func checkWeekFacts(label, text string, info *weekDayInfo) error {
	t := toHalfWidth(text)
	if err := checkWeekdayWords(label, t, info); err != nil {
		return err
	}
	rest, err := stripWeekDates(label, t, info)
	if err != nil {
		return err
	}
	for _, n := range reNumber.FindAllString(rest, -1) {
		if !info.numbers[n] {
			return fmt.Errorf("C4: %s has a number that is not in the data", label)
		}
	}
	return nil
}

// checkWeekdayWords 「週X / 星期X / 禮拜X」都要是要求日期的星期；「一週天氣」「整週天天有雨」的「週天」不是星期日.
func checkWeekdayWords(label, t string, info *weekDayInfo) error {
	for _, loc := range reWeekdayWord.FindAllStringSubmatchIndex(t, -1) {
		ch := t[loc[2]:loc[3]]
		if ch == "天" {
			if next, _ := utf8.DecodeRuneInString(t[loc[1]:]); next == '氣' || next == '天' {
				continue
			}
			ch = "日"
		}
		if !info.weekdays[ch] {
			return fmt.Errorf("C5: %s names a weekday outside the requested days", label)
		}
	}
	return nil
}

// stripWeekDates 先處理「M月D日」，再「M/D」，最後單獨的「D號」「D日」；每個都要是要求日期之一，並從文字拿掉.
func stripWeekDates(label, t string, info *weekDayInfo) (string, error) {
	steps := []struct {
		re *regexp.Regexp
		ok func(sub []string) bool
	}{
		{reDateMonthDay, func(s []string) bool { return info.hasMonthDay(s[1], s[2]) }},
		{reDateSlash, func(s []string) bool { return info.hasMonthDay(s[1], s[2]) }},
		{reDateDay, func(s []string) bool { return info.hasDayOfMonth(s[1]) }},
	}
	for _, st := range steps {
		var last int
		var sb strings.Builder
		for _, loc := range st.re.FindAllStringSubmatchIndex(t, -1) {
			sub := make([]string, 0, len(loc)/2)
			for i := 0; i < len(loc); i += 2 {
				sub = append(sub, t[loc[i]:loc[i+1]])
			}
			if !st.ok(sub) {
				return "", fmt.Errorf("C5: %s has a date outside the requested days", label)
			}
			sb.WriteString(t[last:loc[0]])
			sb.WriteByte(' ')
			last = loc[1]
		}
		sb.WriteString(t[last:])
		t = sb.String()
	}
	return t, nil
}

func (w *weekDayInfo) hasMonthDay(m, d string) bool {
	mi, err1 := strconv.Atoi(m)
	di, err2 := strconv.Atoi(d)
	return err1 == nil && err2 == nil && w.monthDay[[2]int{mi, di}]
}

func (w *weekDayInfo) hasDayOfMonth(d string) bool {
	di, err := strconv.Atoi(d)
	return err == nil && w.dayOfMon[di]
}

// weekSystemPrompt 要求 AI 輸出的 JSON 形狀與寫法；程式端另用 ValidateWeekAnalysis 強制，不靠提示詞.
const weekSystemPrompt = `你是天氣助理。根據使用者提供的逐日預報資料，替每個地點寫簡短的天氣分析。
只輸出一個 JSON 物件，不要任何其他文字，形狀恰好如下（鍵不可多、不可少）：
{"places":[{"id":"p1","rain_days":["YYYY-MM-DD"],"rain_text":"","best_day":"YYYY-MM-DD 或空字串",
"best_text":"","clothing_text":"","outdoor_text":""}]}
規則：
- places 的 id 必須與資料裡的地點 id 一一對應，每個 id 出現一次。
- rain_days 列出會下雨的日期（只能用資料裡的日期，不重複）；best_day 是最適合出門的日期，不能出現在 rain_days 裡，沒有適合的就給空字串。
- rain_text 講下雨、best_text 講最適合出門、clothing_text 講穿著、outdoor_text 講戶外運動（紫外線與風）。
- 每段文字只寫一句，不超過 60 字，不換行，不放網址與反引號。
- 數字只能使用資料裡出現的數字，不要自己計算或編造。
- 日子一律寫星期（例如週三），不要寫今天、明天、後天等相對說法，也不要寫日期數字。`

// weekPrompt 組出送給 AI 的使用者端文字：今天日期與星期、使用者原句（當成 JSON 字串資料，無法跳出引號）、每個地點 id 與逐日資料.
func weekPrompt(req *WeekRequest, today string, inputs []WeekAnalysisInput) string {
	quoted, err := json.Marshal(req.UserText)
	if err != nil {
		quoted = []byte(`""`)
	}
	var sb strings.Builder
	sb.WriteString("今天：" + today + "（星期" + weekdayOf(today) + "）\n")
	sb.WriteString("使用者原句（JSON 字串）：" + string(quoted) + "\n")
	for i := range inputs {
		sb.WriteString("地點 " + inputs[i].ID + "：\n")
		for j := range inputs[i].Days {
			sb.WriteString(weekPromptDay(&inputs[i].Days[j]) + "\n")
		}
	}
	return sb.String()
}

func weekdayOf(date string) string {
	t, err := time.Parse(weekDateLayout, date)
	if err != nil {
		return ""
	}
	return weekdayChars[t.Weekday()]
}

// weekPromptDay 一天的資料行；只放有值的欄位.
func weekPromptDay(d *DayForecast) string {
	parts := []string{d.Date + "（星期" + d.Weekday + "）"}
	if d.Wx != "" {
		parts = append(parts, "天氣:"+d.Wx)
	}
	for _, f := range []struct {
		label string
		v     *float64
	}{
		{"最低溫", d.MinTemp},
		{"最高溫", d.MaxTemp},
		{"降雨機率", d.PoP},
		{"紫外線", d.UVI},
		{"風速", d.WindSpeed},
		{"體感最低", d.ATMin},
		{"體感最高", d.ATMax},
	} {
		if f.v != nil {
			parts = append(parts, f.label+":"+fmtNum(*f.v))
		}
	}
	return strings.Join(parts, " ")
}

// analyzeWeek [F1221-10] 只在至少一個地點有印出的天時呼叫 AI 一次；回傳 block 索引 → 分析；AI 不可用或輸出不合格回 nil（程式摘要）.
func analyzeWeek(ctx context.Context, ai WeekCompleter, req *WeekRequest, today string, blocks []weekBlock) map[int]*PlaceAnalysis {
	var inputs []WeekAnalysisInput
	var idx []int
	for i := range blocks {
		if len(blocks[i].days) == 0 {
			continue
		}
		inputs = append(inputs, WeekAnalysisInput{ID: "p" + strconv.Itoa(len(inputs)+1), Days: blocks[i].days})
		idx = append(idx, i)
	}
	if ai == nil || len(inputs) == 0 {
		return nil
	}
	accept := func(t string) bool {
		err := ValidateWeekAnalysis(t, inputs)
		if err != nil {
			slog.WarnContext(ctx, "week analysis rejected", "error", err) // error 只有規則代號與欄位名，不含 AI 原文
		}
		return err == nil
	}
	text, ok := ai.CompleteJSON(ctx, weekSystemPrompt, weekPrompt(req, today, inputs), accept)
	if !ok || !accept(text) {
		return nil
	}
	var wa WeekAnalysis
	if err := json.Unmarshal([]byte(text), &wa); err != nil {
		return nil
	}
	out := make(map[int]*PlaceAnalysis, len(inputs))
	for k := range inputs {
		for j := range wa.Places {
			if wa.Places[j].ID == inputs[k].ID {
				out[idx[k]] = &wa.Places[j]
			}
		}
	}
	return out
}
