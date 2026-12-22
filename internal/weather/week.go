package weather

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// 本檔是一週天氣的逐日彙整與回覆組裝.
// 一週資料只讀 WeatherForecast.Week，不讀 Elements / NextDays，也不呼叫氣象署.

// weekTaipei 台灣時區（日期鍵與「今天」都用它）；載入失敗時用固定 +8.
var weekTaipei = loadWeekTaipei()

func loadWeekTaipei() *time.Location {
	if loc, err := time.LoadLocation("Asia/Taipei"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*60*60)
}

const weekDateLayout = "2006-01-02"

// DayForecast 單一台灣日期的彙整預報.
type DayForecast struct {
	// Date 台灣日期 YYYY-MM-DD；Weekday 單字「一」…「日」.
	Date, Weekday string
	// Wx 天氣現象；空字串 = 沒有資料.
	Wx string
	// 以下數值欄位 nil = 沒有資料（不是 0）：最低 / 最高溫、降雨機率最大值、紫外線最大值、風速最大值、體感溫度最低 / 最高.
	MinTemp, MaxTemp, PoP, UVI, WindSpeed, ATMin, ATMax *float64
}

// weekSeg 一筆已解析、尚未結束的一週時段.
type weekSeg struct {
	date       string
	weekday    time.Weekday
	start, end time.Time
	name       string
	value      string
}

// weekNumeric 數值元素對應的彙整動作（最小 / 最大）.
var weekNumeric = map[string]func(d *DayForecast, v float64){
	"MinT":   func(d *DayForecast, v float64) { lowerInto(&d.MinTemp, v) },
	"MaxT":   func(d *DayForecast, v float64) { raiseInto(&d.MaxTemp, v) },
	"PoP12h": func(d *DayForecast, v float64) { raiseInto(&d.PoP, v) },
	"UVI":    func(d *DayForecast, v float64) { raiseInto(&d.UVI, v) },
	"WS":     func(d *DayForecast, v float64) { raiseInto(&d.WindSpeed, v) },
	"AT": func(d *DayForecast, v float64) {
		lowerInto(&d.ATMin, v)
		raiseInto(&d.ATMax, v)
	},
}

func lowerInto(p **float64, v float64) {
	if *p == nil || v < **p {
		x := v
		*p = &x
	}
}

func raiseInto(p **float64, v float64) {
	if *p == nil || v > **p {
		x := v
		*p = &x
	}
}

// weekDayAcc 一天的彙整中間狀態；Wx 要「涵蓋當日 12:00 的段，沒有取當日第一段」，所以兩種都記.
type weekDayAcc struct {
	day          DayForecast
	wxNoon       string
	wxFirst      string
	wxFirstStart time.Time
}

func (a *weekDayAcc) add(s *weekSeg) {
	if s.name == "Wx" {
		a.addWx(s)
		return
	}
	apply, ok := weekNumeric[s.name]
	if !ok {
		return
	}
	v, ok := parseWeekNumber(s.value)
	if !ok {
		return
	}
	apply(&a.day, v)
}

func (a *weekDayAcc) addWx(s *weekSeg) {
	wx := strings.TrimSpace(s.value)
	if wx == "" {
		return
	}
	if a.wxFirst == "" || s.start.Before(a.wxFirstStart) {
		a.wxFirst, a.wxFirstStart = wx, s.start
	}
	d := s.start.In(weekTaipei)
	noon := time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, weekTaipei)
	if !s.start.After(noon) && s.end.After(noon) {
		a.wxNoon = wx
	}
}

func (a *weekDayAcc) result() DayForecast {
	d := a.day
	d.Wx = a.wxNoon
	if d.Wx == "" {
		d.Wx = a.wxFirst
	}
	return d
}

func parseWeekNumber(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// parseWeekSeg 解析一筆 Week 元素；時間字串壞掉或時段已結束（EndTime <= now）回 false.
func parseWeekSeg(e *weatherstore.ForecastElement, now time.Time) (weekSeg, bool) {
	start, err := time.Parse(time.RFC3339, e.StartTime)
	if err != nil {
		return weekSeg{}, false
	}
	end, err := time.Parse(time.RFC3339, e.EndTime)
	if err != nil || !end.After(now) {
		return weekSeg{}, false
	}
	local := start.In(weekTaipei)
	return weekSeg{
		date: local.Format(weekDateLayout), weekday: local.Weekday(),
		start: start, end: end, name: e.ElementName, value: e.Value,
	}, true
}

var weekdayChars = [...]string{"日", "一", "二", "三", "四", "五", "六"}

// fmtNum 數字字串化的唯一寫法（每日行與 AI 文字的數字比對共用，否則比對會拒絕每日行上看得到的數字）.
func fmtNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// WeekDays [F1221-07] 把 Week 彙整成逐日預報：日期鍵 = StartTime 的台灣日期；EndTime <= now 的時段丟掉；
// 只回 [from, to]（YYYY-MM-DD）內有資料的天、日期遞增；f 為 nil 或 Week 為空回空切片.
func WeekDays(f *weatherstore.WeatherForecast, now time.Time, from, to string) []DayForecast {
	out := []DayForecast{}
	if f == nil || len(f.Week) == 0 {
		return out
	}
	accs := map[string]*weekDayAcc{}
	for i := range f.Week {
		seg, ok := parseWeekSeg(&f.Week[i], now)
		if !ok || seg.date < from || seg.date > to {
			continue
		}
		acc := accs[seg.date]
		if acc == nil {
			acc = &weekDayAcc{day: DayForecast{Date: seg.date, Weekday: weekdayChars[seg.weekday]}}
			accs[seg.date] = acc
		}
		acc.add(&seg)
	}
	dates := make([]string, 0, len(accs))
	for d := range accs {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	for _, d := range dates {
		out = append(out, accs[d].result())
	}
	return out
}

// WeekPlace 一個要回覆的地點.
type WeekPlace struct {
	// Label 地點顯示名稱（同 PlaceLabel）.
	Label string
	// Forecast 該地點的預報；nil 或 Week 為空 = 一週資料還在更新.
	Forecast *weatherstore.WeatherForecast
}

// WeekRequest 一週回覆的輸入.
type WeekRequest struct {
	Places []WeekPlace
	// Now 現在時刻；From / To 為 YYYY-MM-DD 台灣日期（已通過 intent.DateRange）；UserText 為使用者原句.
	Now      time.Time
	From, To string
	UserText string
}

const (
	weekGapUpdating = "一週的預報還在更新，晚點再問我一次"
	weekPastOnly    = "預報只有今天以後的資料"
	weekPlaceSep    = "\n---\n"
	weekLineLimit   = 4500 // LINE 單則上限 5000 UTF-16 code unit，留護欄.
	weekMaxMessages = 5
	weekMaxPlaces   = 5
	weekNoLastLimit = "9999-12-31"
)

// weekMonthDay 把 YYYY-MM-DD 轉成「M/D」（不補零）；解析失敗原樣回傳.
func weekMonthDay(date string) string {
	t, err := time.Parse(weekDateLayout, date)
	if err != nil {
		return date
	}
	return strconv.Itoa(int(t.Month())) + "/" + strconv.Itoa(t.Day())
}

// weekMDW 把 YYYY-MM-DD 轉成「M/D(X)」；解析失敗原樣回傳.
func weekMDW(date string) string {
	t, err := time.Parse(weekDateLayout, date)
	if err != nil {
		return date
	}
	return weekMonthDay(date) + "(" + weekdayChars[t.Weekday()] + ")"
}

// weekDayLine [F1221-09] 一天一行：M/D(X) <Wx> <Tmin>-<Tmax>°C 降雨<PoP>%；沒有值的段整段省略.
func weekDayLine(d *DayForecast) string {
	parts := []string{weekMDW(d.Date)}
	if d.Wx != "" {
		parts = append(parts, d.Wx)
	}
	if d.MinTemp != nil && d.MaxTemp != nil {
		if *d.MinTemp == *d.MaxTemp {
			parts = append(parts, fmtNum(*d.MinTemp)+"°C")
		} else {
			parts = append(parts, fmtNum(*d.MinTemp)+"-"+fmtNum(*d.MaxTemp)+"°C")
		}
	}
	if d.PoP != nil {
		parts = append(parts, "降雨"+fmtNum(*d.PoP)+"%")
	}
	return strings.Join(parts, " ")
}

// weekBlock 一個地點的整理結果：有印出的天（days）或缺口句（gap，沒有天可印時整段就是它）.
type weekBlock struct {
	label string
	days  []DayForecast
	gap   string
	// tail 資料只到範圍中途時，接在每日行之後的缺口句.
	tail string
}

// buildWeekBlock 依 [from, req.To] 整理一個地點；from 已夾到今天以後.
func buildWeekBlock(p *WeekPlace, req *WeekRequest, from string) weekBlock {
	b := weekBlock{label: p.Label}
	if p.Forecast == nil || len(p.Forecast.Week) == 0 {
		b.gap = weekGapUpdating
		return b
	}
	today := req.Now.In(weekTaipei).Format(weekDateLayout)
	all := WeekDays(p.Forecast, req.Now, today, weekNoLastLimit)
	if len(all) == 0 {
		b.gap = weekGapUpdating
		return b
	}
	last := all[len(all)-1].Date
	b.days = WeekDays(p.Forecast, req.Now, from, req.To)
	if len(b.days) == 0 {
		b.gap = weekEmptyRangeGap(all, from)
		return b
	}
	if req.To > last {
		next := "?"
		if t, err := time.Parse(weekDateLayout, last); err == nil {
			next = weekMonthDay(t.AddDate(0, 0, 1).Format(weekDateLayout))
		}
		b.tail = next + " 之後的預報還沒有，目前只到 " + weekMDW(last)
	}
	return b
}

// weekEmptyRangeGap [F1221-11] 要求範圍印不出任何一天：範圍在資料最後一天之後 → 預報只到；範圍在資料內（當天時段都結束）→ 預報從哪天開始.
func weekEmptyRangeGap(all []DayForecast, from string) string {
	last := all[len(all)-1].Date
	if from > last {
		return "預報只到 " + weekMDW(last)
	}
	for i := range all {
		if all[i].Date >= from {
			return "目前的預報從 " + weekMDW(all[i].Date) + "開始"
		}
	}
	return "預報只到 " + weekMDW(last)
}

// weekRangeTitle 範圍標題；日期取這段實際印出的第一 / 最後一天.
func weekRangeTitle(days []DayForecast) string {
	first, last := weekMDW(days[0].Date), weekMDW(days[len(days)-1].Date)
	if first == last {
		return first + "天氣:"
	}
	return first + "~" + last + "天氣:"
}

// text 這個地點的整段文字，每日行後面接至多四行建議（日子由程式寫，後面接 AI 的句子；a 為 nil = 沒有 AI 的句子）.
func (b *weekBlock) text(a *PlaceAnalysis) string {
	lines := make([]string, 0, len(b.days)+8)
	if b.label != "" {
		lines = append(lines, b.label)
	}
	lines = append(lines, weekRangeTitle(b.days))
	for i := range b.days {
		lines = append(lines, weekDayLine(&b.days[i]))
	}
	if b.tail != "" {
		lines = append(lines, b.tail)
	}
	if a == nil {
		a = &PlaceAnalysis{} // 沒有 AI 的句子時，程式寫的「下雨」「最適合出門」照樣印
	}
	for _, l := range [][2]string{
		{"下雨:", weekRainLead(b.days) + strings.TrimSpace(a.RainText)},
		{"最適合出門:", weekBestLead(b.days) + strings.TrimSpace(a.BestText)},
		{"穿著:", strings.TrimSpace(a.ClothingText)},
		{"戶外運動:", strings.TrimSpace(a.OutdoorText)},
	} {
		if l[1] != "" { // 程式和 AI 都沒有話可寫時，整行不印
			lines = append(lines, l[0]+l[1])
		}
	}
	return strings.Join(lines, "\n")
}

// weekOpening [F1221-12] From 早於今天時整則最上面的一句；From 就是昨天時只寫那一天. last 是實際印出的最後一天
// （資料可能只到範圍中途，不能寫 req.To）.
func weekOpening(req *WeekRequest, today, last string) string {
	if req.From >= today {
		return ""
	}
	to := weekMDW(last)
	t, err := time.Parse(weekDateLayout, today)
	if err != nil {
		return ""
	}
	yesterday := t.AddDate(0, 0, -1).Format(weekDateLayout)
	if req.From == yesterday {
		return weekMDW(req.From) + "已經過了，以下是今天到" + to
	}
	return weekMDW(req.From) + "到" + weekMDW(yesterday) + "已經過了，以下是今天到" + to
}

// BuildWeekReply 一週回覆的單一入口：回傳要依序送出的訊息文字（至少 1 則、至多 5 則，單則不超過 4500 UTF-16）.
// 只有至少一個地點有印出的天時才呼叫 AI，且整則訊息只呼叫一次；ai 為 nil 或不可用時只有程式寫的部分（每日行、下雨、最適合出門）.
func BuildWeekReply(ctx context.Context, ai WeekCompleter, req *WeekRequest) []string {
	today := req.Now.In(weekTaipei).Format(weekDateLayout)
	if req.To < today {
		return []string{weekPastOnly}
	}
	from := req.From
	if from < today {
		from = today
	}
	places := req.Places
	if len(places) > weekMaxPlaces {
		places = places[:weekMaxPlaces]
	}
	if len(places) == 0 {
		return []string{weekGapUpdating}
	}
	blocks := make([]weekBlock, len(places))
	for i := range places {
		blocks[i] = buildWeekBlock(&places[i], req, from)
	}
	analysis := analyzeWeek(ctx, ai, req, today, blocks)
	sections := make([]string, len(blocks))
	last := "" // 各地點實際印出的最後一天
	for i := range blocks {
		sections[i] = weekSection(&blocks[i], analysis[i], len(blocks) == 1)
		if days := blocks[i].days; len(days) > 0 {
			last = max(last, days[len(days)-1].Date)
		}
	}
	if last != "" {
		if opening := weekOpening(req, today, last); opening != "" {
			sections[0] = opening + "\n" + sections[0]
		}
	}
	return splitWeekMessages(sections)
}

// weekSection 一個地點的段落；沒有天可印時單地點整則恰為缺口句、多地點前面加地點名稱.
func weekSection(b *weekBlock, a *PlaceAnalysis, single bool) string {
	if len(b.days) > 0 {
		return b.text(a)
	}
	if single {
		return b.gap
	}
	return b.label + b.gap
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// splitWeekMessages [F1221-16] 地點之間用 \n---\n；整則超過護欄就在地點邊界拆，單一地點段本身超過才在行邊界拆；至多 5 則.
func splitWeekMessages(sections []string) []string {
	var msgs []string
	cur, has := "", false
	flush := func() {
		if has {
			msgs = append(msgs, cur)
			cur, has = "", false
		}
	}
	for _, s := range sections {
		switch {
		case utf16Len(s) > weekLineLimit:
			flush()
			msgs = append(msgs, splitWeekSection(s)...)
		case !has:
			cur, has = s, true
		case utf16Len(cur)+utf16Len(weekPlaceSep)+utf16Len(s) <= weekLineLimit:
			cur += weekPlaceSep + s
		default:
			flush()
			cur, has = s, true
		}
	}
	flush()
	if len(msgs) > weekMaxMessages {
		msgs = msgs[:weekMaxMessages]
	}
	return msgs
}

// splitWeekSection 把超長的一段在行邊界拆開；單行本身超長才在字元邊界硬拆.
func splitWeekSection(s string) []string {
	var out []string
	cur, curLen, has := "", 0, false
	for _, line := range strings.Split(s, "\n") {
		for _, piece := range hardSplitWeekLine(line) {
			n := utf16Len(piece)
			if has && curLen+1+n > weekLineLimit {
				out = append(out, cur)
				has = false
			}
			if has {
				cur += "\n" + piece
				curLen += 1 + n
			} else {
				cur, curLen, has = piece, n, true
			}
		}
	}
	if has {
		out = append(out, cur)
	}
	return out
}

func hardSplitWeekLine(line string) []string {
	if utf16Len(line) <= weekLineLimit {
		return []string{line}
	}
	var out []string
	var sb strings.Builder
	n := 0
	for _, r := range line {
		w := utf16Len(string(r))
		if n+w > weekLineLimit {
			out = append(out, sb.String())
			sb.Reset()
			n = 0
		}
		sb.WriteRune(r)
		n += w
	}
	if sb.Len() > 0 {
		out = append(out, sb.String())
	}
	return out
}
