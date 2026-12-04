package fitness

// [F1203-46] 重訓評測語料（57 句）+ 測試內獨立 oracle + 比對器 compareCase + 離線測試。
// 這個檔沒有 build tag、不呼叫模型、不碰網路：CI 每次都跑。strength_live_eval_test.go（liveeval）讀同一張 corpus 表.
// 預期值只來自計算規則（每組 1 分鐘含休息、計時動作只算每組秒數 × 組數 × 左右、使用者寫的總時間優先），不是 production 或模型的輸出.

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// corpusKindReject 超過上限的句子：預期整份作廢（ok=false），不得有任何估算.
const corpusKindReject = "reject"

// 語料等級：gate 句每次都要對；soft 句只列 k/N.
const (
	tierGate = "gate"
	tierSoft = "soft"
)

// expEx 一個預期動作；eff 已含單邊 ×2，secPerSet 是每組秒數.
type expEx struct {
	name      string
	eff       int
	reps      int
	secPerSet int
	kg        float64
}

// corpusCase 一句語料的預期.
// checkKG=false 時重量不比；kgTol=0 用 0.1（磅換算的句子設 0.2）.
// alt 是第二種可接受的讀法（只有 C16 的 10x3 歧義用），altCalc 是該讀法的分鐘.
type corpusCase struct {
	id, text, kind string
	ex             []expEx
	checkKG        bool
	kgTol          float64
	calcMin        float64
	userTotal      float64
	finalMin       float64
	tier           string
	alt            []expEx
	altCalc        float64
}

func e(name string, eff, reps, sec int, kg float64) expEx {
	return expEx{name: name, eff: eff, reps: reps, secPerSet: sec, kg: kg}
}

// strengthCase 組一句重訓語料（userTotal=0 時 finalMin 必須等於 calcMin，由 offline 測試驗）.
func strengthCase(id, tier, text string, checkKG bool, calc, total, final float64, exs ...expEx) corpusCase {
	return corpusCase{id: id, text: text, kind: StrengthKindStrength, ex: exs, checkKG: checkKG, calcMin: calc, userTotal: total, finalMin: final, tier: tier}
}

// plainCase 非重訓句（none / other），一律 gate.
func plainCase(id, text, kind string) corpusCase {
	return corpusCase{id: id, text: text, kind: kind, tier: tierGate}
}

// rejectCase 超限句：ex 放「超限的動作」，離線層餵 production 必須被拒.
func rejectCase(id, text string, exs ...expEx) corpusCase {
	return corpusCase{id: id, text: text, kind: corpusKindReject, ex: exs, tier: tierGate}
}

// userSample user 在正式環境回報的原句全文（含開頭「昨天運動」）.
const userSample = "昨天運動\n\n五公斤兩個啞鈴 上舉過肩兩組10下 舉上去過肩再拉進下來上去三組 10下\n\n划船左右手跟兩組 10下\n\n棒式30秒撐住"

// strengthCorpus 57 句語料，單一真相：離線層與 liveeval 層共用.
// C28 與規格不同：規格寫 50 組，但單一動作組數上限是 maxExerciseSets=30（strength_ai.go:17），改成邊界值 30 組.
func strengthCorpus() []corpusCase {
	c16 := strengthCase("C16", tierSoft, "10x3 深蹲", false, 10, 0, 10, e("深蹲", 10, 3, 0, 0))
	c16.alt = []expEx{e("深蹲", 3, 10, 0, 0)}
	c16.altCalc = 3
	return []corpusCase{
		// A. user 原句與現行表格
		strengthCase("C01", tierGate, userSample, false, 9.5, 0, 9.5,
			e("上舉過肩", 2, 10, 0, 0), e("舉上去過肩", 3, 10, 0, 0), e("划船", 4, 10, 0, 0), e("棒式", 1, 0, 30, 0)),
		plainCase("C02", "看來運動不夠多", StrengthKindNone),
		plainCase("C03", "我是要你分析", StrengthKindNone),
		plainCase("C04", "我買了兩組沙發", StrengthKindNone),
		plainCase("C05", "跑了三組 每組400公尺間歇", StrengthKindOther),
		strengthCase("C06", tierGate, "深蹲 5組 每組12下 80公斤", true, 5, 0, 5, e("深蹲", 5, 12, 0, 80)),
		strengthCase("C07", tierGate, "Did 3 sets of 10 push-ups and a 45 second plank", true, 3.8, 0, 3.8,
			e("伏地挺身", 3, 10, 0, 0), e("棒式", 1, 0, 45, 0)),
		strengthCase("C08", tierGate, "棒式 90秒", true, 1.5, 0, 1.5, e("棒式", 1, 0, 90, 0)),
		strengthCase("C09", tierGate, "臥推 40公斤 8下 4組", true, 4, 0, 4, e("臥推", 4, 8, 0, 40)),
		strengthCase("C10", tierGate, "單手啞鈴划船 左右各3組 每組12下", false, 6, 0, 6, e("划船", 6, 12, 0, 0)),
		strengthCase("C11", tierGate, "硬舉 三組 每組五下 六十公斤", true, 3, 0, 3, e("硬舉", 3, 5, 0, 60)),
		strengthCase("C12", tierGate, "伏地挺身 20下", true, 1, 0, 1, e("伏地挺身", 1, 20, 0, 0)),
		strengthCase("C13", tierGate, "啞鈴深蹲 3組10下 共30分鐘", false, 3, 30, 30, e("深蹲", 3, 10, 0, 0)),
		strengthCase("C14", tierGate, "深蹲 3組10下 每組休息1分鐘", false, 3, 0, 3, e("深蹲", 3, 10, 0, 0)),
		// B. 組次寫法
		strengthCase("C15", tierGate, "3x10 深蹲 60kg", true, 3, 0, 3, e("深蹲", 3, 10, 0, 60)),
		c16,
		strengthCase("C17", tierGate, "深蹲 10下3組", false, 3, 0, 3, e("深蹲", 3, 10, 0, 0)),
		strengthCase("C18", tierGate, "深蹲 3組10下", false, 3, 0, 3, e("深蹲", 3, 10, 0, 0)),
		strengthCase("C19", tierGate, "深蹲 每組10下 共4組 20kg", true, 4, 0, 4, e("深蹲", 4, 10, 0, 20)),
		strengthCase("C20", tierGate, "深蹲 一組十下 二組八下", false, 3, 0, 3, e("深蹲", 1, 10, 0, 0), e("深蹲", 2, 8, 0, 0)),
		strengthCase("C21", tierGate, "臥推 三組 每組10下 40KG", true, 3, 0, 3, e("臥推", 3, 10, 0, 40)),
		strengthCase("C22", tierGate, "深蹲 3 組 十下 50 公斤", true, 3, 0, 3, e("深蹲", 3, 10, 0, 50)),
		// C. 重量與單位（磅換算容差 0.2）
		poundCase("C23", "硬舉 4組6下 135磅", 4, e("硬舉", 4, 6, 0, 61.2)),
		poundCase("C24", "划船 3組12下 45lb", 3, e("划船", 3, 12, 0, 20.4)),
		strengthCase("C25", tierGate, "引體向上 空手 4組 每組8下", true, 4, 0, 4, e("引體向上", 4, 8, 0, 0)),
		strengthCase("C26", tierGate, "伏地挺身 自體重 3組20下", true, 3, 0, 3, e("伏地挺身", 3, 20, 0, 0)),
		strengthCase("C27", tierGate, "二頭彎舉 12.5公斤 3組 10下", true, 3, 0, 3, e("彎舉", 3, 10, 0, 12.5)),
		// D. 邊界與超大數字
		strengthCase("C28", tierGate, "深蹲 30組 每組10下 100公斤", true, 30, 0, 30, e("深蹲", 30, 10, 0, 100)),
		rejectCase("C29", "深蹲 999組 每組10下", e("深蹲", 999, 10, 0, 0)),
		rejectCase("C30", "硬舉 1組5下 1000公斤", e("硬舉", 1, 5, 0, 1000)),
		strengthCase("C31", tierGate, "棒式 1小時", true, 60, 0, 60, e("棒式", 1, 0, 3600, 0)),
		rejectCase("C32", "棒式 2小時", e("棒式", 1, 0, 7200, 0)),
		// E. 計時動作
		strengthCase("C33", tierGate, "棒式 3組 每組30秒", true, 1.5, 0, 1.5, e("棒式", 3, 0, 30, 0)),
		strengthCase("C34", tierGate, "平板支撐 60秒 4組", true, 4, 0, 4, e("平板支撐", 4, 0, 60, 0)),
		strengthCase("C35", tierGate, "靠牆蹲 一分鐘 2組", true, 2, 0, 2, e("靠牆蹲", 2, 0, 60, 0)),
		strengthCase("C36", tierGate, "棒式 1分30秒", true, 1.5, 0, 1.5, e("棒式", 1, 0, 90, 0)),
		strengthCase("C37", tierGate, "側棒式 左右各30秒 2組", true, 2, 0, 2, e("側棒式", 4, 0, 30, 0)),
		strengthCase("C38", tierGate, "深蹲 3組10下 棒式 3組30秒", false, 4.5, 0, 4.5, e("深蹲", 3, 10, 0, 0), e("棒式", 3, 0, 30, 0)),
		strengthCase("C39", tierGate, "棒式 45秒 共10分鐘", true, 0.8, 10, 10, e("棒式", 1, 0, 45, 0)),
		strengthCase("C40", tierGate, "深蹲 3組10下 每組休息30秒", false, 3, 0, 3, e("深蹲", 3, 10, 0, 0)),
		// F. 單邊、各、語音
		strengthCase("C41", tierGate, "啞鈴肩推 兩邊各2組 每組10下", false, 4, 0, 4, e("肩推", 4, 10, 0, 0)),
		strengthCase("C42", tierGate, "單手啞鈴彎舉 左右手各10下 3組", false, 6, 0, 6, e("彎舉", 6, 10, 0, 0)),
		strengthCase("C43", tierSoft, "單手划船 3組12下", false, 3, 0, 3, e("划船", 3, 12, 0, 0)),
		strengthCase("C44", tierGate, "深蹲跟臥推各三組 每組十下", false, 6, 0, 6, e("深蹲", 3, 10, 0, 0), e("臥推", 3, 10, 0, 0)),
		strengthCase("C45", tierGate, "硬舉 兩個 十下 四十公斤", true, 2, 0, 2, e("硬舉", 2, 10, 0, 40)),
		strengthCase("C46", tierGate, "划船左右手跟兩組 10下", false, 4, 0, 4, e("划船", 4, 10, 0, 0)),
		// G. 多動作
		strengthCase("C47", tierGate, "深蹲 3組10下 60公斤\n臥推 4組8下 40公斤\n划船 左右各2組 12下 15公斤", true, 11, 0, 11,
			e("深蹲", 3, 10, 0, 60), e("臥推", 4, 8, 0, 40), e("划船", 4, 12, 0, 15)),
		strengthCase("C48", tierGate, "今天練了深蹲三組十下、硬舉兩組五下、棒式一組40秒", false, 5.7, 0, 5.7,
			e("深蹲", 3, 10, 0, 0), e("硬舉", 2, 5, 0, 0), e("棒式", 1, 0, 40, 0)),
		strengthCase("C49", tierGate, "昨天做了伏地挺身30下 仰臥起坐40下 深蹲50下", false, 3, 0, 3,
			e("伏地挺身", 1, 30, 0, 0), e("仰臥起坐", 1, 40, 0, 0), e("深蹲", 1, 50, 0, 0)),
		strengthCase("C50", tierGate, "深蹲 3組 每組十下 50公斤", true, 3, 0, 3, e("深蹲", 3, 10, 0, 50)),
		// H. 不是重訓的近似句
		plainCase("C51", "今天要練胸 幫我排個課表", StrengthKindNone),
		plainCase("C52", "深蹲一天做幾組比較好", StrengthKindNone),
		plainCase("C53", "明天打算做三組深蹲", StrengthKindNone),
		plainCase("C54", "我家有一組啞鈴 五公斤", StrengthKindNone),
		plainCase("C55", "跑步30分鐘 時速10", StrengthKindOther),
		plainCase("C56", "游泳一小時", StrengthKindOther),
		plainCase("C57", "做了三組瑜珈 每組十分鐘", StrengthKindOther),
	}
}

// poundCase 磅重量句：單一動作、重量比對容差放寬到 0.2（磅換算 0.45359237 的四捨五入誤差）.
func poundCase(id, text string, calc float64, x expEx) corpusCase {
	tc := strengthCase(id, tierGate, text, true, calc, 0, calc, x)
	tc.kgTol = 0.2
	return tc
}

// ---- oracle：測試內獨立實作，不呼叫 production 的 effectiveSets / timedBy / isTimed / timedSeconds ----

// oracleEff 規格計算規則 1：有效組數 = 寫的組數（只寫次數或只寫秒數沒寫組數 = 1），單邊 ×2.
func oracleEff(sets, reps, seconds int, eachSide bool) int {
	eff := sets
	if eff == 0 && (reps > 0 || seconds > 0) {
		eff = 1
	}
	if eachSide {
		eff *= 2
	}
	return eff
}

// oracleMinutes 規格計算規則 2–4：計時動作（Seconds>0 且 Reps==0）= 秒數 × 有效組數 / 60，其餘 = 有效組數 × 1；
// 加總後四捨五入 0.1.
func oracleMinutes(exs []workout.Exercise) float64 {
	total := 0.0
	for i := range exs {
		x := exs[i]
		eff := oracleEff(x.Sets, x.Reps, x.Seconds, x.EachSide)
		if x.Seconds > 0 && x.Reps == 0 {
			total += float64(x.Seconds*eff) / 60
			continue
		}
		total += float64(eff)
	}
	return math.Round(total*10) / 10
}

// normEx 正規化後的動作：同 (reps, sec) 內依重量分群，eff 相加.
type normEx struct {
	eff, reps, sec int
	kg             float64
}

func normalizeModel(exs []workout.Exercise) []normEx {
	out := make([]normEx, 0, len(exs))
	for i := range exs {
		x := exs[i]
		out = append(out, normEx{eff: oracleEff(x.Sets, x.Reps, x.Seconds, x.EachSide), reps: x.Reps, sec: x.Seconds, kg: x.WeightKG})
	}
	return out
}

func normalizeExpected(exs []expEx) []normEx {
	out := make([]normEx, 0, len(exs))
	for _, x := range exs {
		out = append(out, normEx{eff: x.eff, reps: x.reps, sec: x.secPerSet, kg: x.kg})
	}
	return out
}

// toExercises 把預期動作轉成 workout.Exercise（eff 已含 ×2，所以不設 EachSide）.
func toExercises(exs []expEx) []workout.Exercise {
	out := make([]workout.Exercise, 0, len(exs))
	for _, x := range exs {
		out = append(out, workout.Exercise{Name: x.name, Sets: x.eff, Reps: x.reps, Seconds: x.secPerSet, WeightKG: x.kg})
	}
	return out
}

type repSec struct{ reps, sec int }

// clusterKG 同 (reps, sec) 的動作依重量分群（相差在容差內視為同一種重量）；不比重量時全部併成一群.
func clusterKG(items []normEx, checkKG bool, tol float64) []normEx {
	if len(items) == 0 {
		return nil
	}
	if !checkKG {
		sum := 0
		for _, it := range items {
			sum += it.eff
		}
		return []normEx{{eff: sum, reps: items[0].reps, sec: items[0].sec}}
	}
	sorted := append([]normEx(nil), items...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].kg < sorted[j].kg })
	var out []normEx
	for _, it := range sorted {
		if n := len(out); n > 0 && it.kg-out[n-1].kg <= tol {
			out[n-1].eff += it.eff
			continue
		}
		out = append(out, it)
	}
	return out
}

func groupByRepSec(xs []normEx) map[repSec][]normEx {
	m := map[repSec][]normEx{}
	for _, x := range xs {
		k := repSec{x.reps, x.sec}
		m[k] = append(m[k], x)
	}
	return m
}

// diffExercises 逐 key 比 eff / reps / secPerSet / kg；多出或缺少都算錯.
func diffExercises(want, got []normEx, checkKG bool, tol float64) []string {
	wg, gg := groupByRepSec(want), groupByRepSec(got)
	keys := map[repSec]bool{}
	for k := range wg {
		keys[k] = true
	}
	for k := range gg {
		keys[k] = true
	}
	ordered := make([]repSec, 0, len(keys))
	for k := range keys {
		ordered = append(ordered, k)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].reps != ordered[j].reps {
			return ordered[i].reps < ordered[j].reps
		}
		return ordered[i].sec < ordered[j].sec
	})
	var diffs []string
	for _, k := range ordered {
		diffs = append(diffs, diffGroup(k, clusterKG(wg[k], checkKG, tol), clusterKG(gg[k], checkKG, tol), checkKG, tol)...)
	}
	return diffs
}

func diffGroup(k repSec, want, got []normEx, checkKG bool, tol float64) []string {
	var diffs []string
	used := make([]bool, len(got))
	for _, w := range want {
		match := -1
		for i, g := range got {
			if !used[i] && (!checkKG || math.Abs(g.kg-w.kg) <= tol) {
				match = i
				break
			}
		}
		if match < 0 {
			diffs = append(diffs, fmt.Sprintf("缺少動作 reps=%d sec/組=%d kg=%.1f eff=%d", k.reps, k.sec, w.kg, w.eff))
			continue
		}
		used[match] = true
		if got[match].eff != w.eff {
			diffs = append(diffs, fmt.Sprintf("eff 不符 reps=%d sec/組=%d kg=%.1f：預期 %d，實得 %d", k.reps, k.sec, w.kg, w.eff, got[match].eff))
		}
	}
	for i, g := range got {
		if !used[i] {
			diffs = append(diffs, fmt.Sprintf("多出動作 reps=%d sec/組=%d kg=%.1f eff=%d", k.reps, k.sec, g.kg, g.eff))
		}
	}
	return diffs
}

// compareCase 純函式：把模型（或離線理想答案）的解析結果對上一句語料的預期，回傳所有差異（空 = 全對）.
// ok 是 StrengthParser.Parse 的第二個回傳值（reject 句要求 ok=false）.
func compareCase(tc *corpusCase, res *StrengthResult, ok bool) []string {
	diffs := compareReading(tc, res, ok)
	if len(diffs) == 0 || tc.alt == nil {
		return diffs
	}
	altCase := *tc
	altCase.ex, altCase.calcMin, altCase.finalMin, altCase.alt = tc.alt, tc.altCalc, tc.altCalc, nil
	if len(compareReading(&altCase, res, ok)) == 0 {
		return nil
	}
	return diffs
}

func compareReading(tc *corpusCase, res *StrengthResult, ok bool) []string {
	if tc.kind == corpusKindReject {
		if ok {
			return []string{"超限句應被拒絕（ok=false），實得 ok=true"}
		}
		return nil
	}
	if res.Kind != tc.kind {
		return []string{fmt.Sprintf("kind 不符：預期 %q，實得 %q", tc.kind, res.Kind)}
	}
	if tc.kind != StrengthKindStrength {
		if ok {
			return []string{fmt.Sprintf("kind=%s 應 ok=false，實得 ok=true", tc.kind)}
		}
		return nil
	}
	if !ok {
		return []string{"重訓句卻 ok=false"}
	}
	tol := tc.kgTol
	if tol == 0 {
		tol = 0.1
	}
	diffs := diffExercises(normalizeExpected(tc.ex), normalizeModel(res.Exercises), tc.checkKG, tol)
	diffs = append(diffs, compareMinutes(tc, res)...)
	if res.Comment == "" || utf8.RuneCountInString(res.Comment) > maxCommentRunes || nutrition.ContainsURL(res.Comment) {
		diffs = append(diffs, fmt.Sprintf("評價須非空、<=%d 字、無網址（實得 %d 字）", maxCommentRunes, utf8.RuneCountInString(res.Comment)))
	}
	return diffs
}

// compareMinutes 分鐘三層：oracle 對模型動作（模型抽取錯）、production 對模型動作（production 算錯）、總時間與最終分鐘.
func compareMinutes(tc *corpusCase, res *StrengthResult) []string {
	var diffs []string
	if om := oracleMinutes(res.Exercises); math.Abs(om-tc.calcMin) > 0.05 {
		diffs = append(diffs, fmt.Sprintf("分鐘（模型抽取錯，oracle）：預期 %.1f，模型動作算得 %.1f", tc.calcMin, om))
	}
	if math.Abs(res.TotalMinutes-tc.userTotal) > 0.05 {
		diffs = append(diffs, fmt.Sprintf("total_minutes 不符：預期 %.1f，實得 %.1f", tc.userTotal, res.TotalMinutes))
	}
	est, estOK := EstimateFromExercises(res.Exercises)
	if !estOK {
		return append(diffs, "分鐘（production）：EstimateFromExercises 拒絕了模型的動作")
	}
	if math.Abs(est.DurationMin-tc.calcMin) > 0.05 {
		diffs = append(diffs, fmt.Sprintf("分鐘（production 計算錯）：預期 %.1f，EstimateFromExercises 得 %.1f", tc.calcMin, est.DurationMin))
	}
	if fm := FinalMinutes(*res, est); math.Abs(fm-tc.finalMin) > 0.05 {
		diffs = append(diffs, fmt.Sprintf("最終分鐘不符：預期 %.1f，FinalMinutes 得 %.1f", tc.finalMin, fm))
	}
	return diffs
}

// idealResult 依預期值組一個「完美答案」（離線層用）.
func idealResult(tc *corpusCase, exs []expEx) (StrengthResult, bool) {
	switch tc.kind {
	case StrengthKindStrength:
		return StrengthResult{Kind: StrengthKindStrength, Exercises: toExercises(exs), TotalMinutes: tc.userTotal, Comment: "練得不錯，下次再加油。"}, true
	case corpusKindReject:
		return StrengthResult{}, false
	default:
		return StrengthResult{Kind: tc.kind}, false
	}
}

// ---- 判定（liveeval 層與離線層共用；判定取自欄位，不數關鍵字）----

// 單句判定.
const (
	statusOK    = "OK"
	statusWrong = "WRONG"
	statusFlaky = "FLAKY"
	statusInfra = "INFRA"
)

// 總判定.
const (
	verdictPass       = "PASS"
	verdictFail       = "FAIL"
	verdictIncomplete = "INCOMPLETE"
)

// caseStatus 單句 N 次的結果 → 判定：0 次錯且 0 次 INFRA = OK；有錯且有對 = FLAKY；有錯沒對 = WRONG；其餘 INFRA.
// 三者全為 0（沒有任何結果）fail-closed 成 INFRA.
func caseStatus(pass, wrong, infra int) string {
	switch {
	case wrong > 0 && pass > 0:
		return statusFlaky
	case wrong > 0:
		return statusWrong
	case infra > 0 || pass == 0:
		return statusInfra
	default:
		return statusOK
	}
}

type caseOutcome struct{ tier, status string }

// aggregateVerdict 總判定：gate 句有 WRONG / FLAKY = FAIL；否則任何句（含 soft）INFRA、或沒有任何結果 = INCOMPLETE；其餘 PASS.
// soft 句的 WRONG / FLAKY 不進判定.
func aggregateVerdict(outcomes []caseOutcome) string {
	if len(outcomes) == 0 {
		return verdictIncomplete
	}
	infra := false
	for _, o := range outcomes {
		if o.tier == tierGate && (o.status == statusWrong || o.status == statusFlaky) {
			return verdictFail
		}
		if o.status == statusInfra {
			infra = true
		}
	}
	if infra {
		return verdictIncomplete
	}
	return verdictPass
}

// ---- 離線測試 ----

// offlineProblems 對一種讀法（主讀法或 alt）：oracle 對預期、production 對預期、compareCase 接受理想答案.
func offlineProblems(tc *corpusCase, exs []expEx, calc float64) []string {
	var probs []string
	if tc.kind == corpusKindReject {
		if _, ok := EstimateFromExercises(toExercises(exs)); ok {
			probs = append(probs, "production 應拒絕超限動作，卻回 ok=true")
		}
		return probs
	}
	if tc.kind != StrengthKindStrength {
		return nil
	}
	pe := toExercises(exs)
	if got := oracleMinutes(pe); math.Abs(got-calc) > 0.05 {
		probs = append(probs, fmt.Sprintf("oracle 算得 %.1f，語料寫 %.1f（語料或 oracle 錯）", got, calc))
	}
	est, ok := EstimateFromExercises(pe)
	if !ok {
		return append(probs, "production EstimateFromExercises 拒絕了預期動作")
	}
	if math.Abs(est.DurationMin-calc) > 0.05 {
		probs = append(probs, fmt.Sprintf("production EstimateFromExercises 得 %.1f，預期 %.1f", est.DurationMin, calc))
	}
	res := StrengthResult{TotalMinutes: tc.userTotal}
	wantFinal := tc.finalMin
	if tc.userTotal == 0 {
		wantFinal = calc
	}
	if fm := FinalMinutes(res, est); math.Abs(fm-wantFinal) > 0.05 {
		probs = append(probs, fmt.Sprintf("production FinalMinutes 得 %.1f，預期 %.1f", fm, wantFinal))
	}
	return probs
}

// controlProblems 比對器敏感度：理想答案必須被接受；改壞一處（或換 kind）必須被抓.
func controlProblems(tc *corpusCase) []string {
	var probs []string
	ideal, ok := idealResult(tc, tc.ex)
	if d := compareCase(tc, &ideal, ok); len(d) > 0 {
		probs = append(probs, fmt.Sprintf("compareCase 拒絕了理想答案：%v", d))
	}
	var bad StrengthResult
	badOK := true
	switch tc.kind {
	case StrengthKindStrength:
		bad = StrengthResult{Kind: StrengthKindNone}
		badOK = false
		if d := compareCase(tc, &bad, badOK); len(d) == 0 {
			probs = append(probs, "重訓句被答成 none，compareCase 沒抓到（假綠）")
		}
		worse := ideal
		worse.Exercises = toExercises(tc.ex)
		worse.Exercises[0].Reps++
		if d := compareCase(tc, &worse, true); len(d) == 0 {
			probs = append(probs, "第一個動作次數 +1，compareCase 沒抓到（假綠）")
		}
	default:
		bad = StrengthResult{Kind: StrengthKindStrength, Exercises: []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}}, Comment: "好。"}
		if d := compareCase(tc, &bad, badOK); len(d) == 0 {
			probs = append(probs, "非重訓／超限句被答成重訓 ok=true，compareCase 沒抓到（假綠）")
		}
	}
	return probs
}

// TestStrengthCorpusOffline [F1203-46] 57 句逐句子測試（名稱含語料 ID）：oracle、production EstimateFromExercises / FinalMinutes
// 對預期值、compareCase 對理想答案與壞答案；不呼叫模型.
func TestStrengthCorpusOffline(t *testing.T) {
	corpus := strengthCorpus()
	for i := range corpus {
		tc := &corpus[i]
		t.Run(tc.id, func(t *testing.T) {
			for _, p := range offlineProblems(tc, tc.ex, tc.calcMin) {
				t.Error(p)
			}
			if tc.alt != nil {
				for _, p := range offlineProblems(tc, tc.alt, tc.altCalc) {
					t.Error("alt 讀法：" + p)
				}
			}
			for _, p := range controlProblems(tc) {
				t.Error(p)
			}
		})
	}
}

// TestStrengthCorpusShape [F1203-46] 語料表本身：57 句、ID 唯一且連號、gate 55 / soft 2、user 原句全文與兩句「不得記成重訓」在內.
func TestStrengthCorpusShape(t *testing.T) {
	corpus := strengthCorpus()
	if len(corpus) != 57 {
		t.Fatalf("語料句數 = %d，want 57", len(corpus))
	}
	gate, soft := 0, 0
	byID := map[string]*corpusCase{}
	for i := range corpus {
		tc := &corpus[i]
		if want := fmt.Sprintf("C%02d", i+1); tc.id != want {
			t.Errorf("第 %d 句 ID = %s，want %s", i+1, tc.id, want)
		}
		byID[tc.id] = tc
		switch tc.tier {
		case tierGate:
			gate++
		case tierSoft:
			soft++
		default:
			t.Errorf("%s tier = %q", tc.id, tc.tier)
		}
		if strings.TrimSpace(tc.text) == "" {
			t.Errorf("%s 文字為空", tc.id)
		}
	}
	if gate != 55 || soft != 2 {
		t.Errorf("gate/soft = %d/%d，want 55/2", gate, soft)
	}
	if byID["C01"].text != userSample || !strings.HasPrefix(userSample, "昨天運動\n") || !strings.Contains(userSample, "棒式30秒撐住") {
		t.Errorf("C01 必須是 user 原句全文（含開頭「昨天運動」）")
	}
	for id, text := range map[string]string{"C02": "看來運動不夠多", "C03": "我是要你分析"} {
		if byID[id].text != text || byID[id].kind != StrengthKindNone {
			t.Errorf("%s 必須是「%s」且 kind=none（不得記成重訓）", id, text)
		}
	}
}

// TestAggregateVerdict [F1203-46] 判定函式：INFRA fail-closed、soft 句不進 FAIL、空結果不是 PASS.
func TestAggregateVerdict(t *testing.T) {
	g := func(s string) caseOutcome { return caseOutcome{tierGate, s} }
	s := func(st string) caseOutcome { return caseOutcome{tierSoft, st} }
	tests := []struct {
		name string
		in   []caseOutcome
		want string
	}{
		{"全對", []caseOutcome{g(statusOK), g(statusOK), s(statusOK)}, verdictPass},
		{"gate FLAKY", []caseOutcome{g(statusOK), g(statusFlaky)}, verdictFail},
		{"gate WRONG", []caseOutcome{g(statusWrong)}, verdictFail},
		{"gate INFRA", []caseOutcome{g(statusOK), g(statusInfra)}, verdictIncomplete},
		{"soft INFRA 也不是 PASS", []caseOutcome{g(statusOK), s(statusInfra)}, verdictIncomplete},
		{"soft WRONG 不進判定", []caseOutcome{g(statusOK), s(statusWrong), s(statusFlaky)}, verdictPass},
		{"FAIL 優先於 INFRA", []caseOutcome{g(statusInfra), g(statusWrong)}, verdictFail},
		{"沒有任何結果", nil, verdictIncomplete},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := aggregateVerdict(tt.in); got != tt.want {
				t.Errorf("aggregateVerdict = %s, want %s", got, tt.want)
			}
		})
	}
	status := []struct {
		pass, wrong, infra int
		want               string
	}{
		{3, 0, 0, statusOK},
		{0, 3, 0, statusWrong},
		{2, 1, 0, statusFlaky},
		{2, 0, 1, statusInfra},
		{0, 0, 0, statusInfra},
		{1, 1, 1, statusFlaky},
	}
	for _, st := range status {
		if got := caseStatus(st.pass, st.wrong, st.infra); got != st.want {
			t.Errorf("caseStatus(%d,%d,%d) = %s, want %s", st.pass, st.wrong, st.infra, got, st.want)
		}
	}
}

func corpusByID(t *testing.T, id string) *corpusCase {
	t.Helper()
	corpus := strengthCorpus()
	for i := range corpus {
		if corpus[i].id == id {
			return &corpus[i]
		}
	}
	t.Fatalf("語料沒有 %s", id)
	return nil
}

func okComment() string { return "練得不錯，下次再加油。" }

// TestCompareCaseCatchesBadAnswers [F1203-46] 比對器正對照：6 個規格指定的壞輸入各自必須被抓（回非空），並含指定差異字樣；
// 另加 3 個（total_minutes 誤用休息、kind 錯、評價含網址）.
func TestCompareCaseCatchesBadAnswers(t *testing.T) {
	strength := func(total float64, exs ...workout.Exercise) *StrengthResult {
		return &StrengthResult{Kind: StrengthKindStrength, Exercises: exs, TotalMinutes: total, Comment: okComment()}
	}
	tests := []struct {
		name string
		id   string
		res  *StrengthResult
		ok   bool
		want string
	}{
		{"單邊雙重乘（Sets 已 ×2 又 EachSide）", "C10", strength(0, workout.Exercise{Name: "划船", Sets: 6, Reps: 12, EachSide: true}), true, "eff 不符"},
		{"計時動作被當計次（多加每組 1 分鐘）", "C33", strength(0, workout.Exercise{Name: "棒式", Sets: 3, Reps: 1, Seconds: 30}), true, "分鐘"},
		{"磅未換算", "C23", strength(0, workout.Exercise{Name: "硬舉", Sets: 4, Reps: 6, WeightKG: 135}), true, "kg="},
		{"重量錯", "C06", strength(0, workout.Exercise{Name: "深蹲", Sets: 5, Reps: 12, WeightKG: 60}), true, "kg="},
		{"reps 與 sets 對調", "C06", strength(0, workout.Exercise{Name: "深蹲", Sets: 12, Reps: 5, WeightKG: 80}), true, "缺少動作"},
		{"休息秒數被當動作秒數", "C40", strength(0, workout.Exercise{Name: "深蹲", Sets: 3, Reps: 10, Seconds: 30}), true, "缺少動作"},
		{"休息分鐘被當總時間", "C14", strength(1, workout.Exercise{Name: "深蹲", Sets: 3, Reps: 10}), true, "total_minutes"},
		{"重訓句答成 none", "C01", &StrengthResult{Kind: StrengthKindNone}, false, "kind 不符"},
		{"評價含網址", "C08", &StrengthResult{Kind: StrengthKindStrength, Exercises: []workout.Exercise{{Name: "棒式", Sets: 1, Seconds: 90}}, Comment: "看 https://example.com"}, true, "評價"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := corpusByID(t, tt.id)
			diffs := compareCase(tc, tt.res, tt.ok)
			if len(diffs) == 0 {
				t.Fatalf("compareCase 回空：比對器假綠（%s）", tt.name)
			}
			if !strings.Contains(strings.Join(diffs, "\n"), tt.want) {
				t.Errorf("差異 %v 不含 %q", diffs, tt.want)
			}
		})
	}
}

// TestCompareCaseAcceptsMergedEquivalent [F1203-46] 比對器不能太嚴：同一個紀錄的不同寫法必須回空.
func TestCompareCaseAcceptsMergedEquivalent(t *testing.T) {
	strength := func(total float64, exs ...workout.Exercise) *StrengthResult {
		return &StrengthResult{Kind: StrengthKindStrength, Exercises: exs, TotalMinutes: total, Comment: okComment()}
	}
	tests := []struct {
		name string
		id   string
		res  *StrengthResult
	}{
		{"C01 把 2+3 組併成 5 組", "C01", strength(0,
			workout.Exercise{Name: "上舉過肩", Sets: 5, Reps: 10},
			workout.Exercise{Name: "划船", Sets: 2, Reps: 10, EachSide: true},
			workout.Exercise{Name: "棒式", Sets: 0, Seconds: 30})},
		{"C10 單邊用 EachSide 表示", "C10", strength(0, workout.Exercise{Name: "划船", Sets: 3, Reps: 12, EachSide: true})},
		{"C12 沒寫組數（Sets=0）", "C12", strength(0, workout.Exercise{Name: "伏地挺身", Sets: 0, Reps: 20})},
		{"C23 磅換算 61.235 在容差內", "C23", strength(0, workout.Exercise{Name: "硬舉", Sets: 4, Reps: 6, WeightKG: 61.235})},
		{"C20 兩個動作順序對調", "C20", strength(0,
			workout.Exercise{Name: "深蹲", Sets: 2, Reps: 8}, workout.Exercise{Name: "深蹲", Sets: 1, Reps: 10})},
		{"C16 10x3 讀成 10 組 3 下", "C16", strength(0, workout.Exercise{Name: "深蹲", Sets: 10, Reps: 3})},
		{"C16 10x3 讀成 3 組 10 下", "C16", strength(0, workout.Exercise{Name: "深蹲", Sets: 3, Reps: 10})},
		{"C13 寫了總時間", "C13", strength(30, workout.Exercise{Name: "啞鈴深蹲", Sets: 3, Reps: 10})},
		{"C44 兩動作各 3 組、名稱不比", "C44", strength(0,
			workout.Exercise{Name: "squat", Sets: 3, Reps: 10}, workout.Exercise{Name: "bench", Sets: 3, Reps: 10})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diffs := compareCase(corpusByID(t, tt.id), tt.res, true); len(diffs) != 0 {
				t.Errorf("等價答案被判錯（比對器太嚴）：%v", diffs)
			}
		})
	}
	// 容差外仍要抓：61.6 與 61.2 差 0.4 > 0.2.
	if diffs := compareCase(corpusByID(t, "C23"), strength(0, workout.Exercise{Name: "硬舉", Sets: 4, Reps: 6, WeightKG: 61.6}), true); len(diffs) == 0 {
		t.Error("kg 差 0.4 超出磅換算容差 0.2，卻沒被抓")
	}
}
