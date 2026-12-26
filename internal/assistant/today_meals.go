package assistant

import (
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/meal"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// todayMealsMaxRunes [F1224-22] 分餐區塊的字數上限（含標頭與「未列出」行）.
	todayMealsMaxRunes = 1000
	// todayMealsItems [F1224-22] 超過上限時每餐最多列幾個品項.
	todayMealsItems = 3

	todayMealsHead = "今天各餐（依用餐時間先後，第幾餐以這裡的編號為準）："
)

// todayMealsBlock [F1224-21] 今天的餐逐餐一行（以換行開頭）；今天沒有餐回空字串.
// [F1224-22] 超過上限依序降級：每餐只列前幾項，再從最早的餐整行拿掉；編號不重排，最新一餐一定列.
func todayMealsBlock(meals []meal.Meal, since time.Time) string {
	today := mealsSince(meals, since)
	if len(today) == 0 {
		return ""
	}
	lines := todayMealLines(today, 0)
	block := joinTodayMeals(lines, 0)
	if tooLong(block) {
		lines = todayMealLines(today, todayMealsItems)
		block = joinTodayMeals(lines, 0)
	}
	for omitted := 1; omitted < len(lines) && tooLong(block); omitted++ {
		block = joinTodayMeals(lines, omitted)
	}
	return "\n" + block
}

// mealsSince since 之後的餐，依用餐時間、再依寫入時間排序.
func mealsSince(meals []meal.Meal, since time.Time) []*meal.Meal {
	var out []*meal.Meal
	for i := range meals {
		if !meals[i].EatenAt.Before(since) {
			out = append(out, &meals[i])
		}
	}
	slices.SortStableFunc(out, func(x, y *meal.Meal) int {
		if c := x.EatenAt.Compare(y.EatenAt); c != 0 {
			return c
		}
		return x.CreateTime.Compare(y.CreateTime)
	})
	return out
}

// todayMealLines 每餐一行；maxItems 為 0 表示品項全列.
func todayMealLines(meals []*meal.Meal, maxItems int) []string {
	lines := make([]string, len(meals))
	for i, m := range meals {
		lines[i] = todayMealLine(i+1, m, maxItems)
	}
	return lines
}

// todayMealTag [F1225-10] 第幾餐、餐別、時間，例：第 2 餐 午餐 12:00；餐別不合法時用用餐時間推.
// 問答的分餐區塊與改紀錄規劃器的編號表共用.
func todayMealTag(n int, m *meal.Meal) string {
	mealType := nutrition.MealType(m.MealType)
	if !mealType.Valid() {
		mealType = nutrition.MealTypeAt(m.EatenAt)
	}
	return fmt.Sprintf("第 %d 餐 %s %s", n, mealType.LabelAt(m.EatenAt), m.EatenAt.In(nutrition.Taipei).Format("15:04"))
}

// todayMealTags [F1225-11] 紀錄 ID → 今天第幾餐；用 userID 本人 since 之後的全部餐點編號（截斷前），ID 為空的照樣佔號但不列.
func todayMealTags(meals []meal.Meal, userID string, since time.Time) map[string]string {
	var own []meal.Meal
	for i := range meals {
		if meals[i].UserID == userID {
			own = append(own, meals[i])
		}
	}
	tags := map[string]string{}
	for i, m := range mealsSince(own, since) {
		if m.ID != "" {
			tags[m.ID] = todayMealTag(i+1, m)
		}
	}
	return tags
}

// todayMealLine 例：第 1 餐 早餐 08:00：蛋餅 250 大卡、豆漿 80 大卡（合計 330 大卡）.
func todayMealLine(n int, m *meal.Meal, maxItems int) string {
	items := itemDescs(m)
	var more string
	if maxItems > 0 && len(items) > maxItems {
		more = fmt.Sprintf("等 %d 項", len(items))
		items = items[:maxItems]
	}
	line := fmt.Sprintf("%s：%s%s", todayMealTag(n, m), strings.Join(items, "、"), more)
	if m.Total.Calories > 0 {
		line += fmt.Sprintf("（合計 %.0f 大卡）", m.Total.Calories)
	}
	return line
}

// joinTodayMeals 標頭加各餐；omitted 是從最早算起拿掉的餐數.
func joinTodayMeals(lines []string, omitted int) string {
	head := todayMealsHead
	if omitted > 0 {
		head += fmt.Sprintf("\n較早的 %d 餐未列出", omitted)
	}
	return head + "\n" + strings.Join(lines[omitted:], "\n")
}

func tooLong(block string) bool { return utf8.RuneCountInString(block) > todayMealsMaxRunes }
