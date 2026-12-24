package nutrition

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

// [F1214-25] AC-15：AI 回 -3、-14、-15、1 → -3、-14、TooOld、0.
func TestDayOffsetRange14(t *testing.T) {
	tests := []struct {
		name    string
		in      float64
		want    int
		tooOld  bool
		viaJSON string
	}{
		{"three days ago", -3, -3, false, "-3"},
		{"oldest allowed", -14, -14, false, "-14"},
		{"one past the window", -15, 0, true, "-15"},
		{"way too old", -400, 0, true, "-400"},
		{"future becomes today", 1, 0, false, "1"},
		{"today", 0, 0, false, "0"},
		{"rounds like before", -14.4, -14, false, "-14.4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, old := dayOffset(tt.in)
			if got != tt.want || old != tt.tooOld {
				t.Fatalf("dayOffset(%v) = (%d,%v), want (%d,%v)", tt.in, got, old, tt.want, tt.tooOld)
			}
			// 同一個判斷要走到 parseTextEstimate 的三條路徑：單餐、多餐（含之後被丟棄的空餐）、追問頂層.
			one := parseTextEstimate(`{"is_food":true,"meals":[{"day_offset":`+tt.viaJSON+`,"foods":[{"name":"飯","calories":1}]}]}`, true)
			if one == nil || one.DayTooOld != tt.tooOld || one.Meals[0].DayOffset != tt.want {
				t.Fatalf("single meal: %+v", one)
			}
			empty := parseTextEstimate(`{"is_food":true,"meals":[{"day_offset":`+tt.viaJSON+`,"foods":[]},`+
				`{"day_offset":0,"foods":[{"name":"飯","calories":1}]}]}`, true)
			if empty == nil || empty.DayTooOld != tt.tooOld {
				t.Fatalf("a dropped empty meal must still count: %+v", empty)
			}
			cl := parseTextEstimate(`{"is_food":true,"day_offset":`+tt.viaJSON+`,"clarify":{"question":"哪一種？","options":["a","b"]},"meals":[]}`, true)
			if cl == nil || cl.Clarify == nil || cl.DayTooOld != tt.tooOld || cl.DayOffset != tt.want {
				t.Fatalf("clarify top level: %+v", cl)
			}
		})
	}
	t.Run("a meal cut by the five meal cap still marks too old", func(t *testing.T) {
		meal := func(typ string, d int) string {
			return `{"meal_type":"` + typ + `","day_offset":` + itoa(d) + `,"foods":[{"name":"x","calories":1}]}`
		}
		in := `{"is_food":true,"meals":[` + strings.Join([]string{
			meal("breakfast", 0), meal("lunch", 0), meal("snack", 0), meal("dinner", 0), meal("late_night", 0), meal("", -20),
		}, ",") + `]}`
		e := parseTextEstimate(in, true)
		if e == nil || e.Dropped != 1 || !e.DayTooOld {
			t.Fatalf("got %+v", e)
		}
	})
	t.Run("all meals dropped still returns nil", func(t *testing.T) {
		if e := parseTextEstimate(`{"is_food":true,"meals":[{"day_offset":-30,"foods":[]}]}`, true); e != nil {
			t.Fatalf("got %+v, want nil (no meal to carry the flag)", e)
		}
	})
}

func itoa(n int) string {
	if n < 0 {
		return "-" + itoa(-n)
	}
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// capturePrompt 用假 completer 攔下送出的完整 prompt.
func capturePrompt(t *testing.T, now time.Time, allowClarify bool) string {
	t.Helper()
	c := &fakeCompleter{answers: []string{`{"is_food":true,"meals":[{"day_offset":0,"foods":[{"name":"飯","calories":1}]}]}`}}
	a := NewAnalyzer(c)
	a.now = func() time.Time { return now }
	if _, err := a.EstimateText(context.Background(), "吃了飯", allowClarify); err != nil {
		t.Fatal(err)
	}
	if c.got == nil {
		t.Fatal("no request captured")
	}
	return c.got.Prompt
}

// [F1214-26] 組出的完整 prompt：【今天】行與新規則句.
func TestTextPromptDayRule(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, Taipei)
	p := capturePrompt(t, now, true)
	for _, want := range []string{"【今天】2026-12-14（週一", "大前天 -3", "填 -15", "【使用者描述】\n吃了飯"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "其他填 0") {
		t.Error("prompt still has the old rule 其他填 0")
	}
	if i, j := strings.Index(p, "【今天】"), strings.Index(p, "【使用者描述】"); i < 0 || j < i {
		t.Errorf("【今天】 must sit between the rules and the user text: %d %d", i, j)
	}
	// 換成 UTC 的時鐘也要以台北換算：UTC 12/13 20:00 = 台北 12/14（週一）04:00.
	utc := capturePrompt(t, time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC), false)
	if !strings.Contains(utc, "【今天】2026-12-14（週一，台北時間）") {
		i := strings.Index(utc, "【今天】")
		if i < 0 {
			t.Fatalf("【今天】 missing: %q", utc)
		}
		t.Errorf("date must be converted to Taipei: %q", utc[i:])
	}
	// 週日也要對（week 起點不靠 Go 的 Weekday 順序之外的東西）.
	if sun := capturePrompt(t, time.Date(2026, 12, 13, 12, 0, 0, 0, Taipei), true); !strings.Contains(sun, "【今天】2026-12-13（週日，台北時間）") {
		i := strings.Index(sun, "【今天】")
		if i < 0 {
			t.Fatalf("【今天】 missing: %q", sun)
		}
		t.Errorf("sunday: %q", sun[i:])
	}
}

var isoDate = regexp.MustCompile(`20\d\d-`)

func TestTextPromptDateInjectedNotStatic(t *testing.T) {
	if loc := isoDate.FindStringIndex(textPrompt); loc != nil {
		t.Fatalf("static textPrompt must not carry a date: %q", textPrompt[loc[0]:loc[1]+6])
	}
	if strings.Contains(textPrompt, "台北時間") {
		t.Fatal("static textPrompt must not carry the injected 【今天】 line")
	}
}

func TestEstimateKeyIgnoresInjectedDate(t *testing.T) {
	text := "上週三午餐吃了牛肉麵"
	keyAt := func(now time.Time) string {
		c := &estCountCompleter{answers: []string{estTeaAnswer}}
		a := NewAnalyzer(c).WithEstimateCache(NewEstimateCache(nil))
		a.now = func() time.Time { return now }
		if _, err := a.EstimateText(context.Background(), text, true); err != nil {
			t.Fatal(err)
		}
		return currentEstimateKey(true, text)
	}
	d14 := keyAt(time.Date(2026, 12, 14, 12, 0, 0, 0, Taipei))
	d15 := keyAt(time.Date(2026, 12, 15, 12, 0, 0, 0, Taipei))
	if d14 != d15 {
		t.Fatalf("cache key changed with the injected date: %q vs %q", d14, d15)
	}
	// 同一個快取跨日：12/14 存的，12/15 要命中、不再叫 AI.
	cache := NewEstimateCache(nil)
	c := &estCountCompleter{answers: []string{estTeaAnswer}}
	a := NewAnalyzer(c).WithEstimateCache(cache)
	a.now = func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, Taipei) }
	if _, err := a.EstimateText(context.Background(), text, true); err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, Taipei) }
	if _, err := a.EstimateText(context.Background(), text, true); err != nil {
		t.Fatal(err)
	}
	if c.count() != 1 {
		t.Fatalf("calls = %d, want 1 (next day must hit the cache)", c.count())
	}
}

// [F1215-45] 份量沒說、份量又會讓熱量差很多（牛肉麵這類）要追問份量，選項依食物、不給「一般份量」；
// 已寫份量或份量固定的不問（決策 2a70fb42、c21afcc5）. 不追問模式（追問答完的重估）仍直接估.
func TestTextPromptPortionClarifyRule(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, Taipei)
	p := capturePrompt(t, now, true)
	for _, want := range []string{"份量沒說、而且份量不同會讓熱量差很多", `"options":["小碗","大碗","大碗加麵"]`, "不是每樣都有大小碗", "不要給「一般份量」", "份量本來就固定"} {
		if !strings.Contains(p, want) {
			t.Errorf("clarify prompt lacks %q", want)
		}
	}
	if n := capturePrompt(t, now, false); !strings.Contains(n, "這次不要追問") {
		t.Error("no-clarify prompt must still forbid asking")
	}
}

// TestHasMealContent [F1215-46] 切掉句中未來字之後只剩日期與餐別 = 沒有吃過的東西可記；其餘（含「沒吃」）交給 AI 判.
func TestHasMealContent(t *testing.T) {
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"午餐", false},
		{"今天晚餐", false},
		{"昨天 早餐", false},
		{"12/12 午餐", false},
		{"12/12 午餐吃雞腿飯", true},
		{"今天吃了便當", true},
		{"便當", true},
		{"午餐沒吃", true},
	} {
		if got := HasMealContent(tt.text); got != tt.want {
			t.Errorf("HasMealContent(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

// TestSaysEaten [F1215-47] 明說已經吃過喝過（吃了 / 喝了 / 吃完 / 喝完 / 吃過 / 喝過）；「吃牛肉麵」「沒吃」不算.
func TestSaysEaten(t *testing.T) {
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"午餐吃了牛肉麵", true},
		{"珍奶 喝完了", true},
		{"晚餐吃牛肉麵", false},
		{"午餐沒吃", false},
	} {
		if got := SaysEaten(tt.text); got != tt.want {
			t.Errorf("SaysEaten(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}
