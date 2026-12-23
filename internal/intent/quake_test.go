package intent

import (
	"testing"
	"time"
)

// [F1223-10] TestParseQuakeQuery quake_query 的 args 契約：from、to 選填、同有同無、from 不晚於 to、沒有天數上限、不收地名、不開 also_ask.
func TestParseQuakeQuery(t *testing.T) {
	const (
		from = "2026-12-23 09:03"
		to   = "2026-12-23 10:03"
	)
	pair := func(f, t string) string { return `{"from":"` + f + `","to":"` + t + `"}` }
	tests := []struct {
		name    string
		args    string
		alsoAsk bool
		wantOK  bool
		want    int // 通過時的 args 個數
	}{
		{"both", pair(from, to), false, true, 2},
		{"neither", `{}`, false, true, 0},
		{"equal", pair(from, from), false, true, 2},
		{"40 days apart", pair("2026-11-13 00:00", "2026-12-23 23:59"), false, true, 2},
		{"only from", `{"from":"` + from + `"}`, false, false, 0},
		{"only to", `{"to":"` + to + `"}`, false, false, 0},
		{"from after to", pair(to, from), false, false, 0},
		{"date only", pair("2026-12-23", "2026-12-23"), false, false, 0},
		{"24:00", pair(from, "2026-12-23 24:00"), false, false, 0},
		{"no such date", pair("2026-02-30 10:00", to), false, false, 0},
		{"extra place", `{"from":"` + from + `","to":"` + to + `","place":"花蓮"}`, false, false, 0},
		{"also_ask", `{}`, true, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Parse(aiT1Raw(QuakeQuery, "", "high", tt.alsoAsk, tt.args), "花蓮剛剛有地震嗎")
			if ok != tt.wantOK {
				t.Fatalf("Parse(%s, also_ask=%v) ok = %v, want %v", tt.args, tt.alsoAsk, ok, tt.wantOK)
			}
			if ok && (got.Intent != QuakeQuery || len(got.Args) != tt.want) {
				t.Errorf("decision = %+v, want quake_query with %d args", got, tt.want)
			}
		})
	}

	t.Run("validQuakeTime", func(t *testing.T) {
		for val, want := range map[string]bool{
			"2026-02-30 10:00": false, "2026-12-23 24:00": false, "2026-12-23": false, "2026-12-23 09:03": true,
		} {
			if got := validQuakeTime(val, ""); got != want {
				t.Errorf("validQuakeTime(%q) = %v, want %v", val, got, want)
			}
		}
	})
}

// [F1223-11] TestQuakeRange 台灣時間換成查詢範圍：結束那一分鐘算在內；缺任一邊或格式錯回 ok=false.
func TestQuakeRange(t *testing.T) {
	wantFrom := time.Date(2026, 12, 23, 1, 3, 0, 0, time.UTC)
	wantTo := time.Date(2026, 12, 23, 2, 4, 0, 0, time.UTC)
	tests := []struct {
		name   string
		args   map[string]string
		wantOK bool
	}{
		{"both", map[string]string{"from": "2026-12-23 09:03", "to": "2026-12-23 10:03"}, true},
		{"neither", map[string]string{}, false},
		{"only from", map[string]string{"from": "2026-12-23 09:03"}, false},
		{"bad from", map[string]string{"from": "2026-12-23", "to": "2026-12-23 10:03"}, false},
		{"bad to", map[string]string{"from": "2026-12-23 09:03", "to": "10:03"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			from, to, ok := QuakeRange(tt.args)
			if ok != tt.wantOK {
				t.Fatalf("QuakeRange(%v) ok = %v, want %v", tt.args, ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if !from.Equal(wantFrom) {
				t.Errorf("from = %s, want %s", from.UTC().Format(time.RFC3339), wantFrom.Format(time.RFC3339))
			}
			if !to.Equal(wantTo) {
				t.Errorf("to = %s, want %s", to.UTC().Format(time.RFC3339), wantTo.Format(time.RFC3339))
			}
		})
	}
}
