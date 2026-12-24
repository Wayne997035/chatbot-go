package intent

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// [F1204-01] 語料單一來源 testdata/corpus.json 的欄位與 id 全集檢查.
// 離線測試（TestIntentCorpusRouting）、黃金檔（webhook 的 TestLegacyGolden）與 liveeval 共讀這個檔，所以它的形狀要被釘住.

const corpusPath = "testdata/corpus.json"

// corpusFields corpus.json 每一列都必須恰好有的 8 個欄位（沒有值的欄位放空字串）.
var corpusFields = []string{"id", "text", "source", "want_intent", "want_alt", "want_also_ask", "want_write", "ai_off_want"}

// corpusIntentNames want_intent / want_alt 可用的意圖名（規格 §2 註冊表；T0 時 registry 還不存在，所以測試內列一份封閉集合）.
var corpusIntentNames = []string{
	"ask_question", "chitchat", "none", "weather_query", "list_subscriptions", "show_report", "show_help",
	"log_meal", "log_workout", "update_profile", "edit_record", "adjust_portion", "add_to_meal",
	"weather_warning_on", "weather_warning_off", "quake_on", "quake_off", "quake_query",
}

// corpusWantIDs 規格「驗收語料表」的 id 全集（211 列）：A1–A15、strength 語料 C01–C57、weight-profile 52 列改名 W01–W52（W32 拆 -a -b）、
// 多輪 M01–M20、D1–D17（D1、D13、D14、D15 拆句加後綴）、W53–W58（PR #50 後續件3/件4 追加的六列，接在清單尾端）[F1208-26][F1208-30]、
// AW1–AW2（上一輪剛查過天氣的追問，帶 AfterWeather 旗標送分類器）[F1215-67]、
// WK1–WK14（一週天氣分析的日期範圍句與反例，today = 2026-12-21）[F1221-18]、MX1–MX4（同一句有做完的也有以後的、以後的運動、做完又順便問）、
// EQ1–EQ10（地震與海嘯查詢及反例）、MX5–MX7（又做又問）[F1223-14]、EQ11（剛搖完問有沒有）[F1224-42].
// 寫死在這裡，corpus.json 的 id 序列必須與它逐列相等.
const corpusWantIDs = `A1 A2 A3 A4 A5 A6 A7 A8 A9 A10 A11 A12 A13 A14 A15
C01 C02 C03 C04 C05 C06 C07 C08 C09 C10 C11 C12 C13 C14 C15 C16 C17 C18 C19 C20
C21 C22 C23 C24 C25 C26 C27 C28 C29 C30 C31 C32 C33 C34 C35 C36 C37 C38 C39 C40
C41 C42 C43 C44 C45 C46 C47 C48 C49 C50 C51 C52 C53 C54 C55 C56 C57
W01 W02 W03 W04 W05 W06 W07 W08 W09 W10 W11 W12 W13 W14 W15 W16 W17 W18 W19 W20
W21 W22 W23 W24 W25 W26 W27 W28 W29 W30 W31 W32-a W32-b W33 W34 W35 W36 W37 W38 W39 W40
W41 W42 W43 W44 W45 W46 W47 W48 W49 W50 W51 W52
M01 M02 M03 M04 M05 M06 M07 M08 M09 M10 M11 M12 M13 M14 M15 M16 M17 M18 M19 M20
D1-a D1-b D2 D3 D4 D5 D6 D7 D8 D9 D10 D11 D12 D13-a D13-b D13-c D13-d D13-e D14-a D14-b D14-c D14-d D15-a D15-b D16 D17
W53 W54 W55 W56 W57 W58
AW1 AW2
WK1 WK2 WK3 WK4 WK5 WK6 WK7 WK8 WK9 WK10 WK11 WK12 WK13 WK14
MX1 MX2 MX3 MX4
EQ1 EQ2 EQ3 EQ4 EQ5 EQ6 EQ7 EQ8 EQ9 EQ10 MX5 MX6 MX7
EQ11`

const (
	corpusWantRows    = 211
	corpusWantBaseIDs = 201
)

// corpusEmptyIntentIDs want_intent 允許為空的列：固定指令不經分類器（D9、D15）、規格只寫「低信心 → 反問卡」未指名意圖（W52）.
var corpusEmptyIntentIDs = []string{"D9", "D15-a", "D15-b", "W52"}

// loadCorpusRows 讀 corpus.json：頂層必須是 JSON 陣列、每列是物件、每個值都是字串.
func loadCorpusRows(t *testing.T) []map[string]string {
	t.Helper()
	raw, err := os.ReadFile(corpusPath)
	if err != nil {
		t.Fatalf("read %s: %v", corpusPath, err)
	}
	var rows []map[string]string
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("%s must be a JSON array of objects with string values: %v", corpusPath, err)
	}
	return rows
}

// baseID 去掉拆句後綴（-a、-b…）.
func baseID(id string) string {
	if i := strings.Index(id, "-"); i >= 0 {
		return id[:i]
	}
	return id
}

// [F1204-01] 語料欄位齊全、id 唯一、涵蓋規格表全部列.
func TestCorpusSchema(t *testing.T) {
	rows := loadCorpusRows(t)
	wantIDs := strings.Fields(corpusWantIDs)

	t.Run("want id list itself is sane", func(t *testing.T) {
		if len(wantIDs) != corpusWantRows {
			t.Fatalf("hard-coded id list has %d ids, want %d", len(wantIDs), corpusWantRows)
		}
		base := map[string]bool{}
		for _, id := range wantIDs {
			base[baseID(id)] = true
		}
		if len(base) != corpusWantBaseIDs {
			t.Errorf("hard-coded list has %d distinct base ids, want %d", len(base), corpusWantBaseIDs)
		}
	})

	t.Run("ids equal the hard-coded full set, in order", func(t *testing.T) {
		got := make([]string, 0, len(rows))
		for _, row := range rows {
			got = append(got, row["id"])
		}
		if len(got) != corpusWantRows {
			t.Errorf("corpus has %d rows, want %d", len(got), corpusWantRows)
		}
		for i := 0; i < len(got) && i < len(wantIDs); i++ {
			if got[i] != wantIDs[i] {
				t.Fatalf("row %d id = %q, want %q", i, got[i], wantIDs[i])
			}
		}
		if len(got) != len(wantIDs) {
			t.Fatalf("id sequences differ in length: corpus %d vs want %d", len(got), len(wantIDs))
		}
		seen := map[string]bool{}
		base := map[string]bool{}
		for _, id := range got {
			if seen[id] {
				t.Errorf("duplicate id %q", id)
			}
			seen[id] = true
			base[baseID(id)] = true
		}
		if len(base) != corpusWantBaseIDs {
			t.Errorf("distinct base ids = %d, want %d", len(base), corpusWantBaseIDs)
		}
	})

	t.Run("every row has exactly the 8 fields and valid values", func(t *testing.T) {
		for i, row := range rows {
			id := row["id"]
			if len(row) != len(corpusFields) {
				t.Errorf("row %d (%s) has %d keys, want %d", i, id, len(row), len(corpusFields))
			}
			for _, k := range corpusFields {
				if _, ok := row[k]; !ok {
					t.Errorf("row %d (%s) lacks field %q", i, id, k)
				}
			}
			for _, k := range []string{"id", "text", "source", "want_write", "ai_off_want"} {
				if strings.TrimSpace(row[k]) == "" {
					t.Errorf("row %d (%s) field %q is empty", i, id, k)
				}
			}
			for _, k := range []string{"want_intent", "want_alt"} {
				if v := row[k]; v != "" && !slices.Contains(corpusIntentNames, v) {
					t.Errorf("row %d (%s) %s = %q is not a registry intent name", i, id, k, v)
				}
			}
			if row["want_intent"] == "" && !slices.Contains(corpusEmptyIntentIDs, id) {
				t.Errorf("row %d (%s) has an empty want_intent but is not one of %v", i, id, corpusEmptyIntentIDs)
			}
			if row["want_alt"] != "" && row["want_alt"] == row["want_intent"] {
				t.Errorf("row %d (%s) want_alt equals want_intent (%q)", i, id, row["want_alt"])
			}
			switch row["want_also_ask"] {
			case "", "true", "false":
			default:
				t.Errorf("row %d (%s) want_also_ask = %q, want empty/true/false", i, id, row["want_also_ask"])
			}
			if row["want_also_ask"] == "true" && row["want_intent"] != "log_meal" && row["want_intent"] != "log_workout" {
				t.Errorf("row %d (%s) also_ask=true on %q: only log_meal/log_workout may be", i, id, row["want_intent"])
			}
		}
	})
}

// corpusWeekWant [F1221-18] WK1–WK14 的固定內容（測試自己的字面副本，今天一律 2026-12-21；每欄逐列相等）.
var corpusWeekWant = []struct{ id, text, intent, write string }{
	{"WK1", "內湖這週天氣分析", "weather_query", "0 寫入;range=2026-12-21~2026-12-27;place=內湖"},
	{"WK2", "士林跟內湖接下來天氣怎樣", "weather_query", "0 寫入;range=2026-12-21~>=2026-12-27;place=士林跟內湖"},
	{"WK3", "這週末內湖天氣", "weather_query", "0 寫入;range=2026-12-26~2026-12-27;place=內湖"},
	{"WK4", "週三內湖會下雨嗎", "weather_query", "0 寫入;range=2026-12-23~2026-12-23;place=內湖"},
	{"WK5", "後天士林要帶傘嗎", "weather_query", "0 寫入;range=2026-12-23~2026-12-23;place=士林"},
	{"WK6", "內湖明天天氣", "weather_query", "0 寫入;range=2026-12-22~2026-12-22;place=內湖"},
	{"WK7", "那明天呢", "weather_query", "0 寫入;range=2026-12-22~2026-12-22;place=none"},
	{"WK8", "那內湖明天呢", "weather_query", "0 寫入;range=2026-12-22~2026-12-22;place=內湖"},
	{"WK9", "下個月內湖天氣", "weather_query", "0 寫入;range=2027-01-01~2027-01-31;place=內湖"},
	{"WK10", "內湖天氣", "weather_query", "0 寫入;range=none;place=內湖"},
	{"WK11", "今天內湖會下雨嗎", "weather_query", "0 寫入;range=none;place=內湖"},
	{"WK12", "明天吃什麼", "ask_question", "0 寫入;range=none;place=none"},
	{"WK13", "週三晚上跑步 30 分鐘", "log_workout", "0 寫入;range=none;place=none"},
	{"WK14", "天氣好冷", "chitchat", "0 寫入;range=none;place=none"},
}

// corpusWeekRange 解析 want_write 的 range= 段：回傳 (from, to, lowerBound, none, ok).
func corpusWeekRange(wantWrite string) (from, to string, lowerBound, none, ok bool) {
	for _, part := range strings.Split(wantWrite, ";") {
		v, found := strings.CutPrefix(part, "range=")
		if !found {
			continue
		}
		if v == "none" {
			return "", "", false, true, true
		}
		f, rest, cut := strings.Cut(v, "~")
		if !cut {
			return "", "", false, false, false
		}
		t, lb := strings.CutPrefix(rest, ">=")
		return f, t, lb, false, true
	}
	return "", "", false, false, false
}

// [F1221-18] TestCorpusWeekRows WK 列逐欄等於固定內容，want_write 的 range / place 寫法可解析、日期合法且 from ≤ to；WK12、WK14 是讀類的非天氣意圖；
// WK13 是記運動：沒說清楚哪一天，由 webhook 出日期卡、0 寫入（TestWorkoutVagueAsksDay）.
func TestCorpusWeekRows(t *testing.T) {
	byID := map[string]map[string]string{}
	for _, row := range loadCorpusRows(t) {
		byID[row["id"]] = row
	}
	for _, w := range corpusWeekWant {
		t.Run(w.id, func(t *testing.T) {
			row, ok := byID[w.id]
			if !ok {
				t.Fatalf("corpus lacks %s", w.id)
			}
			if row["text"] != w.text || row["want_intent"] != w.intent || row["want_write"] != w.write ||
				row["want_alt"] != "" || row["want_also_ask"] != "false" {
				t.Errorf("%s = %v, want text %q intent %q write %q alt \"\" also_ask false", w.id, row, w.text, w.intent, w.write)
			}
			from, to, _, none, rangeOK := corpusWeekRange(row["want_write"])
			if !rangeOK {
				t.Fatalf("%s want_write %q has no parsable range=", w.id, row["want_write"])
			}
			if !none {
				f, errF := time.Parse("2006-01-02", from)
				e, errT := time.Parse("2006-01-02", to)
				if errF != nil || errT != nil || f.After(e) {
					t.Errorf("%s range %s~%s: dates must be valid and from <= to", w.id, from, to)
				}
			}
			if !strings.Contains(row["want_write"], ";place=") {
				t.Errorf("%s want_write %q lacks place=", w.id, row["want_write"])
			}
			spec, found := lookup(row["want_intent"])
			if !found {
				t.Fatalf("%s want_intent %q is not registered", w.id, row["want_intent"])
			}
			isWeather := row["want_intent"] == WeatherQuery
			if n, _ := strconv.Atoi(strings.TrimPrefix(w.id, "WK")); n <= 11 {
				if !isWeather {
					t.Errorf("%s must be weather_query", w.id)
				}
			} else if wantRead := w.id != "WK13"; isWeather || (spec.Class == ClassRead) != wantRead {
				t.Errorf("%s must be a non-weather intent (read=%v), got %q", w.id, wantRead, row["want_intent"])
			}
		})
	}
}

// [F1223-14] TestCorpusQuakeRows EQ1–EQ10、MX5–MX7 逐欄等於固定內容（測試自己的字面副本）.
func TestCorpusQuakeRows(t *testing.T) {
	const (
		quake = "s1223 地震查詢 決策 94cd8ea3"
		both  = "s1223 GTD 8db86be3"
		none  = "0 寫入"
	)
	want := []struct{ id, text, source, intent, alt, ask, write string }{
		{"EQ1", "有地震喔", quake, "quake_query", "", "false", none},
		{"EQ2", "剛剛是不是地震", quake, "quake_query", "", "false", none},
		{"EQ3", "花蓮剛剛有地震嗎", quake, "quake_query", "", "false", none},
		{"EQ4", "最近有地震嗎", quake, "quake_query", "", "false", none},
		{"EQ5", "有海嘯警報嗎", quake, "quake_query", "", "false", none},
		{"EQ6", "昨天晚上有地震嗎", quake, "quake_query", "", "false", none},
		{"EQ7", "剛剛搖超大 嚇死我了", quake, "quake_query", "chitchat", "false", none},
		{"EQ8", "地震會不會影響高鐵", quake, "ask_question", "", "false", none},
		{"EQ9", "地震的時候該躲哪裡", quake, "ask_question", "", "false", none},
		{"EQ10", "地震通知我有開嗎", quake, "list_subscriptions", "", "false", none},
		{"MX5", "今天跑步30分鐘 再跑10公里會不會太多", both, "log_workout", "", "true", "log_workout high;只記30分鐘,再回答問題"},
		{"MX6", "今天吃了一個漢堡 再吃一個會不會太多", both, "log_meal", "", "true", "log_meal high;只記一個,再回答問題"},
		{"MX7", "今天跑步了 30分鐘可以燃脂嗎", both, "log_workout", "", "true", "log_workout high;記30分鐘,再回答問題"},
		{"EQ11", "有地震嗎", "s1224 GTD e7d1d3e5", "quake_query", "", "false", none}, // [F1224-42]
	}
	byID := map[string]map[string]string{}
	for _, row := range loadCorpusRows(t) {
		byID[row["id"]] = row
	}
	for _, w := range want {
		t.Run(w.id, func(t *testing.T) {
			row, ok := byID[w.id]
			if !ok {
				t.Fatalf("corpus lacks %s", w.id)
			}
			got := []string{row["text"], row["source"], row["want_intent"], row["want_alt"], row["want_also_ask"], row["want_write"]}
			if exp := []string{w.text, w.source, w.intent, w.alt, w.ask, w.write}; !slices.Equal(got, exp) {
				t.Errorf("%s = %q, want %q", w.id, got, exp)
			}
		})
	}
}
