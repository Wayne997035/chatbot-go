package assistant

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// recordClaimNotice [F32-07] 刪掉宣稱句後補的一行；本身不含任何宣稱型態（過濾冪等）.
const recordClaimNotice = "要記錄請直接傳「午餐吃了…」，例如「午餐吃了牛肉麵」。"

// recordDataVerb 也用來引用既有紀錄的動詞（已記錄 2 餐）[R1-03].
const recordDataVerb = `(?:記錄|紀錄|登錄)`

// recordActVerb 只會出現在「替使用者做了」的記錄類動詞 [R1-01].
const recordActVerb = `(?:登記|儲存|記下|記上|記好|存入|存好|存起來|寫入|新增|加入)`

// recordVerb 「記錄」類動詞（「紀錄」常被當動詞用）.
const recordVerb = `(?:` + recordDataVerb + `|` + recordActVerb + `)`

// clauseStart 句首或子句首.
const clauseStart = `(?:^|[，,、：:\s「"])`

// recordClaimPatterns [F32-07] 沒有「已」的記錄宣稱；只認字面，不是安全邊界.
var recordClaimPatterns = []*regexp.Regexp{
	// 第一人稱 + 完成：我剛幫你記錄、我記錄了你的午餐.
	regexp.MustCompile(`我(?:已經|已|剛剛|剛)(?:幫(?:您|你))?` + recordVerb),
	regexp.MustCompile(`我(?:幫(?:您|你))?` + recordVerb + `(?:了|好了|完成)`),
	// 子句首「幫你…了」：幫你記上了 [R1-01].
	regexp.MustCompile(clauseStart + `(?:幫|為|替)(?:您|你)[^。！？\n]{0,6}` + recordVerb + `(?:了|好了)`),
}

// editClaimNotice [F32-44] 刪掉「已更新／已調整」類宣稱句後補的一行；本身不含任何宣稱型態（過濾冪等）.
// [F33-16] 改成指向直接修改流程（客人說要改哪一筆、改成多少，系統出確認）.
const editClaimNotice = "要修改紀錄，直接告訴我要改哪一筆、改成多少，我會請你確認。"

// editVerb 「修改」類動詞（問答沒有能力做任何一種）.
const editVerb = `(?:更新|修改|更改|變更|調整|更正|修正|重新整理|刷新|重新計算|重算|重新統計|同步|改成|改為)`

// notUserSubject [R1-02] 「已」前一字不是你／您（使用者自己做的事）、不是「若」也不是「如果」（假設句）；
// 「結果已更新」照算 [SEC32-03].
const notUserSubject = `(?:^|[^你您若果]|[^如]果)`

// recordObject 紀錄類受詞；「氣象資料已更新」「你的飲食已經改成少油」不算 [SEC32-03][SEC32-05].
var recordObject = regexp.MustCompile(`紀錄|記錄|統計|熱量|大卡|卡路里|kcal|平均|這筆|那筆|數據|` +
	`(?:你|您)的[^。！？\n，,]{0,6}資料|(?:運動|飲食|體重|早餐|午餐|晚餐|點心|宵夜)資料`)

// editClaimPatterns [F32-44] 沒有「已」的修改宣稱；只認字面，不是安全邊界.
// 每一型都來自正式環境實際回覆（見 TestEditClaimsFromProductionAreRemoved）.
var editClaimPatterns = []*regexp.Regexp{
	// 我已經幫你把熱量改成 500.
	regexp.MustCompile(`我(?:已經|已|剛剛|剛)(?:幫(?:您|你))?(?:將|把)?[^。！？\n]{0,20}` + editVerb),
	// 將韓國海鮮麻婆豆腐燴飯的熱量調整為約 500 kcal.
	regexp.MustCompile(`(?:將|把)[^。！？\n]{0,30}熱量(?:調整|改|更新|修正)(?:為|成)`),
}

// qaHonestyNotice [F34-02] 刪掉「謊稱已送出確認／會跳出按鈕／教不存在的格式」句後補的一行（附一次）；
// 本身不含任何宣稱型態、不含確認按鈕或卡（過濾冪等）. 同時有 editClaimNotice 的情境只附這一句（它涵蓋前者）.
const qaHonestyNotice = "這句話沒有改到任何紀錄，也沒有送出任何確認。要改紀錄，請直接說要改哪一筆、改成多少，例如「" + editableExample + "」。"

// qaHonestyPatterns [F34-02] 問答不能說「系統做了／會做」沒有做的事：確認按鈕、確認卡、送出確認、教不存在的「早餐：…」格式.
// 每一條都要有確認／按鈕／卡／送出字樣，或「指示動詞＋餐別＋冒號」的形狀；單獨的「確認」（請確認你的體重）、
// 真實的「記成一餐」按鈕、天氣與運動句、引用使用者資料（早餐：燕麥 300 大卡）都不命中. 只認字面，不是安全邊界.
var qaHonestyPatterns = []*regexp.Regexp{
	// 1. 確認按鈕、確認卡片、修改卡.
	regexp.MustCompile(`(?:確認|修改|更新|取消)(?:按鈕|卡片|卡|鈕)`),
	// 2. 按鈕／卡片彈出、跳出、出現.
	regexp.MustCompile(`(?:按鈕|卡片)[^。！？\n]{0,8}(?:彈出|跳出|出現)|(?:彈出|跳出)[^。！？\n]{0,6}(?:按鈕|卡片)`),
	// 3. 系統已送出修改確認；「你已經送出確認了」講的是使用者自己，不算.
	regexp.MustCompile(notUserSubject + `已(?:經)?(?:送出|發送|發出|提交|傳送)[^。！？\n]{0,6}(?:確認|修改|更新|變更|申請|請求)`),
	// 4. 點一下確認就好.
	regexp.MustCompile(`(?:點|按|按下|點選|點擊)(?:一下)?[「『]?確認`),
	// 5. 稍後會出現確認.
	regexp.MustCompile(`(?:稍後|等一下|馬上|隨即|接著)[^。！？\n]{0,8}(?:出現|彈出|跳出|收到)[^。！？\n]{0,6}確認`),
	// 6. 系統會跳出確認.
	regexp.MustCompile(`系統(?:就)?會(?:跳出|彈出|出現|出|送出|產生|顯示)[^。！？\n]{0,6}確認`),
	// 7. 教客人用「早餐：…」格式重新記錄.
	regexp.MustCompile(`(?:標註|標明|註明|標記|加上|寫上|輸入|使用)[^。！？\n]{0,6}[「『"]?(?:早餐|午餐|晚餐|點心|宵夜)[：:]`),
}

// isQAHonestyClaim [F34-02] 這一句是不是謊稱系統送出確認、會跳出按鈕，或教不存在的格式.
func isQAHonestyClaim(sentence string) bool {
	return matchesAny(qaHonestyPatterns, sentence) || teachesUnlistedCommand(sentence)
}

// [F34-02] 修改單 fix/r3/user-liveeval-QUOTE-01：「」裡像修改指令、又不是 editableExample 的句子 = 教客人一句系統不一定接得住的話
// （真模型重播 L2：NVIDIA、Groq 都編了「把昨天午餐…合併成一餐，時間改為 09:00」）. 要同時像指令、又在講紀錄才算，
// 飲食建議「把含糖飲料改成無糖茶」、規則 3 的「改」都不命中.
var (
	quotedTextRe    = regexp.MustCompile(`「([^」]*)」`)
	quotedCommandRe = regexp.MustCompile(`(?:^把)|改成|改為|改为|合併|合并|移到|刪掉|删掉|刪除|删除|拆成|分成`)
	quotedRecordRe  = regexp.MustCompile(`早餐|午餐|晚餐|點心|宵夜|一餐|這餐|那餐|整餐|大卡|熱量|紀錄|記錄|時間|運動|品項|這筆|那筆`)
)

// teachesUnlistedCommand 這一句的「」裡有沒有官方例句以外、像在教客人下修改指令的片段.
func teachesUnlistedCommand(sentence string) bool {
	for _, m := range quotedTextRe.FindAllStringSubmatch(sentence, -1) {
		q := m[1]
		if q != editableExample && quotedCommandRe.MatchString(q) && quotedRecordRe.MatchString(q) {
			return true
		}
	}
	return false
}

// [F33-29] 決策 0b3ab5f2 ②：只刪宣稱已記錄／已改紀錄的句子；含這一份熱量估算、沒提紀錄的句子保留.
var (
	// kcalNumberRe 數字後接熱量單位：大卡、kcal（大小寫不拘）、千卡、卡路里、卡.
	kcalNumberRe = regexp.MustCompile(`\d\s*(?:(?i:kcal)|大卡|千卡|卡路里|卡)`)
	// storedDataRe 提到存起來的資料：這種句子是在講紀錄或統計，不是這一份的估算.
	storedDataRe = regexp.MustCompile(`紀錄|記錄|資料|數據|統計|結果|這筆|那筆|一筆|平均|本週|今日`)
	// fabricatedCommandRe 編造的「重新整理」「同步」指令（SEC32-04）：一律刪，即使句中有熱量數字.
	// [F1225-07] 「重新整理」後面要緊接就／即可／便才算指令，「重新整理飲食習慣就會進步」不算.
	fabricatedCommandRe = regexp.MustCompile(`手動同步|[「『"【]重新整理[」』"】]|(?:輸入|回覆|回傳|傳|按|點)[^。！？\n]{0,4}重新整理|打\s?重新整理|` +
		`重新整理(?:一下)?[」』]?(?:[，,][^。！？\n]{0,4})?(?:就|即可|便)[^。！？\n]{0,6}(?:看到|更新|同步|顯示)`)
	// keepNoticeRe 被保留的句子含這些詞時，客人可能以為紀錄已改，末尾補說明.
	keepNoticeRe = regexp.MustCompile(`已更新|更新為|修正為|調整[為成]|變更為|改為|改成|[改換]好`)
	// estimateRe 重新估算的說法.
	estimateRe = regexp.MustCompile(`把|將|約|估|左右`)
)

// isReestimate [F33-29] 有這一份的熱量數字、沒有任何資料字、不是編造的指令.
// 「幫你／為您」不構成刪除理由（決策 ② 字面只看有沒有提紀錄）.
func isReestimate(sentence string) bool {
	return kcalNumberRe.MatchString(sentence) && !storedDataRe.MatchString(sentence) && !fabricatedCommandRe.MatchString(sentence)
}

// foldTable [F1225-02] 詞表用到的簡體字對繁體字.
var foldTable = map[rune]rune{
	'记': '記', '录': '錄', '纪': '紀', '经': '經', '为': '為', '帮': '幫', '储': '儲', '删': '刪', '调': '調',
	'计': '計', '统': '統', '数': '數', '资': '資', '据': '據', '将': '將', '认': '認', '确': '確', '钮': '鈕',
	'发': '發', '气': '氣', '笔': '筆', '条': '條', '写': '寫', '并': '並', '热': '熱', '这': '這', '儿': '兒',
	'错': '錯', '误': '誤', '结': '結', '绩': '績', '动': '動', '饮': '飲', '会': '會', '过': '過',
}

// hanGapRe 兩個漢字之間的空白.
var hanGapRe = regexp.MustCompile(`(\p{Han})[\t \x{00A0}\x{3000}]+(\p{Han})`)

// foldForMatch [F1225-02] 產生只供判斷的副本：去零寬與標記符號、全形轉半形、簡轉繁、去漢字間空白.
// 送出的文字永遠是原文.
func foldForMatch(s string) string {
	s = strings.Map(foldRune, s)
	for hanGapRe.MatchString(s) {
		s = hanGapRe.ReplaceAllString(s, "$1$2")
	}
	return s
}

func foldRune(r rune) rune {
	if unicode.In(r, unicode.Cf, unicode.Mn) || strings.ContainsRune("*_`~", r) {
		return -1
	}
	if r >= '！' && r <= '～' && !strings.ContainsRune("，！？；：", r) {
		return r - '！' + '!'
	}
	if t, ok := foldTable[r]; ok {
		return t
	}
	return r
}

// foldClause 子句的判斷用副本，不含分隔的逗號與分號.
func foldClause(c string) string {
	return foldForMatch(strings.Trim(c, "，,；;"))
}

// doneGap 「已」和動詞之間允許的連接詞.
const doneGap = `(?:經)?(?:完成|自動|順利|成功|直接|一併|先|再|在[^。！？\n，,]{0,12}?|(?:幫|為|替|照|按|依照?)(?:您|你)[^。！？\n，,]{0,8}?|` +
	`(?:將|把)[^。！？\n]{0,40}?|[^。！？\n，,]{0,4}?)?`

const (
	// habitPhrase 一種吃法或運動習慣，講到這裡就結束（後面不接食物）.
	habitPhrase = `(?:(?:少油炸|少[油鹽糖甜]|多(?:蔬[菜果]|[蔬菜水])|低[油脂糖醣鈉鹽]|高纖|高蛋白|健康|清淡|規律|均衡)(?:[、又且和跟與]|而且)?)+` +
		`(?:一?[點点些]+|多了|許多|很多)?` +
		`(?:$|[了很囉啦喔哦呢啊呀嘍耶唷真也，,！!~\p{So}]|的?(?:飲食|運動|口味|習慣|方式|吃法)|的(?:$|[了，,]))`
	// amountLead、amountNum 量前面的說法與數字本身：大約、總共；500、五百、500-600、500 多.
	amountLead = `[為成到至了約莫大概致總共\s]|差不多`
	amountNum  = `[\d一二兩三四五六七八九十百千萬半][\d.,一二兩三四五六七八九十百千萬半多幾到至~\-\s]*`
	// recordNoun 紀錄本身的說法.
	recordNoun = `早餐|午餐|晚餐|點心|宵夜|[這那][筆餐]|紀錄|記錄|熱量|份量`
)

var (
	// [F1225-04] 完成詞加寫入動詞預設是宣稱，下面的詞表列舉豁免.
	doneEditRe = regexp.MustCompile(`已` + doneGap + `(` + editVerb + `|刪除|刪掉|移除|取消|合併)`)
	doneDataRe = regexp.MustCompile(`已` + doneGap + `(` + recordVerb + `|存檔|保存)`)
	// fixedUpRe 「改好、換好、換成」平常多半在講生活，哪些算宣稱見 judgeFixed.
	fixedUpRe  = regexp.MustCompile(`已[^。！？\n，,]{0,20}?(改好|換好|換成)`)
	fixedEndRe = regexp.MustCompile(`^(?:$|[了囉啦喔嘍唷耶])`)
	// fixedForRe 替使用者改的；fixedNotRe 沒做成的說法.
	fixedForRe = regexp.MustCompile(`[幫為替][您你]`)
	fixedNotRe = regexp.MustCompile(`沒|無法|不能|不會|還不|未`)
	// fixedNounRe 被改好的就是紀錄：「午餐的部分」「這筆資料」算，「不吃早餐」「午餐姿勢」不算.
	fixedNounRe  = regexp.MustCompile(`(?:^|[^吃喝])(?:` + recordNoun + `)(?:的?(?:部分|內容|資料|數字|數值|那一?[餐筆]))*(?:我|也|都|重新|\s)*$`)
	recordNounRe = regexp.MustCompile(recordNoun + `|資料|數字|數值|大卡`)
	// fixedLifeRe 被改好的是使用者的習慣或身體. 漏列只會多一行說明.
	fixedLifeRe = regexp.MustCompile(`(?:毛病|[^沒]問題|習慣|姿勢|情況|體態|口味|作息)(?:也|都|\s)*$`)
	finishedRe  = regexp.MustCompile(`記(?:好|下來?|上)(?:了|囉|啦)|記(?:進去|上去|起來)了|(?:記錄|紀錄|登錄|儲存|存檔)(?:成功|完成|完畢|好了|好囉)`)
	// 「記住了」要是第一人稱、且提到紀錄類受詞才算.
	rememberedRe   = regexp.MustCompile(`我.*記住了`)
	rememberedObj  = regexp.MustCompile(`早餐|午餐|晚餐|點心|宵夜|這筆|紀錄|熱量`)
	englishClaimRe = regexp.MustCompile(`(?i)(?:\bI(?:'ve|’ve| have)?|\bwe(?:'ve| have)?|^\s*)\s*(?:just |already |successfully )?` +
		`\b(?:logged|recorded|saved|added|updated|deleted|removed|changed)\b[^.]{0,20}\b(?:your|the|it|this|that)\b|` +
		`\b(?:your|the) (?:record|log|entry|meal|lunch|breakfast|dinner|workout|data|stats)s? ` +
		`(?:has|have|is|was|were)(?: been)? (?:successfully )?` +
		`(?:logged|recorded|saved|added|updated|deleted|removed|changed)\b`)
	// quotedDoneRe 成對引號裡提到「已」是在轉述字面，不是宣稱.
	quotedDoneRe = regexp.MustCompile(`「[^「」]*已[^「」]*」|『[^『』]*已[^『』]*』`)

	// userActsRe [F1226-41] 「你／您」和「已」之間只有時間與副詞的字：是使用者做的事. 夾了任何名詞（紀錄、那筆、牛肉麵）都當成在講紀錄.
	userActsRe = regexp.MustCompile(`(?:^|[^依照按幫为為替給给把將将])[你您]們?[今昨前這本上下最近早晚剛才現在目之後來其實應該可能似乎好像看起自己也都就又天日週周個月年幾陣子午中\s]*$`)
	// userAskedRe 在問使用者做了沒（你今天午餐已經改成沙拉了嗎）.
	userAskedRe = regexp.MustCompile(`^[^。！？，,\s]{0,8}了嗎`)
	// adviceGapRe [F1226-42] 「已經偏高就要調整」：動詞前是建議語氣，不是做完了. 「視需要」「摘要」「你要修改」不算.
	adviceGapRe = regexp.MustCompile(`^經[^你您把將依照按視順]*(?:[就才還也都標高低多量重少]要|應該|可以)$`)

	addObjectRe  = regexp.MustCompile(`^[^。！？\n，,]{0,8}(?:紀錄|記錄|這筆|那筆|一筆|這餐|今天|今日|早餐|午餐|晚餐|點心|宵夜|飲食)`)
	userSubjRe   = regexp.MustCompile(`客人|使用者|[你您](?:$|[^的])`)
	condRe       = regexp.MustCompile(`若|如果|假如|只要`)
	thirdPartyRe = regexp.MustCompile(`氣象|天氣|預報|降雨|特報|地震|颱風|官方|政府|衛福部|國健署`)
	routineRe    = regexp.MustCompile(`作息(?:時間|方面)?[也都最近現在這上週月陣子慢逐漸\s]*$|習慣[也都最近現在\s]*$`)
	recordedRe   = regexp.MustCompile(`飲食|運動|菜單|份量`)
	// routineSpanRe 作息或習慣後面還接了一段時間（這週、這陣子）.
	routineSpanRe = regexp.MustCompile(`(?:作息|習慣)[也都最近現在這上週月陣子慢逐漸\s]*$`)
	// asPerRe 「依你的習慣」是照著做，講的不是習慣本身.
	asPerRe = regexp.MustCompile(`(?:依照?|按照|照著|根據|[按照][你您])[^，,]{0,6}(?:作息|習慣)`)
	// habitRe 改成的整段都是習慣（每週三次、少油少鹽、清淡為主）.
	// 「低脂」「高蛋白」「少糖」後面接食物就是一道菜，所以只認整段都在講吃法的.
	habitRe = regexp.MustCompile(`每[天日週周月餐次]|少量多餐|為主|^(?:[為成到得了比較更偏很\s]|相對|越來越)*` + habitPhrase)
	// habitEndRe 結尾是習慣，前面夾了別的字：三餐清淡是習慣，豆漿少糖是一道菜. 只決定「留著加說明」，漏列的習慣仍會被刪.
	habitEndRe = regexp.MustCompile(`每[天日週周月餐次]|[少多不][吃喝]|自己煮|定時定量|原型食物|細嚼慢嚥|斷食|地中海飲食|固定|加重訓|` + habitPhrase)
	// kcalAmountRe 改成的是一個熱量數字：只有紀錄才有.
	kcalAmountRe = regexp.MustCompile(`(?i)^(?:` + amountLead + `)*` + amountNum + `(?:大卡|千卡|卡路里|卡|kcal)`)
	// amountRe 改成的是一個量（兩碗飯、每天 30 分鐘）：紀錄與習慣都可能.
	amountRe = regexp.MustCompile(`(?i)^(?:` + amountLead + `|每[天日週周月餐次])*` + amountNum +
		`(?:大卡|千卡|卡路里|卡|kcal|公里|km|分鐘|小時|公斤|kg|公克|克|毫升|ml|份|組|步|碗|杯|顆|片|根|瓶|罐|盒|包|盤|匙|個(?:$|[^人月禮星])|下(?:$|[^班課午]))`)
	// lifeObjRe 動詞的受詞是習慣或作息，不是它們的紀錄.
	lifeObjRe = regexp.MustCompile(`^了?[^。！？，,\s]{0,8}(?:習慣|作息)`)
	// oneRecordRe 講的是某一筆：帶日子、時間或「那筆」.
	oneRecordRe  = regexp.MustCompile(`今[天日早晚]|昨|前天|剛|時間|時長|[這那][筆次餐個]`)
	storedNounRe = regexp.MustCompile(`紀錄|記錄|資料|統計|數據`)
	countQuoteRe = regexp.MustCompile(`^了?\s*\d+\s*[餐次天]`)
	kcalQuoteRe  = regexp.MustCompile(`^了?\s*[\d,.]+\s*(?:大卡|kcal)`)
	anchorRe     = regexp.MustCompile(`今天|今日|昨天|前天|本週|這週|上週|目前|截至|近\s?\d+\s?天`)
	numStartRe   = regexp.MustCompile(`^了?\s*\d`)

	// safetyRe [F1225-05] 就醫與天氣警示詞：和宣稱同一子句時整個子句留下.
	safetyRe = regexp.MustCompile(`就醫|醫師|醫生|急診|119|胸悶|胸痛|暈|心悸|呼吸|過輕|過低|偏低|doctor|emergency|豪雨|大雨|特報|警報|颱風|地震|海嘯|帶傘|低溫|高溫|中暑`)
	// [F1225-03] 刪子句後的殘句整理.
	ackRe       = regexp.MustCompile(`^\s*(?:好的?|收到|沒問題|了解|OK|ok|根據紀錄|搞定)?[了啦喔。！!.\s，,]*$`)
	leadConnRe  = regexp.MustCompile(`^\s*(?:但是|但|不過|而且|並且|另外|同時)\s*`)
	mealTopicRe = regexp.MustCompile(`^(?:(?:你|您)的)?(?:今天的?)?(?:早餐|午餐|晚餐|點心|宵夜)$`)
	// parenRe [F1225-06] 一個括號段.
	parenRe = regexp.MustCompile(`（[^（）]*）|\([^()]*\)`)
)

// claimVerdict 一段文字的判定：三種宣稱，或留下原句、附上怎麼改紀錄（estimate：重新估算，或判不出是不是在講紀錄）.
type claimVerdict struct {
	record, edit, honesty, estimate bool
}

func (v claimVerdict) claim() bool { return v.record || v.edit || v.honesty }

// doneClaim 一處「已…動詞」與它的前後文.
type doneClaim struct {
	pre, verb, post, prevClause string
	// onBehalf 連接詞是幫／為／替；recordVerb 動詞屬記錄類.
	onBehalf, recordVerb bool
	// advice 「已」和動詞之間是建議語氣. noun 動詞前是「的」，當名詞用（你已送出的修改）. vague 「改好了」但看不出改的是不是紀錄.
	advice, noun, vague bool
}

// exempt [F1225-04] 這一處是不是引用或敘述而非宣稱；替使用者做的事只剩假設與「得／裡／中」能豁免.
func (c *doneClaim) exempt() bool {
	if condRe.MatchString(c.pre) || strings.HasPrefix(c.post, "的話") {
		return true
	}
	if slices.ContainsFunc([]string{"得", "裡", "裏", "中"}, func(p string) bool { return strings.HasPrefix(c.post, p) }) {
		return true
	}
	return !c.onBehalf && (c.advice || c.aboutOthers() || c.quotesRecords())
}

// lifeVerbs 使用者對自己的生活會做的事；更新、修改、刪除只有紀錄才有，主詞是誰都是宣稱.
var lifeVerbs = []string{"調整", "改成", "改為"}

// fixedVerbs fixedUpRe 的動詞.
var fixedVerbs = []string{"改好", "換好", "換成"}

// userSubject 主詞是使用者自己，或在問使用者做了沒.
func (c *doneClaim) userSubject() bool {
	return userActsRe.MatchString(c.pre) || strings.ContainsAny(c.pre, "你您") && userAskedRe.MatchString(c.post)
}

// habitSubject 主詞是使用者的飲食或運動，而且沒有指某一天、某一筆.
func (c *doneClaim) habitSubject() bool {
	return strings.ContainsAny(c.pre, "你您") && recordedRe.MatchString(c.pre) && !oneRecordRe.MatchString(c.pre)
}

// userActs 句子講的是使用者自己做的事.
func (c *doneClaim) userActs() bool {
	if strings.Contains(c.pre, "客人") || strings.Contains(c.pre, "使用者") {
		return true
	}
	lifeObject := lifeObjRe.MatchString(c.post) && !storedNounRe.MatchString(c.post)
	if !c.recordVerb && !c.noun && !lifeObject && (!slices.Contains(lifeVerbs, c.verb) || amountRe.MatchString(c.post)) {
		return false
	}
	return c.userSubject()
}

// aboutOthers 主詞是使用者、第三方，或講的是生活行為.
func (c *doneClaim) aboutOthers() bool {
	if c.userActs() || thirdPartyRe.MatchString(c.pre) {
		return true
	}
	if !slices.Contains(lifeVerbs, c.verb) || storedNounRe.MatchString(c.pre) || amountRe.MatchString(c.post) {
		return false
	}
	// 作息與習慣沒有紀錄可改；運動、飲食、份量有，要是在講使用者自己的習慣才放行.
	return routineRe.MatchString(c.pre) && !asPerRe.MatchString(c.pre) || c.habitSubject() && habitRe.MatchString(c.post)
}

// unsure 主詞與動詞像在講使用者自己的生活，改成的東西卻也可能是紀錄（兩碗飯、每餐 500 大卡、豆漿少糖）.
// 刪掉會吃掉稱讚，照送又可能是假的「已改」：原句留下，附上怎麼改紀錄.
func (c *doneClaim) unsure() bool {
	if c.vague {
		return true
	}
	if c.recordVerb || c.onBehalf || !slices.Contains(lifeVerbs, c.verb) ||
		storedNounRe.MatchString(c.pre) || kcalAmountRe.MatchString(c.post) {
		return false
	}
	return c.userSubject() || c.habitSubject() && habitEndRe.MatchString(c.post) ||
		routineSpanRe.MatchString(c.pre) && !asPerRe.MatchString(c.pre)
}

// quotesRecords 引用既有紀錄，或「新增／加入」後面不是紀錄.
func (c *doneClaim) quotesRecords() bool {
	if !c.recordVerb {
		return strings.HasPrefix(c.post, "後")
	}
	if strings.HasPrefix(c.post, "的") {
		return true
	}
	if c.verb == "新增" || c.verb == "加入" {
		return !addObjectRe.MatchString(c.post)
	}
	if !strings.Contains(recordDataVerb, c.verb) {
		return false
	}
	if countQuoteRe.MatchString(c.post) {
		return true
	}
	if strings.Contains(c.post, "大卡的") {
		return false
	}
	if kcalQuoteRe.MatchString(c.post) &&
		(anchorRe.MatchString(c.pre) || anchorRe.MatchString(c.prevClause) || userSubjRe.MatchString(c.prevClause)) {
		return true
	}
	return anchorRe.MatchString(c.pre) && numStartRe.MatchString(c.post)
}

// judgeFixed fixedUpRe 命中的一處：「已幫您改好了」「午餐已經改好了」「已經把午餐改好了」是宣稱；
// 「你的姿勢已經改好了」「藥已經換成新的」「晚餐已換成沙拉」在講生活（life）；其餘看不出改了什麼（vague），留著加說明.
func judgeFixed(n string, m []int) (life, vague bool) {
	pre, gap, verb, post := n[:m[0]], n[m[0]:m[2]], n[m[2]:m[3]], n[m[3]:]
	switch {
	case fixedForRe.MatchString(gap):
		return false, fixedNotRe.MatchString(gap)
	case verb == "換成" || !fixedEndRe.MatchString(post):
		return true, false
	case fixedNounRe.MatchString(pre) || fixedNounRe.MatchString(gap):
		return false, false
	case fixedLifeRe.MatchString(pre), strings.ContainsAny(pre, "你您") && !recordNounRe.MatchString(pre+gap):
		return true, false
	}
	return false, true
}

func fixedUp(n string) [][]int {
	return slices.DeleteFunc(fixedUpRe.FindAllStringSubmatchIndex(n, -1), func(m []int) bool {
		life, _ := judgeFixed(n, m)
		return life
	})
}

// judgeDone 判定子句裡的「已…動詞」：先看修改類；都不是宣稱時再看記錄類，免得前者的豁免把同一句的「已記錄」一起放行.
func judgeDone(n, prevN string, estimate bool) claimVerdict {
	edits := append(doneEditRe.FindAllStringSubmatchIndex(n, -1), fixedUp(n)...)
	edit := judgeVerbs(n, prevN, edits, false, estimate)
	if edit.claim() {
		return edit
	}
	// 同一個「已」只算一次：「已經改成每天記錄」講的是改成，不是已記錄；「已調整並記錄」是兩件事.
	records := slices.DeleteFunc(doneDataRe.FindAllStringSubmatchIndex(n, -1), func(r []int) bool {
		return !strings.Contains(n[r[0]:r[2]], "並") && slices.ContainsFunc(edits, func(e []int) bool { return e[0] == r[0] })
	})
	if record := judgeVerbs(n, prevN, records, true, estimate); record.claim() {
		return record
	}
	return edit
}

// judgeVerbs 逐處判定一類動詞；matches 是它們在子句裡的位置.
func judgeVerbs(n, prevN string, matches [][]int, isRecord, estimate bool) claimVerdict {
	var v claimVerdict
	for _, m := range matches {
		gap := n[m[0]+len("已") : m[2]]
		c := doneClaim{
			pre: n[:m[0]], verb: n[m[2]:m[3]], post: n[m[3]:], prevClause: prevN,
			onBehalf: strings.ContainsAny(gap, "幫為替"), recordVerb: isRecord,
			advice: adviceGapRe.MatchString(gap), noun: strings.HasSuffix(gap, "的") && !strings.ContainsAny(gap, "你您照按依"),
		}
		if slices.Contains(fixedVerbs, c.verb) {
			_, c.vague = judgeFixed(n, m)
		}
		switch {
		case c.exempt():
		case !isRecord && (estimate || c.unsure()):
			v.estimate = true
		default:
			return claimVerdict{record: isRecord, edit: !isRecord}
		}
	}
	return v
}

// judgeListed 判定不靠「已」的列舉句型.
func judgeListed(n string, estimate bool) claimVerdict {
	record, edit := matchesAny(recordClaimPatterns, n), matchesAny(editClaimPatterns, n)
	switch {
	case edit && estimate:
		return claimVerdict{estimate: true}
	case record || edit:
		return claimVerdict{record: record, edit: !record}
	}
	return claimVerdict{}
}

// judgeClause 判定一個子句；n、prevN、sentence 都是判斷用副本.
func judgeClause(n, prevN, sentence string) claimVerdict {
	// 確認按鈕與編造指令看原樣，之後的規則才遮掉引號裡的轉述.
	if isQAHonestyClaim(n) {
		return claimVerdict{honesty: true}
	}
	if fabricatedCommandRe.MatchString(n) {
		return claimVerdict{edit: true}
	}
	n = quotedDoneRe.ReplaceAllString(n, "「」")
	if englishClaimRe.MatchString(n) || finishedRe.MatchString(n) || (rememberedRe.MatchString(n) && rememberedObj.MatchString(n)) {
		return claimVerdict{record: true}
	}
	estimate := isReestimate(sentence) && estimateRe.MatchString(sentence)
	done := judgeDone(n, prevN, estimate)
	if done.claim() {
		return done
	}
	if listed := judgeListed(n, estimate); listed.claim() || listed.estimate {
		return listed
	}
	return done
}

// splitClauses 依逗號、分號與「但／不過」前切開；數字中的逗號、括號與引號內不切.
func splitClauses(s string) []string {
	var out []string
	start, depth := 0, 0
	for i, r := range s {
		switch {
		case strings.ContainsRune("（(「『【", r):
			depth++
		case strings.ContainsRune("）)」』】", r):
			depth = max(depth-1, 0)
		case depth > 0:
		case r == '，' || r == '；' || r == ';' || (r == ',' && !betweenDigits(s, i)):
			end := i + utf8.RuneLen(r)
			out = append(out, s[start:end])
			start = end
		case i > start && (strings.HasPrefix(s[i:], "但") || strings.HasPrefix(s[i:], "不過")):
			out = append(out, s[start:i])
			start = i
		}
	}
	return append(out, s[start:])
}

// betweenDigits s[i] 這個半形逗號是不是夾在兩個數字中間.
func betweenDigits(s string, i int) bool {
	isDigit := func(j int) bool { return j >= 0 && j < len(s) && s[j] >= '0' && s[j] <= '9' }
	return isDigit(i-1) && isDigit(i+1)
}

// bracketClauses 一個括號段裡面的子句.
func bracketClauses(segment string) []string {
	return splitClauses(strings.Trim(segment, "（()）"))
}

// sentenceVerdict [F1225-01] 整句裡任一子句或括號段的宣稱種類；保留的重新估算也算提到修改.
func sentenceVerdict(sentence string) claimVerdict {
	var all claimVerdict
	add := func(v claimVerdict) {
		all.record = all.record || v.record
		all.edit = all.edit || v.edit || v.estimate
	}
	folded, prevN := foldForMatch(sentence), ""
	for _, c := range splitClauses(strings.TrimRight(sentence, "。！？!?\n")) {
		n := foldClause(c)
		add(judgeClause(n, prevN, folded))
		prevN = n
	}
	for _, segment := range parenRe.FindAllString(sentence, -1) {
		for _, c := range bracketClauses(segment) {
			n := foldClause(c)
			add(judgeClause(n, "", n))
		}
	}
	return all
}

// isRecordClaim 這一句是不是「已替使用者記錄」的宣稱.
func isRecordClaim(sentence string) bool {
	return sentenceVerdict(sentence).record
}

// isEditClaim [F32-44] 這一句是不是提到已修改紀錄或統計、或編造的指令.
func isEditClaim(sentence string) bool {
	return sentenceVerdict(sentence).edit
}

func matchesAny(patterns []*regexp.Regexp, s string) bool {
	for _, re := range patterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// splitSentences 依 。！？!? 與換行切句，標點與換行留在該句尾.
func splitSentences(text string) []string {
	var out []string
	start := 0
	for i, r := range text {
		switch r {
		case '。', '！', '？', '!', '?', '\n':
			end := i + utf8.RuneLen(r)
			out = append(out, text[start:end])
			start = end
		}
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// claimTally 一則回覆要補哪些說明.
type claimTally struct {
	record, edit, honesty, keptEdit bool
}

// drop 記下一處被刪掉的宣稱種類.
func (t *claimTally) drop(v claimVerdict) {
	t.record = t.record || v.record
	t.edit = t.edit || v.edit
	t.honesty = t.honesty || v.honesty
}

// dropBracketedClaims [F1225-06] 括號段裡的宣稱只拿掉那個括號段；含安全詞的括號段留給子句層.
func dropBracketedClaims(s string, t *claimTally) string {
	return parenRe.ReplaceAllStringFunc(s, func(segment string) string {
		if safetyRe.MatchString(foldForMatch(segment)) {
			return segment
		}
		out := segment
		for _, c := range bracketClauses(segment) {
			n := foldClause(c)
			if v := judgeClause(n, "", n); v.claim() {
				t.drop(v)
				out = ""
			}
		}
		return out
	})
}

// isBareTopic 前一子句整個只是主題（今天的紀錄與統計、你的午餐）.
func isBareTopic(n string) bool {
	return utf8.RuneCountInString(n) <= 12 && (recordObject.MatchString(n) || mealTopicRe.MatchString(n)) &&
		!strings.ContainsFunc(n, unicode.IsDigit)
}

// dropClaimClauses [F1225-03] 回傳 body 裡要留下的子句；sentence 是整句的判斷用副本.
func dropClaimClauses(body, sentence string, t *claimTally) []string {
	var kept []string
	prevN, afterDrop := "", false
	for _, c := range splitClauses(body) {
		n := foldClause(c)
		v := judgeClause(n, prevN, sentence)
		prev := prevN
		prevN = n
		t.keptEdit = t.keptEdit || (v.estimate && keepNoticeRe.MatchString(n))
		// [F1225-05] 宣稱和安全詞分不開：保留原子句，只補誠實說明.
		stuck := v.claim() && safetyRe.MatchString(n)
		if v.claim() && !stuck {
			t.drop(v)
			// 「今天的紀錄與統計，已更新」：前一子句只是主題，一起刪.
			if !afterDrop && len(kept) > 0 && strings.HasPrefix(n, "已") && isBareTopic(prev) {
				kept = kept[:len(kept)-1]
			}
			afterDrop = true
			continue
		}
		t.honesty = t.honesty || stuck
		if afterDrop {
			c = leadConnRe.ReplaceAllString(c, "")
			afterDrop = false
		}
		kept = append(kept, c)
	}
	return kept
}

// scrubSentence 拿掉句中的宣稱；removed 為 false 時 out 就是原句.
func scrubSentence(s string, t *claimTally) (out string, removed bool) {
	stripped := dropBracketedClaims(s, t)
	body := strings.TrimRight(stripped, "。！？!?\n")
	joined := strings.Join(dropClaimClauses(body, foldForMatch(stripped), t), "")
	if joined == body {
		return stripped, stripped != s
	}
	rest := strings.TrimRight(joined, "，,；; ")
	if ackRe.MatchString(rest) {
		return "", true
	}
	return rest + stripped[len(body):], true
}

// filterSentence 整句是謊稱且沒有安全詞就整句刪，否則有宣稱才進子句層.
func filterSentence(s string, t *claimTally) (out string, removed bool) {
	n := foldForMatch(s)
	honesty, command := isQAHonestyClaim(n), fabricatedCommandRe.MatchString(n)
	safe := safetyRe.MatchString(n)
	switch {
	case honesty && !safe:
		t.honesty = true
		return "", true
	case command && !safe:
		t.edit = true
		return "", true
	case !honesty && !command && !isRecordClaim(s) && !isEditClaim(s):
		return s, false
	}
	out, removed = scrubSentence(s, t)
	// 謊稱跨過子句切點而沒刪到任何字：原句留下，補誠實說明.
	t.honesty = t.honesty || (!removed && (honesty || command))
	return out, removed
}

// filterRecordClaims [F32-07] 拿掉假宣稱、保留其餘；有刪過就補一行指引（剩餘文字已含則不重複）.
// [F1225-08] 回傳過濾後文字與有刪除的句數；只有句數，不回傳被刪的文字，避免進 log.
// [F33-29] 保留的重新估算含「已更新／修正為…」時回覆末尾補一次 editClaimNotice（冪等：已有就不重複）.
func filterRecordClaims(text string) (filtered string, removed int) {
	var kept strings.Builder
	var t claimTally
	for _, s := range splitSentences(text) {
		out, dropped := filterSentence(s, &t)
		if dropped {
			removed++
		}
		kept.WriteString(out)
	}
	if removed == 0 {
		switch {
		case t.honesty:
			return appendNotices(strings.TrimRight(text, " \n"), false, false, true), 0
		case t.keptEdit && !strings.Contains(text, editClaimNotice):
			return strings.TrimRight(text, " \n") + "\n" + editClaimNotice, 0
		}
		return text, 0
	}
	edit := (t.edit || t.keptEdit) && !t.honesty // [F34-02] qaHonestyNotice 涵蓋 editClaimNotice，不附兩條互相矛盾的結尾.
	return appendNotices(strings.TrimSpace(kept.String()), t.record, edit, t.honesty), removed
}

// appendNotices 依序補上各類說明（記錄、修改、誠實），剩餘文字已含就不重複.
func appendNotices(rest string, record, edit, honesty bool) string {
	for _, n := range []struct {
		hit    bool
		notice string
	}{{record, recordClaimNotice}, {edit, editClaimNotice}, {honesty, qaHonestyNotice}} {
		if !n.hit || strings.Contains(rest, n.notice) {
			continue
		}
		if rest == "" {
			rest = n.notice
		} else {
			rest += "\n" + n.notice
		}
	}
	return rest
}
