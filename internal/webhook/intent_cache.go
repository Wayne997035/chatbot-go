package webhook

import (
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/intent"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"time"
)

// 同句分類快取 [F1204-07]：同一句話（去頭尾空白後逐字相同）24 小時內只問一次分類 AI；命中不叫 AI、不扣每日額度.
//
// 隱私與正確性規則（TestClassifyCache 逐條鎖住）：
//   - 鍵 = SHA-256(去頭尾空白的原文)，不含 userID（同一句話對任何人分類結果相同，也不會洩漏誰說了什麼）.
//   - 值 = 驗證過的分類契約 JSON（意圖、信心、alt、also_ask、args）[F1207-04]；args 可能含原文子字串
//     （weather_query.place、add_to_meal.food，經 Parse 驗證只要求是原文子字串、各 ≤50 字，短句時可能等於整句原文），不含 userID；命中時重新過 intent.Parse，壞值當沒命中.
//   - update_profile 的結果不入快取（args 帶身體數字）；[F1208-89] args 任一值含數字字元也不入快取；失敗不快取；上一輪助理提議改紀錄的肯定短句（旗標為真）不查也不存（分類取決於對話）.
//   - Redis nil 或出錯 = 不快取，直接問 AI（沿用 nutrition/estcache.go 的降級做法）.
const (
	// [F1209-11] v1→v2：舊 prompt 的分類結果（規則 6 低信心句）不得被新 prompt 的部署讀回；舊鍵自然過期.
	// [F1221-15] v2→v3：舊版沒有日期範圍，舊快取的「內湖明天天氣」會回沒有日期的 weather_query，走今天卡而不是一週分析.
	// [F1223-25] v3→v4：舊快取的 ask_question 會在 24 小時內蓋掉新意圖 quake_query.
	intentCachePrefix = "intentcls:v4:"
	intentCacheTTL    = 24 * time.Hour
	// intentCacheTimeout 單次 Redis 往返上限：Redis 慢或黑洞時不拖住整則訊息（分類階段本身只有幾秒預算）.
	intentCacheTimeout = 300 * time.Millisecond
)

// intentCacheKey 只去頭尾空白後取 SHA-256（不轉小寫、不壓空白）；不含 userID.
// [F1207-03] 鍵與命中時的 intent.Parse 重驗用同一份原文：args 必須是原文的精確子字串，
// 鍵若比重驗寬（大小寫、連續空白），不同寫法會共用一格、命中卻驗不過、互相覆寫.
func intentCacheKey(text string) string {
	norm := strings.TrimSpace(text)
	sum := sha256.Sum256([]byte(norm))
	return intentCachePrefix + hex.EncodeToString(sum[:])
}

// cachableIntent 這個分類結果可不可以進快取.
// [F1207-07][F1208-89] 決策 9843a45c：args 任一值含數字字元（阿拉伯、全形、中文）也不入快取；讀寫兩端都經過這裡，舊值命中也拒.
func cachableIntent(res *intent.Decision) bool {
	return res.Intent != intent.UpdateProfile && !argsHaveNumeral(res.Args)
}

// argsHaveNumeral [F1208-89] args 任一值含數字字元 = true（身體數值不論怎麼寫都帶數字，不再維護列舉）.
func argsHaveNumeral(args map[string]string) bool {
	for _, v := range args {
		if fitness.HasNumeral(v) {
			return true
		}
	}
	return false
}

// encodeIntentCache 分類契約的 JSON（和模型輸出同形，所以讀回來可以直接用 intent.Parse 重新驗證）.
func encodeIntentCache(res *intent.Decision) ([]byte, error) {
	args := res.Args
	if args == nil {
		args = map[string]string{}
	}
	return json.Marshal(map[string]any{
		"intent": res.Intent, "confidence": res.Confidence, "alt": res.Alt, "also_ask": res.AlsoAsk, "args": args,
	})
}

// lookupIntentCache 查快取；沒有 Redis、Redis 出錯、值壞掉都回 miss（只記失敗類別，不記原文或鍵）.
func (h *WebhookHandler) lookupIntentCache(ctx context.Context, text string) (intent.Decision, bool) {
	// [F1208-92] 決策 cbf13ec3：整句守門拆掉；args 含數字字元的值由 cachableIntent 在讀寫兩端拒絕（原文帶身體數值的句子只剩無數字的片段能進快取）.
	if h.limiter == nil {
		return intent.Decision{}, false
	}
	cctx, cancel := context.WithTimeout(ctx, intentCacheTimeout)
	defer cancel()
	raw, err := h.limiter.Get(cctx, intentCacheKey(text)).Result()
	if err != nil {
		return intent.Decision{}, false // redis.Nil = 沒命中；其他錯誤視同沒命中
	}
	res, ok := intent.Parse(raw, text)
	if !ok || !cachableIntent(&res) {
		slog.Warn("intent cache value rejected")
		return intent.Decision{}, false
	}
	return res, true
}

// storeIntentCache 存一筆驗證過的分類結果；失敗只記 debug（快取壞掉不影響回覆）.
func (h *WebhookHandler) storeIntentCache(ctx context.Context, text string, res *intent.Decision) {
	// [F1208-92] 同 lookupIntentCache：只看 args（cachableIntent）.
	if h.limiter == nil || !cachableIntent(res) {
		return
	}
	val, err := encodeIntentCache(res)
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, intentCacheTimeout)
	defer cancel()
	if err := h.limiter.Set(cctx, intentCacheKey(text), val, intentCacheTTL).Err(); err != nil {
		slog.Debug("intent cache write failed")
	}
}
