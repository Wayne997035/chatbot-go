package fitness

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/workout"
	"fmt"
	"strings"
)

// StrengthReply [F1203-07] 重訓記錄回覆的材料.
//   - Estimate 為 nil = 不印「依組數估算」行（使用者寫了總時間）。
//   - Fallback=true = 依組數數的退路（印退路句、不列動作行、不印評價），此時 Estimate MUST 非 nil。
//   - 動作行來源一律是 Workout.Details.
type StrengthReply struct {
	Workout     *workout.Workout
	WeightKG    float64
	TodayBurned float64
	Estimate    *StrengthEstimate
	Fallback    bool
	Comment     string
	// DayLabel [F1203-34] 補記的日期字（「12/9 的」，不是今天的紀錄一律寫日期），今天為空.
	DayLabel string
}

// strengthEstimateLabel 估算行開頭，標明分鐘是依組數估的.
const strengthEstimateLabel = "依組數估算"

// strengthFallbackNotice 退路（AI 失敗）的第 2 行開頭；程式補一個空格再接分鐘數.
const strengthFallbackNotice = "AI 暫時無法分析，先依組數記"

// strengthLinesBudget 動作行最多佔幾個 LINE 字（UTF-16）；LINE 單則上限 5000，其餘留給固定行與評價.
const strengthLinesBudget = 2500

// FormatStrengthReply [F1203-07] 重訓記錄回覆，以 FormatRecorded 為骨幹，在第一行之後插入新行：
//   - 一般：動作行（來源 Workout.Details，放不下的印「…還有 N 個動作未列出」）→ 估算行（Estimate 非 nil 才印）
//     → 沿用的消耗兩行 → 空一行 → 💬 評價（Comment 非空才印，排最後）。
//   - 退路（Fallback）：退路句 → 估算行 → 消耗兩行；不列動作行、不印評價。
//
// 整則不自行截斷（最後一道保險是 models.NewText）.
func FormatStrengthReply(r StrengthReply) string {
	base := FormatRecordedAt(r.Workout, r.WeightKG, r.TodayBurned, false, r.DayLabel)
	head, rest, found := strings.Cut(base, "\n")
	if !found {
		return base
	}
	var sb strings.Builder
	sb.WriteString(head)
	if r.Fallback {
		if r.Estimate != nil {
			sb.WriteString("\n" + strengthFallbackNotice + " " + num(r.Estimate.DurationMin) + " 分鐘")
		}
	} else {
		sb.WriteString(exerciseLines(r.Workout.Details))
	}
	if r.Estimate != nil {
		sb.WriteString("\n" + estimateLine(r.Estimate))
	}
	sb.WriteString("\n" + rest)
	if !r.Fallback && r.Comment != "" {
		sb.WriteString("\n\n💬 " + r.Comment)
	}
	return sb.String()
}

// exerciseLines 每個動作一行（每行以換行開頭），受 strengthLinesBudget 限制.
func exerciseLines(details []workout.Exercise) string {
	kept, omitted := nutrition.FitLines(len(details), 1, strengthLinesBudget, func(i int) string { return exerciseLine(&details[i]) })
	var sb strings.Builder
	for _, l := range kept {
		sb.WriteString("\n" + l)
	}
	if omitted > 0 {
		fmt.Fprintf(&sb, "\n…還有 %d 個動作未列出", omitted)
	}
	return sb.String()
}

// exerciseLine 例：「・啞鈴上舉過肩 2 組 × 10 下（5 公斤）」「・划船 左右各 2 組 × 10 下」「・棒式 30 秒」「・棒式 3 組 × 30 秒」.
// [F1203-30] 計時動作（isTimed）只印每組秒數：組數 ≤1 不印組數，>1 印「N 組 × S 秒」，單邊加「左右各」.
func exerciseLine(e *workout.Exercise) string {
	var sb strings.Builder
	sb.WriteString("・" + e.Name)
	if isTimed(e) {
		sb.WriteString(" ")
		if e.EachSide {
			sb.WriteString("左右各 ")
		}
		if e.Sets > 1 {
			sb.WriteString(num(float64(e.Sets)) + " 組 × ")
		}
		sb.WriteString(num(float64(e.Seconds)) + " 秒")
		if e.WeightKG > 0 {
			sb.WriteString("（" + num(e.WeightKG) + " 公斤）")
		}
		return sb.String()
	}
	if e.Sets > 0 {
		sb.WriteString(" ")
		if e.EachSide {
			sb.WriteString("左右各 ")
		}
		sb.WriteString(num(float64(e.Sets)) + " 組")
	}
	if e.Reps > 0 {
		sb.WriteString(" × " + num(float64(e.Reps)) + " 下")
	}
	if e.WeightKG > 0 {
		sb.WriteString("（" + num(e.WeightKG) + " 公斤）")
	}
	if e.Seconds > 0 {
		if e.Sets > 0 {
			sb.WriteString(" ＋ ")
		} else {
			sb.WriteString(" ")
		}
		sb.WriteString(num(float64(e.Seconds)) + " 秒")
	}
	return sb.String()
}

// estimateLine 估算行；只有秒數（0 組）時改成依秒數估算.
func estimateLine(e *StrengthEstimate) string {
	if e.Sets == 0 {
		return fmt.Sprintf("依秒數估算：%s 秒 ＝ %s 分鐘", num(e.Seconds), num(e.DurationMin))
	}
	line := fmt.Sprintf("%s：%d 組 × %s 分鐘（每組含休息）", strengthEstimateLabel, e.Sets, num(MinutesPerSet))
	if e.Seconds > 0 {
		line += "＋ " + num(e.Seconds) + " 秒"
	}
	return line + " ＝ " + num(e.DurationMin) + " 分鐘"
}

// maxDetailRunes 問答用明細括號內最多幾個字（含結尾的「…」）.
const maxDetailRunes = 120

// DescribeWithDetails [F1203-09] Describe 加上動作明細（問答用）：有明細時接「（名稱 N組×R下、…）」，
// 單邊動作「名稱 左右各N組×R下」，只有秒數「名稱 S秒」，不含重量；括號內超過 120 字截斷並以「…」收尾。
// 沒有明細時與 Describe 逐字相同.
func DescribeWithDetails(w *workout.Workout) string {
	desc := Describe(w)
	if len(w.Details) == 0 {
		return desc
	}
	items := make([]string, len(w.Details))
	for i := range w.Details {
		items[i] = detailItem(&w.Details[i])
	}
	inner := strings.Join(items, "、")
	if r := []rune(inner); len(r) > maxDetailRunes {
		inner = string(r[:maxDetailRunes-1]) + "…"
	}
	return desc + "（" + inner + "）"
}

// detailItem 例：「上舉過肩 2組×10下」「划船 左右各2組×10下」「棒式 30秒」「棒式 3組×30秒」.
// [F1203-30] 計時動作（isTimed）只印每組秒數，組數 ≤1 不印組數.
func detailItem(e *workout.Exercise) string {
	var sb strings.Builder
	sb.WriteString(e.Name)
	if isTimed(e) {
		sb.WriteString(" ")
		if e.EachSide {
			sb.WriteString("左右各")
		}
		if e.Sets > 1 {
			sb.WriteString(num(float64(e.Sets)) + "組×")
		}
		sb.WriteString(num(float64(e.Seconds)) + "秒")
		return sb.String()
	}
	switch {
	case e.Sets > 0:
		sb.WriteString(" ")
		if e.EachSide {
			sb.WriteString("左右各")
		}
		sb.WriteString(num(float64(e.Sets)) + "組")
		if e.Reps > 0 {
			sb.WriteString("×" + num(float64(e.Reps)) + "下")
		}
		if e.Seconds > 0 {
			sb.WriteString("＋" + num(float64(e.Seconds)) + "秒")
		}
	case e.Reps > 0:
		sb.WriteString(" " + num(float64(e.Reps)) + "下")
	case e.Seconds > 0:
		sb.WriteString(" " + num(float64(e.Seconds)) + "秒")
	}
	return sb.String()
}
