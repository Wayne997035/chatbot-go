package webhook

import (
	"chatbot-go/internal/intent"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/database/quakereport"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// 地震回覆的測試；本檔的 helper 也供 quake_route_test.go 使用.

const (
	quakeTestHualien = "花蓮縣政府東方 20 公里"
	quakeTestText    = "剛剛是不是地震"
)

// quakeFakeReader 照 Query 過濾、排序、限量；fail 指名哪一種讀取回錯（fetched / earthquake / local / tsunami / latest / all）.
type quakeFakeReader struct {
	reports []quakereport.Report
	fetched map[quakereport.Kind]time.Time
	queries []quakereport.Query
	fail    string
	block   bool // 等 ctx 結束；2 秒內沒結束就照常成功
	calls   int
}

func quakeQueryName(q *quakereport.Query) string {
	switch {
	case q.Limit == 1:
		return "latest"
	case len(q.Kinds) == 1:
		return string(q.Kinds[0])
	}
	return "all"
}

func (r *quakeFakeReader) Find(ctx context.Context, q quakereport.Query) (quakereport.Page, error) { //nolint:gocritic // 介面 quakereport.Reader 規定 Query 傳值，改指標就不滿足介面.
	r.calls++
	r.queries = append(r.queries, q)
	if r.block {
		select {
		case <-ctx.Done():
			return quakereport.Page{}, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if r.fail == quakeQueryName(&q) {
		return quakereport.Page{}, errors.New("boom")
	}
	var out []quakereport.Report
	for i := range r.reports {
		at := r.reports[i].OriginTime
		if !slices.Contains(q.Kinds, r.reports[i].Kind) || (!q.From.IsZero() && at.Before(q.From)) || (!q.To.IsZero() && !at.Before(q.To)) {
			continue
		}
		out = append(out, r.reports[i])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OriginTime.After(out[j].OriginTime) })
	total := len(out)
	if q.Limit > 0 { // 與 MongoStore 一致：0 是不限
		out = out[:min(total, q.Limit)]
	}
	return quakereport.Page{Items: out, Total: total}, nil
}

func (r *quakeFakeReader) FetchedAt(context.Context) (map[quakereport.Kind]time.Time, error) {
	r.calls++
	if r.fail == "fetched" {
		return nil, errors.New("boom")
	}
	return r.fetched, nil
}

// quakeAt 台灣時間字串轉成 UTC 的 time.Time（資料與時鐘都用 UTC 建，期望字串是台灣時間）.
func quakeAt(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", s, nutrition.Taipei)
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC()
}

func quakeFetched(t *testing.T) map[quakereport.Kind]time.Time {
	t.Helper()
	at := quakeAt(t, "2026-12-23 10:00")
	return map[quakereport.Kind]time.Time{quakereport.KindEarthquake: at, quakereport.KindLocal: at, quakereport.KindTsunami: at}
}

func quakeRec(t *testing.T, kind quakereport.Kind, at, epicenter string) quakereport.Report {
	t.Helper()
	return quakereport.Report{Kind: kind, OriginTime: quakeAt(t, at), Magnitude: 4.8, DepthKM: 12, Epicenter: epicenter}
}

func quakeArgs(from, to string) map[string]string {
	return map[string]string{"from": from, "to": to}
}

func quakeHour() map[string]string { return quakeArgs("2026-12-23 09:03", "2026-12-23 10:03") }

// quakeFixture 黃金檔夾具接上假報告來源；現在時間固定.
func quakeFixture(t *testing.T, r quakereport.Reader, now string) *legacyGoldenFixture {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	f.now = quakeAt(t, now)
	f.h.WithQuakeReports(r)
	return f
}

// quakeSent 只送出一次、一則訊息；回它的文字.
func quakeSent(t *testing.T, api *lineAPI) string {
	t.Helper()
	if len(api.replies) != 1 {
		t.Fatalf("replies = %d, want 1", len(api.replies))
	}
	var payload struct {
		Messages []struct {
			Text string `json:"text"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(api.lastReply(t)), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(payload.Messages))
	}
	return payload.Messages[0].Text
}

// quakeAsk 以高信心呼叫 route，回送出的文字.
func quakeAsk(t *testing.T, f *legacyGoldenFixture, args map[string]string) string {
	t.Helper()
	m := &textMessage{userID: "U1", text: quakeTestText, replyToken: "tok"}
	d := &intent.Decision{Intent: intent.QuakeQuery, Confidence: intent.ConfidenceHigh, Args: args}
	if got := f.h.routeQuakeQuery(context.Background(), m, d); got != routeHandled {
		t.Fatalf("outcome = %v, want routeHandled", got)
	}
	return quakeSent(t, f.api)
}

// [F1223-22] 整則逐字比對.
func TestQuakeReplyLayout(t *testing.T) {
	const (
		title   = "地震資料（全台，台灣時間）\n"
		hour    = "查詢範圍：12/23 09:03～12/23 10:03\n"
		noWave  = "海嘯報告：目前沒有查到\n"
		updated = "地震資料更新到 12/23 10:00；海嘯資料更新到 12/23 10:00"
		tail    = "（小區域有感）\n"
		h       = "花蓮縣政府東方 20 公里"
		body    = " 規模 4.8、深度 12 公里，" + h
	)
	rec := func(kind quakereport.Kind, at string) quakereport.Report { return quakeRec(t, kind, at, h) }
	local := func(at string) quakereport.Report { return rec(quakereport.KindLocal, at) }
	one := []quakereport.Report{local("2026-12-23 10:01")}
	oneLine := "12/23（週三）10:01" + body + tail

	crowded := []quakereport.Report{rec(quakereport.KindEarthquake, "2026-12-23 09:05")}
	for _, m := range []string{"10", "15", "20", "25", "30", "35", "40", "45"} {
		crowded = append(crowded, local("2026-12-23 09:"+m))
	}

	noNumbers := local("2026-12-23 10:01")
	noNumbers.Magnitude, noNumbers.DepthKM = 0, 0

	wave := func(no, at, seen, reportType, color string) quakereport.Report {
		r := quakeRec(t, quakereport.KindTsunami, at, "日本外海")
		r.ReportNo, r.FirstSeenAt, r.ReportType, r.ReportColor = no, quakeAt(t, seen), reportType, color
		return r
	}
	// 同一批存下的多報：首次看到的時間相同，只有報號與顏色不同.
	batch := func(seen string, serials ...string) []quakereport.Report {
		out := slices.Clone(one)
		for _, s := range serials {
			r := wave("1", "2026-12-23 08:00", seen, "第"+s+"報", "黃色")
			r.Serial = s
			out = append(out, r)
		}
		out[len(out)-1].ReportColor = "綠色"
		return out
	}
	// 十九報依 key 的字串序排，最新一報排在第十名.
	beyondTen := batch("2026-12-23 08:10", "1", "10", "11", "12", "13", "14", "15", "16", "17", "18", "19", "2", "3", "4", "5", "6", "7", "8", "9")
	beyondTen[len(beyondTen)-1].ReportColor, beyondTen[11].ReportColor = "黃色", "綠色"
	lateNine := wave("1", "2026-12-23 08:00", "2026-12-23 09:00", "九", "黃色")
	lateNine.Serial = "第9報"
	earlyTen := wave("1", "2026-12-23 08:00", "2026-12-23 08:10", "十", "黃色")
	earlyTen.Serial = "第10報"
	long := local("2026-12-23 10:01")
	long.Epicenter = " 花蓮\r\n外海" + strings.Repeat("遠", 70)
	blank := local("2026-12-23 09:50")
	blank.Epicenter = " \n "

	fetched := func(mut func(m map[quakereport.Kind]time.Time)) map[quakereport.Kind]time.Time {
		m := quakeFetched(t)
		mut(m)
		return m
	}

	tests := []struct {
		name    string
		reports []quakereport.Report
		fetched map[quakereport.Kind]time.Time
		now     string
		args    map[string]string
		want    string
	}{
		{name: "ranged one record", reports: one, args: quakeHour(), want: title + hour + oneLine + noWave + updated},
		{
			name: "significant survives eight local reports", reports: crowded, args: quakeHour(),
			want: title + hour +
				"12/23（週三）09:45" + body + tail +
				"12/23（週三）09:40" + body + tail +
				"12/23（週三）09:35" + body + tail +
				"12/23（週三）09:30" + body + tail +
				"12/23（週三）09:05" + body + "（顯著有感）\n" +
				"還有 4 筆未列出，可以縮小時間範圍再問\n" + noWave + updated,
		},
		{
			name: "no time lists the latest five", reports: crowded,
			want: title +
				"12/23（週三）09:45" + body + tail +
				"12/23（週三）09:40" + body + tail +
				"12/23（週三）09:35" + body + tail +
				"12/23（週三）09:30" + body + tail +
				"12/23（週三）09:25" + body + tail + noWave + updated,
		},
		{
			name: "missing magnitude and depth", reports: []quakereport.Report{noNumbers},
			want: title + "12/23（週三）10:01 規模未提供、深度未提供，" + h + tail + noWave + updated,
		},
		{
			name: "lifted tsunami", reports: append(slices.Clone(one), wave("1", "2026-12-23 08:00", "2026-12-23 08:10", "海嘯警報解除", "綠色")),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 海嘯警報解除，日本外海（解除）\n" + updated,
		},
		{
			name: "tsunami without a type", reports: append(slices.Clone(one), wave("1", "2026-12-23 08:00", "2026-12-23 08:10", " ", "紅色")),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 類型未提供，日本外海\n" + updated,
		},
		{
			name: "two reports of one tsunami keep the later seen",
			reports: append(slices.Clone(one),
				wave("1", "2026-12-23 08:00", "2026-12-23 09:00", "第二報", "紅色"),
				wave("1", "2026-12-23 08:00", "2026-12-23 08:10", "第一報", "紅色")),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 第二報，日本外海\n" + updated,
		},
		{
			name: "lifted report in the same batch", reports: batch("2026-12-23 08:10", "1", "2", "3"),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 第3報，日本外海（解除）\n" + updated,
		},
		{
			name: "serial with text beats a later seen time", reports: append(slices.Clone(one), lateNine, earlyTen),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 十，日本外海\n" + updated,
		},
		{
			name: "lifted wins without a serial", reports: batch("2026-12-23 08:10", "", ""),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 第報，日本外海（解除）\n" + updated,
		},
		{
			name:    "lifted report beyond ten",
			reports: beyondTen,
			want:    title + oneLine + "海嘯報告：12/23（週三）08:00 第19報，日本外海（解除）\n" + updated,
		},
		{
			name: "at most two tsunamis newest first",
			reports: append(slices.Clone(one),
				wave("1", "2026-12-21 08:00", "2026-12-21 08:10", "甲", "紅色"),
				wave("2", "2026-12-22 08:00", "2026-12-22 08:10", "乙", "紅色"),
				wave("3", "2026-12-23 08:00", "2026-12-23 08:10", "丙", "紅色")),
			want: title + oneLine + "海嘯報告：12/23（週三）08:00 丙，日本外海\n海嘯報告：12/22（週二）08:00 乙，日本外海\n" + updated,
		},
		{
			name: "range across Taipei midnight", reports: []quakereport.Report{local("2026-12-22 23:50")}, now: "2026-12-23 00:12",
			args: quakeArgs("2026-12-22 23:30", "2026-12-23 00:10"),
			want: title + "查詢範圍：12/22 23:30～12/23 00:10\n12/22（週二）23:50" + body + tail + noWave + updated,
		},
		{
			name: "older local fetch time", reports: one,
			fetched: fetched(func(m map[quakereport.Kind]time.Time) { m[quakereport.KindLocal] = quakeAt(t, "2026-12-23 09:50") }),
			want:    title + oneLine + noWave + "地震資料更新到 12/23 09:50；海嘯資料更新到 12/23 10:00",
		},
		{
			name: "local never fetched", reports: one,
			fetched: fetched(func(m map[quakereport.Kind]time.Time) { delete(m, quakereport.KindLocal) }),
			want:    title + oneLine + noWave + updated + "（小區域有感資料尚未取得）",
		},
		{
			name: "external text is flattened and capped", reports: []quakereport.Report{long, blank},
			want: title + "12/23（週三）10:01 規模 4.8、深度 12 公里，花蓮  外海" + strings.Repeat("遠", 54) + tail +
				"12/23（週三）09:50 規模 4.8、深度 12 公里，震央未提供" + tail + noWave + updated,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &quakeFakeReader{reports: tt.reports, fetched: tt.fetched}
			if r.fetched == nil {
				r.fetched = quakeFetched(t)
			}
			now := tt.now
			if now == "" {
				now = "2026-12-23 10:03"
			}
			if got := quakeAsk(t, quakeFixture(t, r, now), tt.args); got != tt.want {
				t.Errorf("reply =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// [F1223-23] 查無、過舊、讀取失敗分開講.
func TestQuakeReplyEmptyAndFailure(t *testing.T) {
	const (
		title    = "地震資料（全台，台灣時間）\n"
		hour     = "查詢範圍：12/23 09:03～12/23 10:03\n"
		ranged   = "這段時間目前沒有查到地震報告。報告通常晚於地震發布，可以稍後再問。\n"
		unranged = "目前沒有查到地震報告。報告通常晚於地震發布，可以稍後再問。\n"
		noWave   = "海嘯報告：目前沒有查到\n"
		updated  = "地震資料更新到 12/23 10:00；海嘯資料更新到 12/23 10:00"
		clipped  = "地震報告只保留最近 30 天，更早的查不到。\n"
		expired  = "地震報告只保留最近 30 天，這段時間已經查不到了。"
		failed   = "地震資料暫時讀取失敗，請稍後再試。"
	)
	outside := quakeRec(t, quakereport.KindLocal, "2026-12-23 08:00", quakeTestHualien)
	wave := quakeRec(t, quakereport.KindTsunami, "2026-12-23 08:00", "日本外海")
	wave.ReportType = "海嘯警報"
	without := func(k quakereport.Kind) map[quakereport.Kind]time.Time {
		m := quakeFetched(t)
		delete(m, k)
		return m
	}
	old := quakeArgs("2026-11-01 00:00", "2026-11-01 23:59")

	tests := []struct {
		name      string
		reports   []quakereport.Report
		fetched   map[quakereport.Kind]time.Time
		args      map[string]string
		fail      string
		block     bool
		want      string
		noReading bool
	}{
		{
			name: "empty range shows the latest outside it", reports: []quakereport.Report{outside}, args: quakeHour(),
			want: title + hour + ranged + "這段時間以外最近的一筆：12/23（週三）08:00 規模 4.8、深度 12 公里，" + quakeTestHualien + "（小區域有感）\n" +
				noWave + updated,
		},
		{name: "nothing at all", args: quakeHour(), want: title + hour + ranged + noWave + updated},
		{name: "nothing at all without time", want: title + unranged + noWave + updated},
		{
			name: "no quake but a tsunami", reports: []quakereport.Report{wave},
			want: title + unranged + "海嘯報告：12/23（週三）08:00 海嘯警報，日本外海\n" + updated,
		},
		{
			name: "tsunami never fetched", fetched: without(quakereport.KindTsunami),
			want: title + unranged + "地震資料更新到 12/23 10:00；海嘯資料尚未取得",
		},
		{name: "older than retention never reads", args: old, fail: "fetched", want: expired, noReading: true},
		{name: "range ending exactly at the retention edge", args: quakeArgs("2026-11-23 09:00", "2026-11-23 10:01"), want: expired, noReading: true},
		{
			name: "range ending one minute inside retention", args: quakeArgs("2026-11-23 09:00", "2026-11-23 10:02"),
			want: title + "查詢範圍：11/23 10:02～11/23 10:02\n" + clipped + ranged + noWave + updated,
		},
		{
			name: "range starting before the retention", args: quakeArgs("2026-11-01 00:00", "2026-11-30 23:59"),
			want: title + "查詢範圍：11/23 10:02～11/30 23:59\n" + clipped + ranged + noWave + updated,
		},
		{name: "fetched at fails", reports: []quakereport.Report{outside}, args: quakeHour(), fail: "fetched", want: failed},
		{name: "earthquake fails", reports: []quakereport.Report{outside}, args: quakeHour(), fail: "earthquake", want: failed},
		{name: "local fails", reports: []quakereport.Report{outside}, args: quakeHour(), fail: "local", want: failed},
		{name: "only tsunami fails", reports: []quakereport.Report{outside}, args: quakeHour(), fail: "tsunami", want: failed},
		{name: "latest fails", reports: []quakereport.Report{outside}, args: quakeHour(), fail: "latest", want: failed},
		{name: "combined query fails", reports: []quakereport.Report{outside}, fail: "all", want: failed},
		{name: "read times out", reports: []quakereport.Report{outside}, block: true, want: failed},
		{name: "earthquake never fetched", fetched: without(quakereport.KindEarthquake), want: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.block {
				old := quakeReadTimeout
				quakeReadTimeout = 50 * time.Millisecond
				t.Cleanup(func() { quakeReadTimeout = old })
			}
			r := &quakeFakeReader{reports: tt.reports, fetched: tt.fetched, fail: tt.fail, block: tt.block}
			if r.fetched == nil {
				r.fetched = quakeFetched(t)
			}
			got := quakeAsk(t, quakeFixture(t, r, "2026-12-23 10:02"), tt.args)
			if got != tt.want {
				t.Errorf("reply =\n%s\nwant\n%s", got, tt.want)
			}
			banned := []string{"沒有地震", "沒有發生"}
			if tt.want == failed {
				banned = append(banned, "沒有查到", "規模", "海嘯報告")
			}
			if tt.name == "tsunami never fetched" {
				banned = append(banned, "海嘯報告")
			}
			for _, s := range banned {
				if strings.Contains(got, s) {
					t.Errorf("reply must not contain %q:\n%s", s, got)
				}
			}
			if tt.noReading && r.calls != 0 {
				t.Errorf("reader calls = %d, want 0", r.calls)
			}
		})
	}
}

// [F1223-23] 現在不是整分時，印出的起點往上取整：不能包含其實沒查的那幾秒.
func TestQuakeRangeStartRoundsUp(t *testing.T) {
	r := &quakeFakeReader{fetched: quakeFetched(t)}
	f := quakeFixture(t, r, "2026-12-23 10:02")
	f.now = f.now.Add(40 * time.Second)
	got := quakeAsk(t, f, quakeArgs("2026-11-01 00:00", "2026-11-30 23:59"))
	if !strings.Contains(got, "查詢範圍：11/23 10:03～11/30 23:59\n") {
		t.Errorf("reply must start at the first whole minute kept:\n%s", got)
	}
}

// [F1223-24] AI 一句的白話檢查.
func TestQuakeAnswerRules(t *testing.T) {
	hualien := []string{quakeTestHualien}
	yilanTainan := []string{"宜蘭縣政府東方 45 公里 (位於臺灣東部海域)", "嘉義縣政府東南方 38 公里 (位於臺南市楠西區)"}
	eastSea := []string{"花蓮縣政府東南方 30 公里 (位於臺灣東部海域)"}
	shoufeng := []string{"花蓮縣政府南南西方 27.3 公里 (位於花蓮縣壽豐鄉)"}
	taitung := []string{"臺東縣政府東南方 30 公里"}
	pad := func(n int) string {
		const base = "有，花蓮外海有地震"
		return base + strings.Repeat("。", n-len([]rune(base)))
	}
	tests := []struct {
		name       string
		answer     string
		epicenters []string
		want       bool
	}{
		{"plain", "有，花蓮外海有地震。", hualien, true},
		{"county with suffix", "有，花蓮縣外海有地震。", hualien, true},
		{"tai variant in epicenter", "台東外海有地震", taitung, true},
		{"40 runes", pad(40), hualien, true},
		{"arabic digit", "花蓮有3起地震", hualien, false},
		{"fullwidth digit", "花蓮有３起地震", hualien, false},
		{"chinese numeral", "花蓮有三起地震", hualien, false},
		{"place named in the location note", "有，花蓮縣近海有地震。", []string{"臺灣東部海域 (位於花蓮縣近海)"}, true},
		{"township not listed", "有，板橋有地震。", hualien, false},
		{"whole country", "有，全台都有地震。", hualien, false},
		{"foreign sea", "有，日本外海有地震。", hualien, false},
		{"simplified county", "有，宜兰外海有地震。", hualien, false},
		{"simplified listed county", "有，花莲外海有地震。", hualien, false},
		{"reassurance", "有地震，请安心。", hualien, false},
		{"reassurance again", "有地震，可以安心。", hualien, false},
		{"simplified reassurance", "有地震，别担心。", hualien, false},
		{"damage", "有，花蓮外海有地震，已傳出災情。", hualien, false},
		{"evacuation", "有，花蓮外海有地震，請立即疏散。", hualien, false},
		{"small hours", "有，凌晨花蓮外海有地震。", hualien, false},
		{"invisible format character", "有，花蓮外海有地震\u202e。", hualien, false},
		{"no mention of an earthquake", "有，花蓮外海。", hualien, false},
		{"missing epicenter quoted", "震央未提供有地震", []string{"震央未提供"}, false},
		{"earthquake is over", "有，花蓮的地震都過了。", hualien, false},
		{"island name with a direction", "有，台灣南方近海有地震。", eastSea, false},
		{"whole island", "有，臺灣都有地震。", eastSea, false},
		{"nearby without a place", "有，附近有地震。", eastSea, false},
		{"sea area without a place", "有，海域都有地震。", eastSea, false},
		{"county government", "有，花蓮縣政府有地震。", eastSea, false},
		{"sea in the location note", "有，臺灣東部海域有地震。", eastSea, true},
		{"sea without the island name", "有，東部海域有地震。", eastSea, true},
		{"township in the location note", "有，花蓮縣壽豐鄉有地震。", shoufeng, true},
		{"short township", "有，壽豐發生了地震。", shoufeng, true},
		{"township with a land suffix", "有，花蓮縣壽豐鄉附近有地震。", shoufeng, true},
		{"sea off a county that shook on land", "有，花蓮外海有地震。", shoufeng, false},
		{"sea off a township", "有，壽豐外海有地震。", shoufeng, false},
		{"sea area of a county that shook on land", "有，花蓮縣海域有地震。", shoufeng, false},
		{"mountain township named after the sea", "有，台東外海有地震。", []string{"臺東縣政府西北方 50 公里 (位於臺東縣海端鄉)"}, false},
		{"county used only as a reference point", "有，嘉義有地震。", []string{"嘉義縣政府東南方 38 公里 (位於臺南市楠西區)"}, false},
		{"all of them in one listed place", "有，地震都在花蓮。", []string{quakeTestHualien, "宜蘭縣政府東方 45 公里 (位於臺灣東部海域)"}, false},
		{"place spliced from two reports", "有，宜蘭楠西有地震。", yilanTainan, false},
		{"places joined by of", "有，宜蘭的楠西有地震。", yilanTainan, false},                  // [F1224-41]
		{"places joined by at", "有，宜蘭在楠西有地震。", yilanTainan, false},                  // [F1224-41]
		{"of before the earthquake", "有，宜蘭的地震和楠西的地震。", yilanTainan, true},           // [F1224-41]
		{"county joined to its township", "有，花蓮壽豐有地震。", shoufeng, true},             // [F1224-40]
		{"full county with short township", "有，花蓮縣壽豐發生地震。", shoufeng, true},         // [F1224-40]
		{"short county with full township", "有，花蓮壽豐鄉有地震。", shoufeng, true},          // [F1224-40]
		{"county of its township", "有，花蓮縣的壽豐鄉有地震。", shoufeng, true},                 // [F1224-40]
		{"short county of its township", "有，花蓮的壽豐有地震。", shoufeng, true},             // [F1224-40]
		{"earthquake of one place at another", "有，宜蘭的地震在楠西。", yilanTainan, false},   // [F1224-41]
		{"township at its county", "有，花蓮在壽豐有地震。", shoufeng, true},                   // [F1224-41]
		{"earthquake of the county at its township", "有，花蓮的地震在壽豐。", shoufeng, true}, // [F1224-41]
		{"offshore quake spliced onto a township", "有，花蓮外海的地震在壽豐。", // [F1224-41] 外海只指海上那一筆
			[]string{"花蓮縣政府南南西方 27.3 公里 (位於花蓮縣壽豐鄉)", "花蓮縣政府東方 45 公里 (位於臺灣東部海域)"}, false},
		{"offshore and a township listed apart", "有，花蓮外海和壽豐有地震。", // [F1224-41]
			[]string{"花蓮縣政府南南西方 27.3 公里 (位於花蓮縣壽豐鄉)", "花蓮縣政府東方 45 公里 (位於臺灣東部海域)"}, true},
		{"two townships of one county", "有，花蓮壽豐秀林有地震。", // [F1224-41] 花蓮是共同的，壽豐與秀林不是同一筆
			[]string{"花蓮縣政府南方 27 公里 (位於花蓮縣壽豐鄉)", "花蓮縣政府北方 12 公里 (位於花蓮縣秀林鄉)"}, false},
		{"places split by a comma", "有，宜蘭有地震，楠西有地震。", yilanTainan, true}, // [F1224-41]
		{"two listed places", "有，宜蘭外海、楠西有地震。", yilanTainan, true},
		{"banned word inside a listed township", "有，大同鄉有地震。", []string{"宜蘭縣政府南方 40 公里 (位於宜蘭縣大同鄉)"}, false},
		{"negation", "花蓮沒有災情", hualien, false},
		{"time word", "剛剛花蓮有地震", hualien, false},
		{"size word", "花蓮有大地震", hualien, false},
		{"safety word", "花蓮很安全", hualien, false},
		{"county not listed", "宜蘭有地震", hualien, false},
		{"tai variant not listed", "臺中有地震", hualien, false},
		{"tsunami", "有海嘯", hualien, false},
		{"41 runes", pad(41), hualien, false},
		{"two lines", "花蓮有地震\n花蓮外海", hualien, false},
		{"line separator", "花蓮有地震\u2028花蓮外海", hualien, false},
		{"control character", "花蓮有地震\x07", hualien, false},
		{"empty", "", hualien, false},
		{"blank", "  ", hualien, false},
		{"scheme url", "花蓮有地震 https://example", hualien, false},
		{"bare domain", "花蓮有地震 cwa.gov.tw", hualien, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := quakeAnswerOK(tt.answer, tt.epicenters); got != tt.want {
				t.Errorf("quakeAnswerOK(%q) = %v, want %v", tt.answer, got, tt.want)
			}
		})
	}
	for _, w := range strings.Fields("不 沒 無 未 非 免 別 剛 今 昨 前 早 晚 現在 最近 大 小 強 弱 烈 輕 微 嚴重 安全 放心 平安 海嘯 没 无 刚 强 轻 严重 现在 海啸") {
		if quakeAnswerOK("花蓮地震"+w, hualien) {
			t.Errorf("an answer containing %q was accepted", w)
		}
	}
}

// quakeFakeAI 像 router 一樣拿原始 JSON 呼叫 accept；accept 回 false 就回失敗.
type quakeFakeAI struct {
	raw     string
	fail    bool
	calls   int
	system  string
	prompt  string
	timeout time.Duration
}

func (a *quakeFakeAI) CompleteJSON(ctx context.Context, system, prompt string, accept func(string) bool) (string, bool) {
	a.calls++
	a.system, a.prompt = system, prompt
	if d, ok := ctx.Deadline(); ok {
		a.timeout = time.Until(d)
	}
	if a.fail || !accept(a.raw) {
		return "", false
	}
	return a.raw, true
}

// [F1223-24] AI 一句的接線：合格印第一行，其他情況其餘每一行逐字不變；查無、過舊、失敗不叫也不扣.
func TestQuakeAnswerPrinted(t *testing.T) {
	const good = `{"answer":"有，花蓮外海有地震。"}`
	listed := []quakereport.Report{quakeRec(t, quakereport.KindLocal, "2026-12-23 10:01", quakeTestHualien)}
	// 讀到 6 筆、印 5 筆：最舊的宜蘭那筆沒被印出.
	crowded := []quakereport.Report{quakeRec(t, quakereport.KindEarthquake, "2026-12-23 09:50", quakeTestHualien)}
	for _, at := range []string{"09:40", "09:35", "09:30", "09:25"} {
		crowded = append(crowded, quakeRec(t, quakereport.KindLocal, "2026-12-23 "+at, quakeTestHualien))
	}
	crowded = append(crowded, quakeRec(t, quakereport.KindLocal, "2026-12-23 09:10", "宜蘭縣政府東方 10 公里"))
	yilan := `{"answer":"有，宜蘭外海有地震。"}`

	askText := func(t *testing.T, text string, ai *quakeFakeAI) (string, *legacyGoldenFixture) {
		t.Helper()
		f := quakeFixture(t, &quakeFakeReader{reports: listed, fetched: quakeFetched(t)}, "2026-12-23 10:03")
		f.h.WithLimits(&DailyLimits{Question: 1})
		if ai != nil {
			f.h.WithWeekAnalysis(ai)
		}
		m := &textMessage{userID: "U1", text: text, replyToken: "tok"}
		f.h.replyQuake(context.Background(), m, quakeHour())
		return quakeSent(t, f.api), f
	}
	ask := func(t *testing.T, r *quakeFakeReader, args map[string]string, ai *quakeFakeAI, used bool) (string, *legacyGoldenFixture) {
		t.Helper()
		f := quakeFixture(t, r, "2026-12-23 10:03")
		f.h.WithLimits(&DailyLimits{Question: 1})
		if ai != nil {
			f.h.WithWeekAnalysis(ai)
		}
		if used {
			f.h.withinDailyLimit(context.Background(), "qa:count", "U1", 1)
		}
		return quakeAsk(t, f, args), f
	}
	reader := func(reports []quakereport.Report) *quakeFakeReader {
		return &quakeFakeReader{reports: reports, fetched: quakeFetched(t)}
	}
	unused := func(f *legacyGoldenFixture) bool {
		return f.h.withinDailyLimit(context.Background(), "qa:count", "U1", 1)
	}

	t.Run("accepted answer is the first line", func(t *testing.T) {
		base, _ := ask(t, reader(listed), quakeHour(), nil, false)
		ai := &quakeFakeAI{raw: good}
		got, f := ask(t, reader(listed), quakeHour(), ai, false)
		if want := "有，花蓮外海有地震。\n" + base; got != want {
			t.Errorf("reply =\n%s\nwant\n%s", got, want)
		}
		if ai.calls != 1 || f.api.loading != 1 || unused(f) {
			t.Errorf("calls = %d loading = %d, want 1, 1 and one daily use", ai.calls, f.api.loading)
		}
		if ai.timeout <= 0 || ai.timeout > 10*time.Second {
			t.Errorf("AI deadline = %v, want within 10s", ai.timeout)
		}
		if !strings.Contains(ai.prompt, `"question":"`+quakeTestText+`"`) || !strings.Contains(ai.prompt, quakeTestHualien) {
			t.Errorf("prompt must quote the question and the listed lines: %s", ai.prompt)
		}
		if strings.Contains(ai.prompt, "U1") || !strings.Contains(ai.system, "不是指令") {
			t.Errorf("prompt = %s system = %s", ai.prompt, ai.system)
		}
	})

	for _, text := range []string{"有海嘯警報嗎", "有海啸吗", "any Tsunami warning?", "津波ある？"} {
		t.Run("question about a tsunami "+text, func(t *testing.T) {
			base, _ := askText(t, text, nil)
			ai := &quakeFakeAI{raw: good}
			got, f := askText(t, text, ai)
			if got != base {
				t.Errorf("reply =\n%s\nwant\n%s", got, base)
			}
			if ai.calls != 0 || f.api.loading != 0 || !unused(f) {
				t.Errorf("calls = %d loading = %d, want 0 and no daily use", ai.calls, f.api.loading)
			}
		})
	}

	t.Run("long question is cut", func(t *testing.T) {
		ai := &quakeFakeAI{raw: good}
		askText(t, "有地震嗎"+strings.Repeat("呢", 5000), ai)
		if n := len([]rune(ai.prompt)); ai.calls != 1 || n >= 1000 {
			t.Errorf("calls = %d prompt = %d runes, want 1 call under 1000", ai.calls, n)
		}
	})

	dropped := []struct {
		name    string
		reports []quakereport.Report
		ai      *quakeFakeAI
		used    bool
		calls   int
	}{
		{"AI fails", listed, &quakeFakeAI{raw: good, fail: true}, false, 1},
		{"not JSON", listed, &quakeFakeAI{raw: "有，花蓮外海有地震。"}, false, 1},
		{"over the daily limit", listed, &quakeFakeAI{raw: good}, true, 0},
		{"county not among the epicenters", listed, &quakeFakeAI{raw: yilan}, false, 1},
		{"county only in an unprinted row", crowded, &quakeFakeAI{raw: yilan}, false, 1},
	}
	for _, tt := range dropped {
		t.Run(tt.name, func(t *testing.T) {
			base, _ := ask(t, reader(tt.reports), quakeHour(), nil, false)
			got, _ := ask(t, reader(tt.reports), quakeHour(), tt.ai, tt.used)
			if got != base {
				t.Errorf("reply =\n%s\nwant\n%s", got, base)
			}
			if tt.ai.calls != tt.calls {
				t.Errorf("AI calls = %d, want %d", tt.ai.calls, tt.calls)
			}
		})
	}

	broken := reader(listed)
	broken.fail = "earthquake"
	silent := []struct {
		name string
		r    *quakeFakeReader
		args map[string]string
	}{
		{"not found", reader(nil), quakeHour()},
		{"no time range", reader(listed), nil}, // [F1224-42]
		{"expired", reader(listed), quakeArgs("2026-11-01 00:00", "2026-11-01 23:59")},
		{"read failure", broken, quakeHour()},
	}
	for _, tt := range silent {
		t.Run(tt.name, func(t *testing.T) {
			ai := &quakeFakeAI{raw: good}
			_, f := ask(t, tt.r, tt.args, ai, false)
			if ai.calls != 0 || f.api.loading != 0 || !unused(f) {
				t.Errorf("calls = %d loading = %d, want 0 and no daily use", ai.calls, f.api.loading)
			}
		})
	}
}
