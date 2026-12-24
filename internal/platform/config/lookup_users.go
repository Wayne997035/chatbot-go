package config

import (
	"log/slog"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxLookupUserIDRunes [F1209-12] 單一 userId 的字數上限（資源上限，不是格式規定）.
const maxLookupUserIDRunes = 64

// lineUserIDShape [F1209-12] LINE userId 的常見形狀 U + 32 位小寫 hex.
// 出處是第三方文件（developer.8x8.com / braze.com），LINE 官方只給範例 → 格式未驗證，所以不符只計數警告、不丟棄.
var lineUserIDShape = regexp.MustCompile(`^U[0-9a-f]{32}$`)

// SplitUserIDs [F1209-12] 把逗號分隔的白名單拆成 userId 清單：去空白、略空項、去重保首次、保留大小寫
// （NEVER 用 SplitList，它會小寫化，破壞 LINE userId 的大寫 U）；
// 含空白 / 控制字元或超過 64 字的項目丟棄. 空字串回 nil（= 沒有人能用）.
func SplitUserIDs(value string) []string {
	ids, _, _ := splitUserIDs(value)
	return ids
}

// splitUserIDs 同 SplitUserIDs，另回丟棄數與「保留但形狀不符」的數量（只給 log 計數，內容不外流）.
func splitUserIDs(value string) (ids []string, dropped, oddShape int) {
	seen := map[string]bool{}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !validUserIDText(part) {
			dropped++
			continue
		}
		if seen[part] {
			continue
		}
		seen[part] = true
		if !lineUserIDShape.MatchString(part) {
			oddShape++
		}
		ids = append(ids, part)
	}
	return ids, dropped, oddShape
}

// validUserIDText 不含任何空白或控制字元、且不超過 maxLookupUserIDRunes 字.
func validUserIDText(s string) bool {
	if utf8.RuneCountInString(s) > maxLookupUserIDRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// sanitizeLookupUsers [F1209-12a] 在 sanitizeAI 之後驗證兩份 userId 清單（查紀錄白名單、[F1227-15] 上網查站主）.
func sanitizeLookupUsers(c *Config) {
	sanitizeUserIDList("ai.lookup_user_ids", &c.AI.LookupUserIDs)
	sanitizeUserIDList("ai.search_owner_user_ids", &c.AI.SearchOwnerUserIDs)
}

// sanitizeUserIDList 把清單正規化回字串，被丟棄的項目與形狀不符的項目各只 warn 數量（userId 屬於使用者，不進 log）.
func sanitizeUserIDList(field string, value *string) {
	ids, dropped, oddShape := splitUserIDs(*value)
	if dropped > 0 {
		slog.Warn("invalid AI user ids dropped", "field", field, "dropped", dropped)
	}
	if oddShape > 0 {
		slog.Warn("AI user ids not in the usual LINE userId shape, kept", "field", field, "count", oddShape)
	}
	*value = strings.Join(ids, ",")
}
