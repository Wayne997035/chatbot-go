package fitness

import (
	"chatbot-go/internal/storage/database/profile"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ProfileUpdate 從文字解析出的身體資料；0 / 空字串表示這次沒提到.
type ProfileUpdate struct {
	WeightKG float64
	HeightCM float64
	Age      int
	Sex      string
}

var (
	reWeight      = regexp.MustCompile(`體重\D{0,3}?(\d{2,3}(?:\.\d+)?)`)
	reWeightUnit  = regexp.MustCompile(`(\d{2,3}(?:\.\d+)?)\s*(?:公斤|kg)`)
	reHeight      = regexp.MustCompile(`身高\D{0,3}?(\d{3}(?:\.\d+)?)`)
	reHeightUnit  = regexp.MustCompile(`(\d{3}(?:\.\d+)?)\s*(?:公分|cm)`)
	reAge         = regexp.MustCompile(`(\d{1,3})\s*歲`)
	reAgeKeyword  = regexp.MustCompile(`年齡\D{0,3}?(\d{1,3})`)
	profileTokens = []string{"體重", "身高", "歲", "年齡", "性別", "公斤", "kg", "公分", "cm"}
)

// 合理範圍.
const (
	minWeight, maxWeight = 25, 300
	minHeight, maxHeight = 100, 250
	minAge, maxAge       = 10, 100
)

// [F1203-48] 整句規則：關鍵字片段（含它後面可有可無的單位）與單位型、單獨男/女片段；殘留字分析時，片段不論數值是否在範圍內都先拿掉.
var (
	reWeightFrag = regexp.MustCompile(`體重\D{0,3}?\d{2,3}(?:\.\d+)?\s*(?:公斤|kg)?`)
	reHeightFrag = regexp.MustCompile(`身高\D{0,3}?\d{3}(?:\.\d+)?\s*(?:公分|cm)?`)
	reAgeFrag    = regexp.MustCompile(`年齡\D{0,3}?\d{1,3}\s*歲?`)
	// [F1208-74][F1208-78] 間隔只收空白、冒號、等號、是／為／为、括號；其他字一律不配對，寧可多問（決策 463a596b）；後置否定由 sexNegatedAfter 判.
	reSexKeyword  = regexp.MustCompile(`性別[\s　:：=＝是為为(（]{0,2}?([男女])[生性]?`)
	reSexBare     = regexp.MustCompile(`([男女])[生性]?`)
	keywordFrags  = []*regexp.Regexp{reWeightFrag, reHeightFrag, reAgeFrag, reSexKeyword}
	unitFrags     = []*regexp.Regexp{reWeightUnit, reHeightUnit, reAge, reSexBare}
	profileNoise  = "，,。.！!？?、～~：:；;（）()"
	profileFiller = strings.NewReplacer(profileFillerPairs()...)
)

// profileFillers 身體資料句裡不影響意思的贅字；整句還剩這些以外的字就不是單純的身體資料.
var profileFillers = []string{
	"我", "現在", "目前", "是", "有", "的", "了", "約", "大概", "今年", "已經",
	"喔", "啦", "囉", "哦", "唷", "呢", "吧",
}

func profileFillerPairs() []string {
	pairs := make([]string, 0, len(profileFillers)*2)
	for _, w := range profileFillers {
		pairs = append(pairs, w, "")
	}
	return pairs
}

// isBodyOnly 拿掉所有片段、贅字、空白與標點後什麼都不剩 = 整句只有身體資料.
func isBodyOnly(s string) bool {
	// [F1208-74][F1208-79] 性別關鍵字不採用（sexRejected）⇒ 整句不是純身體資料（否則 reSexBare 會把殘留的男／女補抓回來）；與 keywordFields 同一個判斷.
	if m := reSexKeyword.FindStringSubmatchIndex(s); len(m) >= 4 && sexRejected(s, m) {
		return false
	}
	for _, re := range keywordFrags {
		s = re.ReplaceAllString(s, "")
	}
	for _, re := range unitFrags {
		s = re.ReplaceAllString(s, "")
	}
	s = profileFiller.Replace(s)
	rest := strings.Map(func(r rune) rune {
		if isProfileNoise(r) {
			return -1
		}
		return r
	}, s)
	return rest == ""
}

// isWorkoutSentence [F1203-49] 重訓句，或規則抓得到運動名稱且有時間/距離/熱量的句子.
func isWorkoutSentence(text string) bool {
	if LooksLikeStrength(text) {
		return true
	}
	p := Parse(text)
	return p.Activity != nil && p.HasAmount()
}

// inRange 在範圍內才回傳該值，否則 0.
func inRange(v, lo, hi float64) float64 {
	if v >= lo && v <= hi {
		return v
	}
	return 0
}

// ParseProfile 解析「體重 70 身高 170 30歲 男」之類的設定；沒有可用欄位時 ok 為 false.
// [F1203-48] 有寫關鍵字的片段一律採用；單位型（65公斤）與單獨的男/女只在整句都是身體資料時採用.
func ParseProfile(text string) (ProfileUpdate, bool) {
	s := normalize(text)
	if !containsAny(s, profileTokens) {
		return ProfileUpdate{}, false
	}
	// [F1203-49] 運動句（重訓句，或有運動名稱加時間/距離/熱量）一律不是身體資料：連帶關鍵字的也不寫，
	// 由 webhook 依句型決定記運動加提醒、或反問.
	if isWorkoutSentence(text) {
		return ProfileUpdate{}, false
	}
	u := keywordFields(s)
	bodyOnly := isBodyOnly(s)
	if bodyOnly {
		u.fillFromUnits(s)
	}
	// [F1208-90] 決策 9d19e813：性別（關鍵字與單獨男/女兩條路）只在整句除了身體資料以外沒有其他字時寫入；
	// 多了別記、我沒說、打錯了、客套字都不寫、寧可問（決策 463a596b）；體重身高年齡照舊採用.
	// [F1208-93] 決策 dc4326fb J：整句含 ? 或 ？ 也不採用性別（問句不是自述；「男吧」這類語氣詞是已知殘留）.
	// keywordFields 與 sexRejected 家族不改（HasProfileKeyword、SplitMixedSport 仍用它們）；AI 路徑的 validSex 以本函式比對，單點同步.
	if !bodyOnly || hasQuestionMark(s) {
		u.Sex = ""
	}
	return u, u.hasField()
}

// hasQuestionMark [F1208-93] 整句有半形或全形問號.
// [F1214-06] 決策裁決 (b)：維持只認 ?？。❓ ❔ 等相容字形不是 profileNoise，帶它們的句子 isBodyOnly 已為 false、性別已不採用，fold 在這裡無作用.
func hasQuestionMark(s string) bool {
	return strings.ContainsAny(s, "?？")
}

// keywordFields 只取有寫 體重/身高/年齡/性別 關鍵字的片段（數值在範圍內才算）；s 是 normalize 後的文字.
func keywordFields(s string) ProfileUpdate {
	u := ProfileUpdate{
		WeightKG: inRange(firstNumber(s, reWeight), minWeight, maxWeight),
		HeightCM: inRange(firstNumber(s, reHeight), minHeight, maxHeight),
		Age:      int(inRange(firstNumber(s, reAgeKeyword), minAge, maxAge)),
	}
	if m := reSexKeyword.FindStringSubmatchIndex(s); len(m) >= 4 && !sexRejected(s, m) {
		u.Sex = sexOf(s[m[2]:m[3]])
	}
	return u
}

// sexNegatedAfter [F1208-74][F1208-78] 性別關鍵字配對之後、同一子句（到 ，,。；;！!？?\n 為止；空白不算界）若又出現 男/女、否定字（含注音 ㄅ ㄇ、么、≠）或 嗎/吗，不採用.
func sexNegatedAfter(rest string) bool {
	if i := strings.IndexAny(rest, "，,。；;！!？?\n"); i >= 0 {
		rest = rest[:i]
	}
	return strings.ContainsAny(rest, "男女不非沒無未否毋唔没无冇嗎吗ㄅㄇ么≠")
}

// sexRejected [F1208-79][F1208-82][F1208-84][F1208-85] 不採用性別：同子句內否定、整句後文有否定或改口字、關鍵字前後有另一性別字、關鍵字前同子句有否定；m 是 reSexKeyword 比對的索引.
func sexRejected(s string, m []int) bool {
	opp := "女"
	if s[m[2]:m[3]] == "女" {
		opp = "男"
	}
	rest := s[m[1]:]
	if sexNegatedAfter(rest) || strings.Contains(rest, opp) {
		return true
	}
	if strings.Contains(s[:m[0]], opp) || strings.ContainsAny(rest, "不非沒無未否毋唔没无冇錯错ㄅ反誤误") {
		return true
	}
	return sexNegatedBefore(s[:m[0]])
}

// sexNegatedBefore [F1208-85] 性別關鍵字之前、同一子句（最後一個 ，,。；;！!？?\n 之後）有否定字，不採用（「我沒說性別女」）；前一子句的「打錯了」不算.
func sexNegatedBefore(pre string) bool {
	if i := strings.LastIndexAny(pre, "，,。；;！!？?\n"); i >= 0 {
		_, w := utf8.DecodeRuneInString(pre[i:])
		pre = pre[i+w:]
	}
	return strings.ContainsAny(pre, "不非沒無未否毋唔没无冇")
}

// fillFromUnits 整句只有身體資料時，補上單位型與單獨男/女的欄位（關鍵字已填的欄位不覆蓋）.
func (u *ProfileUpdate) fillFromUnits(s string) {
	if u.WeightKG == 0 {
		u.WeightKG = inRange(firstNumber(s, reWeightUnit), minWeight, maxWeight)
	}
	if u.HeightCM == 0 {
		u.HeightCM = inRange(firstNumber(s, reHeightUnit), minHeight, maxHeight)
	}
	if u.Age == 0 {
		u.Age = int(inRange(firstNumber(s, reAge), minAge, maxAge))
	}
	// [F1208-88] 同一句同時出現男與女不採用（「70公斤 男，女」），寧可多問（決策 463a596b）.
	if u.Sex == "" && !bothSexes(s) {
		if m := reSexBare.FindStringSubmatch(s); m != nil {
			u.Sex = sexOf(m[1])
		}
	}
}

// bothSexes [F1208-88] 文字同時含男與女.
func bothSexes(s string) bool {
	return strings.Contains(s, "男") && strings.Contains(s, "女")
}

func sexOf(c string) string {
	if c == "男" {
		return profile.SexMale
	}
	return profile.SexFemale
}

func firstNumber(s string, patterns ...*regexp.Regexp) float64 {
	for _, re := range patterns {
		if m := re.FindStringSubmatch(s); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				return v
			}
		}
	}
	return 0
}

// Apply 把這次提到的欄位套用到既有資料.
func (u *ProfileUpdate) Apply(p *profile.Profile) {
	if u.WeightKG > 0 {
		p.WeightKG = u.WeightKG
	}
	if u.HeightCM > 0 {
		p.HeightCM = u.HeightCM
	}
	if u.Age > 0 {
		p.Age = u.Age
	}
	if u.Sex != "" {
		p.Sex = u.Sex
	}
}

// FormatProfile 顯示身體資料與還缺哪些欄位.
func FormatProfile(p *profile.Profile) string {
	if p == nil {
		p = &profile.Profile{}
	}
	value := func(v float64, unit string) string {
		if v <= 0 {
			return "未設定"
		}
		return num(v) + unit
	}
	sex := map[string]string{profile.SexMale: "男", profile.SexFemale: "女"}[p.Sex]
	if sex == "" {
		sex = "未設定"
	}
	text := fmt.Sprintf("👤 身體資料\n體重：%s\n身高：%s\n年齡：%s\n性別：%s",
		value(p.WeightKG, " 公斤"), value(p.HeightCM, " 公分"), value(float64(p.Age), " 歲"), sex)
	if base := DailyBase(p); base > 0 {
		text += fmt.Sprintf("\n每日基礎代謝＋日常消耗約 %s 大卡", num(base))
	} else {
		text += "\n輸入「體重 70 身高 170 30歲 男」一次設定，或只改其中一項"
	}
	return text
}

// ErrInvalidProfile 身體資料超出合理範圍.
var ErrInvalidProfile = errors.New("身體資料超出合理範圍")

// ValidateProfile 檢查身體資料；0 / 空字串視為未設定.
func ValidateProfile(p *profile.Profile) error {
	switch {
	case p.WeightKG != 0 && (p.WeightKG < minWeight || p.WeightKG > maxWeight),
		p.HeightCM != 0 && (p.HeightCM < minHeight || p.HeightCM > maxHeight),
		p.Age != 0 && (p.Age < minAge || p.Age > maxAge),
		p.Sex != "" && p.Sex != profile.SexMale && p.Sex != profile.SexFemale:
		return ErrInvalidProfile
	}
	return nil
}

// clearKeyword [F1211-13] 關鍵字後面直接就是數字，連同它的單位（「體重 65」「體重是65公斤」「體重：65」）；「體重不是70」「體重 早餐50克」不算.
// [F1214-03] SE56-12：單位跟著關鍵字走（體重只接公斤/kg、身高只接公分/cm、年齡只接歲），「體重 170公分」「體重 30歲」的單位留在數字後面，由 numberGoesOn 判看不清.
var clearKeyword = regexp.MustCompile(
	`(?:體重\s*(?:[:：]|是|約|大概|現在|目前|今天)?\s*\d{1,3}(?:\.\d+)?\s*(?:公斤|kg)?|` +
		`身高\s*(?:[:：]|是|約|大概|現在|目前|今天)?\s*\d{1,3}(?:\.\d+)?\s*(?:公分|cm)?|` +
		`年齡\s*(?:[:：]|是|約|大概|現在|目前|今天)?\s*\d{1,3}(?:\.\d+)?\s*歲?|` +
		`性別\s*(?:[:：]|是)?\s*[男女][生性]?)`)

// numberGoesOn 關鍵字的數字與單位後面緊接這些，代表數字還沒講完或單位不同，讀出來會是錯的：「體重 1000」「65 點 5」「65公斤半」「65 多」「130 斤」「150 pounds」.
// [F1214-03] SE56-12：另認「天日月週周號歲度級次個克榜」「年（不含年齡）」「分鐘」「小時」「公分/公克/公里」（單位不是這個關鍵字的單位，數字是天數、分鐘、歲數或公分）.
var numberGoesOn = regexp.MustCompile(
	`^(?:[[:ascii:]]|[^\p{L}]*\p{N}|點\s*[\d半]|又?\s*半|又\s*\d|多|幾|[台臺市]?斤|英?[磅鎊]|` +
		`[天日月週周號歲度級次個克榜]|年(?:[^齡]|$)|分鐘|小時|公[分克里])`)

// otherNumber 關鍵字片段以外的數字. 只放過不會跟後面的字黏在一起的單位（「分」後面要空白或結尾）：「65 下午」「65 點心」「65 分享」分不出來，一律當成可能是體重，使用者多傳一次，不會寫錯.
var otherNumber = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(分鐘|公里|公克|分(?:\s|$))?`)

// ambiguousHundred 「一百五」（105 或 150）normalize 刻意不轉，後面的規則看不到它是數字.
var ambiguousHundred = regexp.MustCompile(`[一二兩三四五六七八九]百`)

// gluedNumeral 數字後面直接黏著國字數字（「今天65一碗沙拉」），normalize 會接成 651；看原句才分得出來.
// [F1214-03] SE56-12：另認國字數字後面黏阿拉伯數字（「三65」）與國字接國字（「六十五一」）.
var gluedNumeral = regexp.MustCompile(`\p{Nd}[零一二兩三四五六七八九十]|[零一二兩三四五六七八九十百千]\p{Nd}|[一二兩三四五六七八九]{2}[十百千]|[十百千零][一二兩三四五六七八九]{2}`)

// ClearProfile [F1211-13] 句子裡的身體數字只有一種讀法才回 ok：同一個關鍵字只出現一次、數字緊接在後面、沒有別的可能是體重的數字.
// 「我弟體重 50 我體重 65」「昨天體重 66 今天 65」「體重不是70 是65」都看不出是哪個，回 false，由呼叫端請使用者直接傳.
func ClearProfile(text string) (ProfileUpdate, bool) {
	s := normalize(text)
	keywords := 0
	// [F1214-04] SE56-13：「性別」也數：兩個性別（兩個人）或中間夾「不是」都對不上 clearKeyword，回看不清.
	for _, k := range []string{"體重", "身高", "年齡", "性別"} {
		n := strings.Count(s, k)
		if n > 1 {
			return ProfileUpdate{}, false
		}
		keywords += n
	}
	found := clearKeyword.FindAllStringIndex(s, -1)
	if keywords != len(found) || ambiguousHundred.MatchString(s) || gluedNumeral.MatchString(text) {
		return ProfileUpdate{}, false
	}
	for _, at := range found {
		if numberGoesOn.MatchString(strings.TrimLeftFunc(s[at[1]:], isProfileNoise)) {
			return ProfileUpdate{}, false
		}
	}
	for _, m := range otherNumber.FindAllStringSubmatch(StripProfileKeywords(text), -1) {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && m[2] == "" && inRange(v, minWeight, maxWeight) > 0 {
			return ProfileUpdate{}, false
		}
	}
	u := keywordFields(s)
	// [F1214-02] 與 ParseProfile 同一道閘：性別只在整句都是身體資料、且沒有問號時採用（「別記性別女 體重65 午餐吃了牛肉麵」不寫性別）.
	if !isBodyOnly(s) || hasQuestionMark(s) {
		u.Sex = ""
	}
	return u, u.hasField()
}

// reAnyNumber normalize 後的一段阿拉伯數字.
var reAnyNumber = regexp.MustCompile(`\d+(?:\.\d+)?`)

// unitOnlyLeads [F1225-73] 數字前面只能是句首或這些字（「瘦到」「現在」「我」）；「重」「量」不收，背包重量與總重量不是體重.
const unitOnlyLeads = "到成是剩為在約我才"

// unitOnlyLinks 只是接在主詞後面的字：再往前也要通過同一道判斷，「我現在是 65公斤」算，「行李是 30公斤」不算.
const unitOnlyLinks = "是為約才"

// unitOnlyBlockers [F1225-73] 句子裡有目標或否定的說法，數字不是現在的身體資料.
var unitOnlyBlockers = []string{"想", "要", "沒", "不", "未", "別", "目標", "希望"}

// UnitOnlyProfile [F1225-73] 整句只有一個數字加公斤／公分（「我最近瘦到 65公斤」）才回 ok；使用者按了「更新身體資料」之後才用.
// 前一字與目標／否定字兩道是寫入前的保守限制，不用來決定訊息走哪條路；帶身體資料關鍵字的句子歸 ClearProfile.
func UnitOnlyProfile(text string) (ProfileUpdate, bool) {
	s := normalize(text)
	found := reAnyNumber.FindAllStringIndex(s, -1)
	if len(found) != 1 || !unitOnlyAllowed(text, s) || !unitOnlyLed(s[:found[0][0]]) {
		return ProfileUpdate{}, false
	}
	v, err := strconv.ParseFloat(s[found[0][0]:found[0][1]], 64)
	if err != nil {
		return ProfileUpdate{}, false
	}
	u := unitValue(v, strings.TrimLeftFunc(s[found[0][1]:], unicode.IsSpace))
	return u, u.hasField()
}

// unitOnlyAllowed 整句層級的否決：關鍵字、黏在一起的數字、問號、目標／否定字、重訓句；text 是原文，s 是 normalize 後.
func unitOnlyAllowed(text, s string) bool {
	return !containsAny(s, []string{"體重", "身高", "年齡", "性別"}) &&
		!gluedNumeral.MatchString(text) && !hasQuestionMark(s) &&
		!containsAny(s, unitOnlyBlockers) && !LooksLikeStrength(text)
}

// unitOnlyLed 數字前面（略過空白）是句首或 unitOnlyLeads 裡的字.
func unitOnlyLed(before string) bool {
	before = strings.TrimRightFunc(before, unicode.IsSpace)
	if before == "" {
		return true
	}
	r, size := utf8.DecodeLastRuneInString(before)
	if strings.ContainsRune(unitOnlyLinks, r) {
		return unitOnlyLed(before[:len(before)-size])
	}
	return strings.ContainsRune(unitOnlyLeads, r)
}

// unitValue 依數字後面的單位決定欄位；沒有單位或超出範圍回零值.
func unitValue(v float64, after string) ProfileUpdate {
	switch {
	case strings.HasPrefix(after, "公斤"), strings.HasPrefix(after, "kg"):
		return ProfileUpdate{WeightKG: inRange(v, minWeight, maxWeight)}
	case strings.HasPrefix(after, "公分"), strings.HasPrefix(after, "cm"):
		return ProfileUpdate{HeightCM: inRange(v, minHeight, maxHeight)}
	}
	return ProfileUpdate{}
}

// SexKeywordRejected [F1208-95] 原文有性別關鍵字（reSexKeyword 命中）、但這則訊息不會寫入性別（ParseProfile 的 Sex 為空）；
// AI 路徑的 validSex 也比對 ParseProfile，所以兩條路共用這個判斷。只有單獨男/女、沒有性別關鍵字的句子不算.
func SexKeywordRejected(text string) bool {
	if !reSexKeyword.MatchString(normalize(text)) {
		return false
	}
	u, _ := ParseProfile(text)
	return u.Sex == ""
}

// HasProfileKeyword [F1203-50] 文字有範圍內的 體重/身高/年齡/性別 關鍵字片段（單位型與單獨男/女不算）.
func HasProfileKeyword(text string) bool {
	return keywordFields(normalize(text)).hasField()
}

// [F1208-92] 決策 cbf13ec3：列舉身體數值寫法的守門（整句與單位型比對）整段刪除；外送與快取改看輸出端有沒有數字字元（下方 HasNumeral），不再維護列舉.

// numeralRunes [F1208-89] 決策 dc4326fb D：unicode.IsNumber 之外要算數字的中文字集：小寫、口語（兩、两）、大寫（壹貳參…）與廿卅；
// [F1208-98][F1208-100] 決策 9843a45c：原文與 NFKC 兩份都看 —— NFKC 收掉相容字形（康熙部首 ⼋⼗、㏠），原文保住 NFKC 會轉成字母的羅馬數字（Ⅰ–ⅿ）與 〹；NFKC 不轉的簡體大寫與罕用數詞（贰陆参卌皕）補進字集；
// 萬、億也在內，所以地名「萬華」判有數字（本地鄉鎮清單照查，只擋外送；決策 600bd8b5 接受誤拒）.
const numeralRunes = "零〇一二兩两三四五六七八九十百千" + "壹貳參叁肆伍陸柒捌玖拾佰仟萬億廿卅" + "贰陆参卌皕"

// HasNumeral [F1208-89] 決策 9843a45c：文字含任何數字字元（阿拉伯、全形、上標、圈號、中文小寫與大寫）就回 true；逐 rune 判斷原文與 NFKC 兩份，不經本檔的 normalize.
// 外送第三方地名服務與意圖快取的唯一守門：看輸出端，不看輸入句怎麼分類.
// [F1208-98][F1208-100] 決策 9843a45c：原文與 NFKC 兩份都看（只會多認、不會少認）：NFKC 收掉相容字形，原文保住 NFKC 會轉成字母的羅馬數字 Ⅰ–ⅿ 與 〹.
func HasNumeral(text string) bool {
	for _, r := range text + norm.NFKC.String(text) {
		if unicode.IsNumber(r) || strings.ContainsRune(numeralRunes, r) {
			return true
		}
	}
	return false
}

// hasField 是否至少有一個欄位.
func (u ProfileUpdate) hasField() bool {
	return u.WeightKG > 0 || u.HeightCM > 0 || u.Age > 0 || u.Sex != ""
}

// SplitMixedSport [F1203-60] 非重訓運動句又帶 體重/身高/年齡/性別 關鍵字時拆成兩句：
// workoutText 是拿掉關鍵字片段的運動句；profileText 是採用的關鍵字欄位依「體重、身高、年齡、性別」順序重組（一定能被 ParseProfile 判為整句身體資料）.
// 拆出的身體資料不帶性別（F1208-96）；只剩性別時 profileText 為空字串、mixed 仍為 true.
func SplitMixedSport(text string) (workoutText, profileText string, mixed bool) {
	if !HasProfileKeyword(text) || LooksLikeStrength(text) {
		return "", "", false
	}
	workoutText = StripProfileKeywords(text)
	// 拆出來的運動句要真的能記成運動（有運動名稱與時間/距離/熱量），否則反問的按鈕按下去會落空.
	if p := Parse(workoutText); p.Activity == nil || !p.HasAmount() {
		return "", "", false
	}
	fields := keywordFields(normalize(text))
	fields.Sex = "" // [F1208-96] 決策 9d19e813：混合句不是純身體資料句，拆出的按鈕文字不帶性別（sexRejected 認不得 別/勿/莫，不能靠它）
	return workoutText, canonicalProfileText(fields), true
}

// StripProfileKeywords [F1203-55] normalize 後拿掉 體重/身高/年齡/性別 關鍵字片段（含它後面的單位，不論數值是否在範圍內），
// 空白收成單一空格並去頭尾標點；SplitMixedSport 與記餐判斷共用.
func StripProfileKeywords(text string) string {
	rest := normalize(text)
	for _, re := range keywordFrags {
		rest = re.ReplaceAllString(rest, " ")
	}
	return strings.TrimFunc(strings.Join(strings.Fields(rest), " "), isProfileNoise)
}

// StripProfileKeywordsAndFillers [F1203-55] 在 StripProfileKeywords 之上再拿掉贅字（我、現在…），
// 讓「我體重50公斤 晚餐吃便當」剝成句首就是餐別詞的「晚餐吃便當」.
func StripProfileKeywordsAndFillers(text string) string {
	rest := profileFiller.Replace(StripProfileKeywords(text))
	return strings.TrimFunc(strings.Join(strings.Fields(rest), " "), isProfileNoise)
}

// isProfileNoise 空白或標點.
func isProfileNoise(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(profileNoise, r)
}

// CanonicalText [F1208-94] 把（可能被否決掉一部分的）欄位重組成 ParseProfile 一定判為整句身體資料的句子；沒有任何欄位回空字串.
func (u ProfileUpdate) CanonicalText() string { return canonicalProfileText(u) }

// canonicalProfileText 欄位依「體重、身高、年齡、性別」順序重組成 ParseProfile 一定判為整句身體資料的句子.
func canonicalProfileText(u ProfileUpdate) string {
	var parts []string
	if u.WeightKG > 0 {
		parts = append(parts, "體重 "+num(u.WeightKG))
	}
	if u.HeightCM > 0 {
		parts = append(parts, "身高 "+num(u.HeightCM))
	}
	if u.Age > 0 {
		parts = append(parts, "年齡 "+strconv.Itoa(u.Age))
	}
	switch u.Sex {
	case profile.SexMale:
		parts = append(parts, "性別 男")
	case profile.SexFemale:
		parts = append(parts, "性別 女")
	}
	return strings.Join(parts, " ")
}
