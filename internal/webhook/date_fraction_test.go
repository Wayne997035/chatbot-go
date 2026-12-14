package webhook

import (
	"strings"
	"testing"
)

// [F1214-34] 份量分數（1/2根香蕉）不是月日：飲食記今天，不得整則拒收.
func TestMealFractionRecordedToday(t *testing.T) {
	f := newMealDateFixture(t, oneMealAnswer("lunch", 0))
	reply := f.sayAs(t, "U-frac", "午餐吃了1/2根香蕉")
	if len(f.meals.Items) != 1 {
		t.Fatalf("meals = %+v, want exactly 1; reply %q", f.meals.Items, reply)
	}
	if got := dayOfMeal(&f.meals.Items[0]); got != "2026-12-14" {
		t.Errorf("EatenAt day = %s, want 2026-12-14", got)
	}
	if strings.Contains(reply, "只能補記") {
		t.Errorf("reply = %q, must not be the too-old sentence", reply)
	}
}
