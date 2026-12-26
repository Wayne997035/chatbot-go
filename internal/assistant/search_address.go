package assistant

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 上網查的答案不留網址：程式會附真正的來源，模型寫的網址（可能照抄網頁裡的釣魚網址）整串拿掉.

const (
	// urlLabel 網域的一節；urlTail 網址其餘的字. 全形英數和半形一樣會被當成網址看.
	urlLabel = `[A-Za-z0-9\x{FF21}-\x{FF3A}\x{FF41}-\x{FF5A}\x{FF10}-\x{FF19}-]`
	urlTail  = `[\x21-\x7E／．\x{FF21}-\x{FF3A}\x{FF41}-\x{FF5A}\x{FF10}-\x{FF19}]*`
	// urlEnding 常見的網域結尾.
	urlEnding = `(?i:com|net|org|edu|gov|info|biz|xyz|top|app|dev|shop|store|site|website|online|club|vip|link|click|live|life|icu|cyou|` +
		`work|page|space|fun|pro|asia|cloud|today|buzz|io|co|cc|tv|me|ly|gg|ai|to|tw|cn|hk|jp|kr|sg|ru|uk|eu|us|au|nz|ca|de|fr)\b`
	// hostChar 主機的一個字，含各國文字.
	hostChar = `[\p{L}\p{N}-]`
)

var (
	// markdownLinkRe [字](網址)；只留下「字」.
	markdownLinkRe = regexp.MustCompile(`\[([^\[\]\n]*)\]\([\x21-\x27\x2A-\x7E](?:[^\s()]|\([^\s()]*\))*(?:\s+"[^"\n]*")?\)`)
	// urlRe 文字裡會被點開的寫法. 第一組是協定或 www.，後面到哪裡結束由 addressLen 判斷；
	// 其餘是常見網域結尾、帶路徑／埠／查詢的網域、IP. 認到常見結尾之後，同一串主機剩下的部分（evil.com.zzz、evil.com-login.zzz）也一起拿掉.
	urlRe = regexp.MustCompile(`((?i:[a-z][a-z0-9+-]{1,20})[:：][/／]{2}|(?:\b(?i:www)|[ｗＷ]{3})[.．])|` +
		`(?:` + urlLabel + `+[.．])+` +
		urlEnding + `(?:[.．]?` + urlLabel + `+)*` +
		`(?:[.]?(?:[/／?#:]|：\d{2,5}[/／])` + urlTail + `)?|` +
		`(?:` + urlLabel + `+[.．])+` +
		`(?:[A-Za-z]{2,}|xn--[A-Za-z0-9-]+|[\x{FF41}-\x{FF5A}\x{FF21}-\x{FF3A}]{2,})` +
		`[.]?(?:[/／]|[:：]\d{2,5}|\?\w+=|#\w)` + urlTail + `|` +
		`(?:[/／]{2})?(?:\b\d{1,3}(?:\.\d{1,3}){3}\b|\[[0-9A-Fa-f:.]*::[0-9A-Fa-f:.]*\])(?::\d+)?(?:/` + urlTail + `)?`)
	// fileNameRe 「Node.js/Express」「config.yaml/json」是檔名與技術名稱，不是網域.
	fileNameRe = regexp.MustCompile(`^(?:[A-Za-z0-9-]+\.)+(?:js|json|ya?ml|txt|csv|pdf|html)/`)

	urlTailRe = regexp.MustCompile(`^` + urlTail)
	// asciiHostRe 只有英數、已經完整的主機：後面接中文時，中文是句子不是主機.
	asciiHostRe = regexp.MustCompile(`^` + urlLabel + `+(?:[.．]` + urlLabel + `+)+[.．]?$`)
	// moreHostRe 完整的英數主機後面緊接中文、最後又回到常見結尾或帶路徑的結尾：整串還是同一個主機（abc.com測試.net）.
	moreHostRe = regexp.MustCompile(`^` + hostChar + `+(?:[.．]` + hostChar + `+)*[.．]` +
		`(?:` + urlEnding + `|[A-Za-z][A-Za-z0-9-]+(?:[/／]|[:：]\d{2,5}))`)
	// asciiEndRe 夾著各國文字、結尾是英數的主機；hanEndRe 結尾也是各國文字的主機，最後一節另外看.
	asciiEndRe = regexp.MustCompile(`^(?:` + hostChar + `+[.．])+[A-Za-z][A-Za-z0-9-]+`)
	hanEndRe   = regexp.MustCompile(`^((?:` + hostChar + `+[.．])+)(` + hostChar + `+)`)
	// hanEndingRe 中文的網域結尾：最後一節後面緊接句子時，切在結尾之後（例子.台灣然後…）.
	hanEndingRe = regexp.MustCompile(`^(?:台灣|台湾|中國|中国|香港|澳門|澳门|新加坡|公司|公益|政务|组织机构|机构|集团|企业|中文网|网络|网址|网站|在线|商城|商店|信息|新闻|健康|游戏|购物|世界)`)
	// hanPathRe 中文結尾的主機，路徑也常是中文；widePortRe 全形冒號加埠（「：2026年開打」是句子）.
	hanPathRe  = regexp.MustCompile(`^[/／][\p{Han}\x21-\x7E]*`)
	widePortRe = regexp.MustCompile(`^：\d{2,5}(?:$|[^\p{L}\p{N}])`)
)

// stripURLs [F1227-21] 移除所有網址；因此變空的行一併去掉.
func stripURLs(s string) string {
	var kept []string
	for _, line := range strings.Split(dropHidden(s), "\n") {
		stripped := stripAddresses(markdownLinkRe.ReplaceAllString(line, "$1"))
		if stripped != line {
			stripped = strings.TrimRight(stripped, " ")
			if strings.TrimSpace(stripped) == "" {
				continue
			}
		}
		kept = append(kept, stripped)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// stripAddresses 拿掉一行裡的網址.
func stripAddresses(line string) string {
	var out strings.Builder
	for {
		loc := urlRe.FindStringSubmatchIndex(line)
		if loc == nil {
			out.WriteString(line)
			return out.String()
		}
		end := loc[1]
		if loc[2] >= 0 {
			end += addressLen(line[end:])
		}
		out.WriteString(line[:loc[0]])
		if m := line[loc[0]:end]; fileNameRe.MatchString(m) {
			out.WriteString(m)
		}
		line = line[end:]
	}
}

// addressLen 協定或 www. 後面有多長屬於網址. 英數一路收到空白或中文為止；停在中文時再看那是主機的一部分還是接著的句子.
func addressLen(s string) int {
	end := len(urlTailRe.FindString(s))
	run := s[:end]
	if strings.ContainsAny(run, "/／?#") { // 已經到路徑，主機早就結束.
		return end
	}
	start := strings.LastIndexByte(run, '@') + 1 // 帳號密碼不是主機.
	next, _ := utf8.DecodeRuneInString(s[end:])
	if !unicode.IsLetter(next) && !unicode.IsDigit(next) {
		return withTail(s, end)
	}
	if unicode.Is(unicode.Han, next) && (strings.Contains(run[start:], ":") || asciiHostRe.MatchString(run[start:])) {
		return end + hostAfter(s[end:], strings.HasSuffix(run, ".") || strings.HasSuffix(run, "．"))
	}
	if m := asciiEndRe.FindString(s[start:]); m != "" {
		return withTail(s, start+len(m))
	}
	m := hanEndRe.FindStringSubmatch(s[start:])
	if m == nil {
		return end
	}
	last := m[2]
	if known := hanEndingRe.FindString(last); known != "" {
		last = known
	}
	return withPath(s, start+len(m[1])+len(last))
}

// hostAfter 完整的英數主機後面的中文有多長還算主機；0 = 是接著的句子. dotted 中文前面是句點（example.台灣）.
func hostAfter(s string, dotted bool) int {
	if m := moreHostRe.FindString(s); m != "" {
		return withTail(s, len(m))
	}
	known := ""
	if dotted {
		known = hanEndingRe.FindString(s)
	}
	if next, _ := utf8.DecodeRuneInString(s[len(known):]); known == "" || unicode.Is(unicode.Han, next) {
		return 0
	}
	return withPath(s, len(known))
}

// withPath 中文結尾的主機到 end 為止，路徑也收中文.
func withPath(s string, end int) int {
	return withTail(s, end+len(hanPathRe.FindString(s[end:])))
}

// withTail 主機到 end 為止，再收埠、路徑與同一串剩下的英數.
func withTail(s string, end int) int {
	if widePortRe.MatchString(s[end:]) {
		end += len("：")
	}
	return end + len(urlTailRe.FindString(s[end:]))
}
