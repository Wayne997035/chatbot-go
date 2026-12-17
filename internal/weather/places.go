package weather

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// FindPlaces [F1215-60][F1215-61] 句中的官方鄉鎮名（去重、依出現順序）；onlyPlaces = 句子只由地名與分隔字組成且至少一個地名.
// candidates 是天氣資料庫的全部縣市鄉鎮（FindAllDistricts）. 路由（只有地名直接回天氣）與問答（問到的地點帶進天氣背景）共用.
func FindPlaces(text string, candidates []DistrictEntry) ([]PlaceMatch, bool) {
	tokens, only := scanPlaces(text, candidates)
	return distinctPlaces(tokens), only
}

// placeListSeparators [F1215-60] 只有地名的訊息裡，地名之間允許出現的字（「士林 內湖」「士林、內湖」「士林跟內湖」）.
const placeListSeparators = " 　、,，/／跟和與与及"

// PlaceMatch 句中找到的一個官方地名寫法，與它對得上的鄉鎮（同名鄉鎮在不同縣市時有多筆）.
type PlaceMatch struct {
	Name    string
	Entries []DistrictEntry
}

// aliasIndex 每種寫法對得上的鄉鎮，與最長寫法的字數.
func aliasIndex(candidates []DistrictEntry) (byAlias map[string][]DistrictEntry, longest int) {
	byAlias = make(map[string][]DistrictEntry)
	for _, c := range candidates {
		for _, a := range PlaceAliases(c) {
			if !hasEntry(byAlias[a], c) {
				byAlias[a] = append(byAlias[a], c)
			}
			longest = max(longest, utf8.RuneCountInString(a))
		}
	}
	return byAlias, longest
}

// scanPlaces [F1215-60] 句中的官方鄉鎮名（依出現順序）.
// onlyPlaces = 句子只由地名與 placeListSeparators 組成，且至少一個地名.
func scanPlaces(text string, candidates []DistrictEntry) (tokens []PlaceMatch, onlyPlaces bool) {
	byAlias, longest := aliasIndex(candidates)
	rs := []rune(NormalizePlace(text))
	// 整句一起切（不從左貪心）：「獅潭和平鎮」要切成 獅潭 /和/ 平鎮，而不是先吃掉「和平」剩一個「鎮」.
	// cost[i] = 前 i 字裡沒被地名或分隔字涵蓋的字數（越少越好）；同分取地名數少的（偏好較長的全名：「台北士林」一個，不拆成兩個）.
	const inf = 1 << 30
	n := len(rs)
	cost, count := make([]int, n+1), make([]int, n+1)
	type back struct {
		from int
		tok  *PlaceMatch
	}
	backs := make([]back, n+1)
	for i := 1; i <= n; i++ {
		cost[i] = inf
	}
	relax := func(j, c, k int, b back) {
		if c < cost[j] || c == cost[j] && k < count[j] {
			cost[j], count[j], backs[j] = c, k, b
		}
	}
	for i := 0; i < n; i++ {
		if cost[i] == inf {
			continue
		}
		for l := 2; l <= min(longest, n-i); l++ {
			if es, ok := byAlias[string(rs[i:i+l])]; ok {
				relax(i+l, cost[i], count[i]+1, back{from: i, tok: &PlaceMatch{Name: string(rs[i : i+l]), Entries: es}})
			}
		}
		extra := 1
		if strings.ContainsRune(placeListSeparators, rs[i]) {
			extra = 0
		}
		relax(i+1, cost[i]+extra, count[i], back{from: i})
	}
	for j := n; j > 0; j = backs[j].from {
		if backs[j].tok != nil {
			tokens = append(tokens, *backs[j].tok)
		}
	}
	slices.Reverse(tokens)
	return tokens, cost[n] == 0 && len(tokens) > 0
}

func hasEntry(es []DistrictEntry, c DistrictEntry) bool {
	for _, e := range es {
		if e.City == c.City && e.District == c.District {
			return true
		}
	}
	return false
}

// distinctPlaces 去掉重複的寫法（「士林 士林區」算一個地方）.
func distinctPlaces(tokens []PlaceMatch) []PlaceMatch {
	var out []PlaceMatch
	for _, t := range tokens {
		dup := false
		for _, o := range out {
			if sameEntries(o.Entries, t.Entries) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, t)
		}
	}
	return out
}

func sameEntries(a, b []DistrictEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for _, e := range a {
		if !hasEntry(b, e) {
			return false
		}
	}
	return true
}

// NarrowToCommonCity [F1215-61] 多個地名都只在同一個縣市有（「大安跟信義」都在台北市）→ 每個地名只留那個縣市；
// 沒有共同縣市或共同縣市不只一個（「中山跟信義」台北、基隆都有）→ 照舊全留.
func NarrowToCommonCity(tokens []PlaceMatch) []PlaceMatch {
	var common map[string]bool
	for _, t := range tokens {
		cities := make(map[string]bool)
		for _, e := range t.Entries {
			cities[NormalizePlace(e.City)] = true
		}
		if common == nil {
			common = cities
			continue
		}
		for c := range common {
			if !cities[c] {
				delete(common, c)
			}
		}
	}
	if len(common) != 1 {
		return tokens
	}
	out := make([]PlaceMatch, 0, len(tokens))
	for _, t := range tokens {
		var kept []DistrictEntry
		for _, e := range t.Entries {
			if common[NormalizePlace(e.City)] {
				kept = append(kept, e)
			}
		}
		out = append(out, PlaceMatch{Name: t.Name, Entries: kept})
	}
	return out
}
