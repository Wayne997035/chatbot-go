package webhook

import (
	"chatbot-go/internal/intent"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// [F1221-23] 語料 WK1–WK14 走真路由：分類器照每列的 want_intent / want_write 回 Decision，
// 一週回覆用真 intent.DateRange 與真 weather.BuildWeekReply.

type weekCorpusRow struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	WantIntent string `json:"want_intent"`
	WantWrite  string `json:"want_write"`
}

func weekCorpusRows(t *testing.T) []weekCorpusRow {
	t.Helper()
	raw, err := os.ReadFile("../intent/testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []weekCorpusRow
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	var rows []weekCorpusRow
	for _, r := range all {
		if strings.HasPrefix(r.ID, "WK") {
			rows = append(rows, r)
		}
	}
	return rows
}

// weekCorpusDecision 解析 want_write 的 range=（none、from~to、from~>=to，後者 to 取下限值）與 place=（none 不放鍵）.
func weekCorpusDecision(t *testing.T, r weekCorpusRow) (res intent.Decision, hasRange bool) {
	t.Helper()
	args := map[string]string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(r.WantWrite, ";") {
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		seen[key] = true
		switch {
		case val == "none":
		case key == "place":
			args["place"] = val
		case key == "range":
			from, to, ok := strings.Cut(val, "~")
			if !ok {
				t.Fatalf("%s: bad range %q", r.ID, val)
			}
			args[intent.ArgFrom], args[intent.ArgTo] = from, strings.TrimPrefix(to, ">=")
			hasRange = true
		}
	}
	if !seen["range"] || !seen["place"] {
		t.Fatalf("%s: want_write %q must carry range= and place=", r.ID, r.WantWrite)
	}
	return intent.Decision{Intent: r.WantIntent, Args: args, Confidence: intent.ConfidenceHigh}, hasRange
}

// weekCorpusHasTitle 回覆裡有範圍標題行（以「天氣:」結尾）.
func weekCorpusHasTitle(reply string) bool {
	return slices.ContainsFunc(strings.Split(reply, "\n"), func(l string) bool {
		return strings.HasSuffix(l, "天氣:") && strings.Contains(l, "/")
	})
}

func TestWeekCorpusRoutesThroughAnalysis(t *testing.T) {
	rows := weekCorpusRows(t)
	if len(rows) != 14 {
		t.Fatalf("WK rows = %d, want exactly 14 (an emptied corpus must not pass)", len(rows))
	}
	// 上一輪是天氣且記住內湖的列.
	afterWeather := []string{"WK7", "WK8", "WK12"}
	for _, row := range rows {
		t.Run(row.ID, func(t *testing.T) {
			res, hasRange := weekCorpusDecision(t, row)
			f, c := newWeekContentFixture(t, weekContentNow(21), weekContentWeek(), &res)
			ai := &weekContentAI{t: t}
			f.h.WithWeekAnalysis(ai)
			after := slices.Contains(afterWeather, row.ID)
			if after {
				mustContain(t, f.say(t, "內湖"), "內湖區")
			}
			f.say(t, row.Text)
			if c.count() != 1 {
				t.Fatalf("classifier calls = %d, want 1 (the row never reached the intent route)", c.count())
			}
			if after && !c.hints[0].AfterWeather {
				t.Error("the previous turn must count as weather")
			}
			var parts []string
			for _, m := range weekReplyMsgs(t, f) {
				parts = append(parts, m.Text)
			}
			reply := strings.Join(parts, "\n")
			switch {
			case row.WantIntent == intent.WeatherQuery && hasRange:
				if strings.Contains(reply, "天氣預報:") {
					t.Errorf("a ranged row must not get the today card:\n%s", reply)
				}
				if row.ID == "WK9" {
					mustContain(t, reply, "預報只到 12/27(日)")
				} else if !weekCorpusHasTitle(reply) {
					t.Errorf("no range title line:\n%s", reply)
				}
				if ai.calls > 1 {
					t.Errorf("completer calls = %d, want at most 1", ai.calls)
				}
				if row.ID == "WK7" {
					mustContain(t, reply, "台北市 內湖區")
				}
			case row.WantIntent == intent.WeatherQuery:
				mustContain(t, reply, "天氣預報:")
				if ai.calls != 0 {
					t.Errorf("completer calls = %d, want 0", ai.calls)
				}
			default:
				if strings.Contains(reply, "降雨機率") {
					t.Errorf("a non-weather row must not get a forecast:\n%s", reply)
				}
				if ai.calls != 0 {
					t.Errorf("completer calls = %d, want 0", ai.calls)
				}
			}
		})
	}
}
