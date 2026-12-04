package fitness

import (
	"chatbot-go/internal/storage/database/profile"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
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
	reWeightFrag  = regexp.MustCompile(`體重\D{0,3}?\d{2,3}(?:\.\d+)?\s*(?:公斤|kg)?`)
	reHeightFrag  = regexp.MustCompile(`身高\D{0,3}?\d{3}(?:\.\d+)?\s*(?:公分|cm)?`)
	reAgeFrag     = regexp.MustCompile(`年齡\D{0,3}?\d{1,3}\s*歲?`)
	reSexKeyword  = regexp.MustCompile(`性別\D{0,2}?([男女])[生性]?`)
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
	return u, u.hasField()
}

// keywordFields 只取有寫 體重/身高/年齡/性別 關鍵字的片段（數值在範圍內才算）；s 是 normalize 後的文字.
func keywordFields(s string) ProfileUpdate {
	u := ProfileUpdate{
		WeightKG: inRange(firstNumber(s, reWeight), minWeight, maxWeight),
		HeightCM: inRange(firstNumber(s, reHeight), minHeight, maxHeight),
		Age:      int(inRange(firstNumber(s, reAgeKeyword), minAge, maxAge)),
	}
	if m := reSexKeyword.FindStringSubmatch(s); m != nil {
		u.Sex = sexOf(m[1])
	}
	return u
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
	if u.Sex == "" {
		if m := reSexBare.FindStringSubmatch(s); m != nil {
			u.Sex = sexOf(m[1])
		}
	}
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

// HasProfileKeyword [F1203-50] 文字有範圍內的 體重/身高/年齡/性別 關鍵字片段（單位型與單獨男/女不算）.
func HasProfileKeyword(text string) bool {
	return keywordFields(normalize(text)).hasField()
}

// HasBodyData [F1203-56] 文字帶使用者的身體數字：關鍵字型（體重70）或單位型（65公斤、175公分、30歲），數值在合理範圍內；
// 不含單獨的男/女（否則「女王頭」這類地名會被擋）. 只重用既有 regexp 與範圍.
// ⚠ 重訓重量（「深蹲 60公斤」）也會命中，只給「不得外送第三方」的判斷用，不能拿來判斷是不是身體資料設定（那是 ParseProfile）.
func HasBodyData(text string) bool {
	s := normalize(text)
	if keywordFields(s).hasField() {
		return true
	}
	return inRange(firstNumber(s, reWeightUnit), minWeight, maxWeight) > 0 ||
		inRange(firstNumber(s, reHeightUnit), minHeight, maxHeight) > 0 ||
		inRange(firstNumber(s, reAge), minAge, maxAge) > 0
}

// hasField 是否至少有一個欄位.
func (u ProfileUpdate) hasField() bool {
	return u.WeightKG > 0 || u.HeightCM > 0 || u.Age > 0 || u.Sex != ""
}

// SplitMixedSport [F1203-60] 非重訓運動句又帶 體重/身高/年齡/性別 關鍵字時拆成兩句：
// workoutText 是拿掉關鍵字片段的運動句；profileText 是採用的關鍵字欄位依「體重、身高、年齡、性別」順序重組（一定能被 ParseProfile 判為整句身體資料）.
func SplitMixedSport(text string) (workoutText, profileText string, mixed bool) {
	if !HasProfileKeyword(text) || LooksLikeStrength(text) {
		return "", "", false
	}
	workoutText = StripProfileKeywords(text)
	// 拆出來的運動句要真的能記成運動（有運動名稱與時間/距離/熱量），否則反問的按鈕按下去會落空.
	if p := Parse(workoutText); p.Activity == nil || !p.HasAmount() {
		return "", "", false
	}
	return workoutText, canonicalProfileText(keywordFields(normalize(text))), true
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
