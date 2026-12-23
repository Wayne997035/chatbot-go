package alert

import (
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/storage/database/quakereport"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	quakeDS   = "E-A0015-001"
	tsunamiDS = "E-A0014-001"

	tenMinutesAgo = "2026-11-02 20:50:00"
	fourHoursAgo  = "2026-11-02 17:00:00"
)

// fakeReportStore 記憶體版存檔端：以 Key 存 Report，已存在就更新、不算新增.
type fakeReportStore struct {
	mu        sync.Mutex
	data      map[string]quakereport.Report
	saves     int
	marks     map[quakereport.Kind]int
	remaining []time.Duration // 每次呼叫時 ctx 的剩餘期限；沒有期限記 -1
	saveErr   error
	markErr   error
	blockSave bool
	blockMark bool
	onSave    func()
}

func newReportStore() *fakeReportStore {
	return &fakeReportStore{data: map[string]quakereport.Report{}, marks: map[quakereport.Kind]int{}}
}

func (s *fakeReportStore) enter(ctx context.Context) {
	left := time.Duration(-1)
	if d, ok := ctx.Deadline(); ok {
		left = time.Until(d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remaining = append(s.remaining, left)
}

func (s *fakeReportStore) Save(ctx context.Context, reports []quakereport.Report) ([]string, error) {
	s.enter(ctx)
	if s.onSave != nil {
		s.onSave()
	}
	if s.blockSave {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	if s.saveErr != nil {
		return nil, s.saveErr
	}
	var added []string
	for i := range reports {
		if _, ok := s.data[reports[i].Key]; !ok {
			added = append(added, reports[i].Key)
		}
		s.data[reports[i].Key] = reports[i]
	}
	return added, nil
}

func (s *fakeReportStore) MarkFetched(ctx context.Context, kind quakereport.Kind, _ time.Time) error {
	s.enter(ctx)
	if s.blockMark {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks[kind]++
	return s.markErr
}

func (s *fakeReportStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data)
}

func (s *fakeReportStore) marked(kind quakereport.Kind) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.marks[kind]
}

// tsunamiSpec 一筆海嘯報告.
type tsunamiSpec struct {
	no       int
	reportNo string
	color    string
	origin   string
}

func tsunamiBody(specs ...tsunamiSpec) string {
	items := make([]string, 0, len(specs))
	for _, s := range specs {
		items = append(items, fmt.Sprintf(`{"TsunamiNo":%d,"ReportNo":%q,"ReportColor":%q,"ReportType":"海嘯警報","ReportContent":"沿海注意",`+
			`"EarthquakeInfo":{"OriginTime":%q,"FocalDepth":20,"Epicenter":{"Location":"東部海域"},"EarthquakeMagnitude":{"MagnitudeValue":7.1}}}`,
			s.no, s.reportNo, s.color, s.origin))
	}
	return `{"success":"true","records":{"Tsunami":[` + strings.Join(items, ",") + `]}}`
}

func yellowTsunami() string {
	return tsunamiBody(tsunamiSpec{no: 7, reportNo: "1", color: "黃色", origin: tenMinutesAgo})
}

// newStoreChecker 帶假存檔端的檢查器.
func newStoreChecker(t *testing.T, f *routeFeed, subs *fakeSubs, n *fakeNotifier, store *fakeReportStore) *Checker {
	t.Helper()
	return newFeedChecker(t, f, subs, n, nil).WithReportStore(store)
}

func mustCheck(t *testing.T, check func(context.Context) error) {
	t.Helper()
	if err := check(context.Background()); err != nil {
		t.Fatalf("check: %v", err)
	}
}

// [F1223-05] 沒有人訂閱照抓照存、不推播；存檔的期限預設 10 秒.
func TestQuakesStoredWithoutSubscribers(t *testing.T) {
	assertDeadlines := func(t *testing.T, s *fakeReportStore) {
		t.Helper()
		for _, left := range s.remaining {
			if left <= 5*time.Second || left > 10*time.Second {
				t.Errorf("store call deadline = %v, want within (5s, 10s]", left)
			}
		}
	}
	t.Run("both schedules", func(t *testing.T) {
		f := newRouteFeed(t)
		f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tenMinutesAgo}, quakeSpec{no: 115002, origin: fourHoursAgo}))
		f.set(tsunamiDS, yellowTsunami())
		n, s := newNotifier(), newReportStore()
		c := newStoreChecker(t, f, &fakeSubs{}, n, s)

		mustCheck(t, c.CheckEarthquakes)
		mustCheck(t, c.CheckTsunami)

		if s.count() != 3 || len(n.pushes) != 0 {
			t.Errorf("stored = %d, pushes = %v; want 3 stored and no push", s.count(), n.pushes)
		}
		assertDeadlines(t, s)
	})
	t.Run("tsunami schedule only", func(t *testing.T) {
		f := newRouteFeed(t)
		f.set(tsunamiDS, yellowTsunami())
		n, s := newNotifier(), newReportStore()
		c := newStoreChecker(t, f, &fakeSubs{}, n, s)

		mustCheck(t, c.CheckTsunami)

		if s.count() != 1 || s.marked(quakereport.KindTsunami) != 1 || len(n.pushes) != 0 {
			t.Errorf("stored = %d, marks = %d, pushes = %v; want 1, 1, none", s.count(), s.marked(quakereport.KindTsunami), n.pushes)
		}
		assertDeadlines(t, s)
	})
}

// [F1223-05] 查訂閱失敗：照抓照存、不推播，錯誤仍回傳.
func TestSubscriberLookupFailureStillStores(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check func(*Checker, context.Context) error
	}{
		{"earthquakes", (*Checker).CheckEarthquakes},
		{"tsunami", (*Checker).CheckTsunami},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRouteFeed(t)
			f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tenMinutesAgo}))
			f.set(tsunamiDS, yellowTsunami())
			lookup := errors.New("mongo down")
			n, s := newNotifier(), newReportStore()
			c := newStoreChecker(t, f, &fakeSubs{err: lookup}, n, s)

			err := tc.check(c, context.Background())

			if !errors.Is(err, lookup) {
				t.Errorf("err = %v, want it to wrap the lookup error", err)
			}
			if s.count() == 0 || len(n.pushes) != 0 {
				t.Errorf("stored = %d, pushes = %v; want stored and no push", s.count(), n.pushes)
			}
		})
	}
}

// [F1223-06] 報告欄位、台灣時間轉 UTC、解析不了與超過保留期的不存.
func TestStoredReportFields(t *testing.T) {
	quakeReport := func(no int, origin time.Time) quakereport.Report {
		return quakereport.Report{
			Key: fmt.Sprintf("eq:%d", no), Kind: quakereport.KindEarthquake, ReportNo: fmt.Sprint(no), OriginTime: origin,
			Magnitude: 5.8, DepthKM: 10, Epicenter: "花蓮縣政府東方 20 公里", Content: "花蓮縣近海地震",
			FirstSeenAt: checkNow, UpdatedAt: checkNow,
		}
	}
	tsunamiReport := func(serial string, origin time.Time) quakereport.Report {
		return quakereport.Report{
			Key: "ts:7:" + serial, Kind: quakereport.KindTsunami, ReportNo: "7", Serial: serial, OriginTime: origin,
			Magnitude: 7.1, DepthKM: 20, Epicenter: "東部海域", ReportType: "海嘯警報", ReportColor: "黃色", Content: "沿海注意",
			FirstSeenAt: checkNow, UpdatedAt: checkNow,
		}
	}
	tenAgoUTC := time.Date(2026, 11, 2, 12, 50, 0, 0, time.UTC)

	for _, tc := range []struct {
		name    string
		quakes  string
		tsunami string
		want    []quakereport.Report
	}{
		{
			name:   "taiwan time becomes UTC",
			quakes: quakeBody(quakeSpec{no: 115001, origin: "2026-11-02 00:05:00"}),
			want:   []quakereport.Report{quakeReport(115001, time.Date(2026, 11, 1, 16, 5, 0, 0, time.UTC))},
		},
		{
			name: "two reports of one tsunami",
			tsunami: tsunamiBody(
				tsunamiSpec{no: 7, reportNo: "1", color: "黃色", origin: tenMinutesAgo},
				tsunamiSpec{no: 7, reportNo: "2", color: "黃色", origin: tenMinutesAgo}),
			want: []quakereport.Report{tsunamiReport("1", tenAgoUTC), tsunamiReport("2", tenAgoUTC)},
		},
		{
			name:   "unparsable time is skipped",
			quakes: quakeBody(quakeSpec{no: 115001, origin: "bad time"}, quakeSpec{no: 115002, origin: tenMinutesAgo}),
			want:   []quakereport.Report{quakeReport(115002, tenAgoUTC)},
		},
		{
			name:   "older than the retention is skipped",
			quakes: quakeBody(quakeSpec{no: 115001, origin: "2026-10-02 20:00:00"}, quakeSpec{no: 115002, origin: tenMinutesAgo}),
			want:   []quakereport.Report{quakeReport(115002, tenAgoUTC)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRouteFeed(t)
			if tc.quakes != "" {
				f.set(quakeDS, tc.quakes)
			}
			if tc.tsunami != "" {
				f.set(tsunamiDS, tc.tsunami)
			}
			s := newReportStore()
			c := newStoreChecker(t, f, &fakeSubs{}, newNotifier(), s)

			mustCheck(t, c.CheckEarthquakes)
			mustCheck(t, c.CheckTsunami)

			if s.count() != len(tc.want) {
				t.Fatalf("stored %d reports (%+v), want %d", s.count(), s.data, len(tc.want))
			}
			for i := range tc.want {
				if got := s.data[tc.want[i].Key]; !reflect.DeepEqual(got, tc.want[i]) {
					t.Errorf("report %s:\n got %+v\nwant %+v", tc.want[i].Key, got, tc.want[i])
				}
			}
		})
	}
}

// [F1223-06] 同一批的多報共用一個首次看到的時間，不會因為處理先後差幾毫秒.
func TestOneBatchSharesFirstSeen(t *testing.T) {
	f := newRouteFeed(t)
	f.set(tsunamiDS, tsunamiBody(
		tsunamiSpec{no: 7, reportNo: "2", color: "綠色", origin: tenMinutesAgo},
		tsunamiSpec{no: 7, reportNo: "1", color: "黃色", origin: tenMinutesAgo}))
	s := newReportStore()
	c := newStoreChecker(t, f, &fakeSubs{}, newNotifier(), s)
	now := checkNow
	c.now = func() time.Time { now = now.Add(time.Millisecond); return now }

	mustCheck(t, c.CheckTsunami)

	if a, b := s.data["ts:7:1"].FirstSeenAt, s.data["ts:7:2"].FirstSeenAt; a.IsZero() || !a.Equal(b) {
		t.Errorf("first seen = %v and %v, want the same time", a, b)
	}
}

// [F1223-06] 回應裡的地震全部存，不受推播筆數限制.
func TestAllFetchedQuakesStored(t *testing.T) {
	f := newRouteFeed(t)
	specs := make([]quakeSpec, 0, 8)
	for i := range 8 {
		specs = append(specs, quakeSpec{no: 115001 + i, origin: fourHoursAgo})
	}
	f.set(quakeDS, quakeBody(specs...))
	s := newReportStore()
	c := newFeedChecker(t, f, &fakeSubs{}, newNotifier(), func(cfg *config.Config) { cfg.Alert.EarthquakeLimit = 2 }).WithReportStore(s)

	mustCheck(t, c.CheckEarthquakes)

	if s.count() != len(specs) {
		t.Errorf("stored = %d, want %d", s.count(), len(specs))
	}
}

// [F1223-06] 綠色海嘯（解除）要存、不推.
func TestGreenTsunamiStoredNotPushed(t *testing.T) {
	f := newRouteFeed(t)
	f.set(tsunamiDS, tsunamiBody(tsunamiSpec{no: 7, reportNo: "2", color: "綠色", origin: tenMinutesAgo}))
	n, s := newNotifier(), newReportStore()
	c := newStoreChecker(t, f, quakeSubs(), n, s)

	mustCheck(t, c.CheckTsunami)

	if got := s.data["ts:7:2"].ReportColor; got != "綠色" {
		t.Errorf("stored green report color = %q, want 綠色", got)
	}
	if len(n.pushes) != 0 {
		t.Errorf("green tsunami pushed: %v", n.pushes)
	}
}

// [F1223-07] 存檔失敗不影響推播，錯誤回傳、新鮮度不前進.
func TestStoreFailureStillPushes(t *testing.T) {
	t.Run("earthquakes", func(t *testing.T) {
		f := newRouteFeed(t)
		f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tenMinutesAgo}))
		n, s := newNotifier(), newReportStore()
		s.saveErr = errors.New("write refused")
		c := newStoreChecker(t, f, quakeSubs(), n, s)

		err := c.CheckEarthquakes(context.Background())

		if err == nil || !strings.Contains(err.Error(), "store earthquake reports") {
			t.Errorf("err = %v, want store earthquake reports", err)
		}
		if got := n.count("U1", "[地震報告]"); got != 1 {
			t.Errorf("earthquake pushes = %d, want 1", got)
		}
		if got := s.marked(quakereport.KindEarthquake) + s.marked(quakereport.KindTsunami); got != 0 {
			t.Errorf("MarkFetched calls = %d, want 0", got)
		}
	})
	t.Run("tsunami", func(t *testing.T) {
		f := newRouteFeed(t)
		f.set(tsunamiDS, yellowTsunami())
		n, s := newNotifier(), newReportStore()
		s.saveErr = errors.New("write refused")
		c := newStoreChecker(t, f, quakeSubs(), n, s)

		err := c.CheckTsunami(context.Background())

		if err == nil || !strings.Contains(err.Error(), "store") {
			t.Errorf("err = %v, want a store error", err)
		}
		if got := n.count("U1", "[海嘯警報]"); got != 1 {
			t.Errorf("tsunami pushes = %d, want 1", got)
		}
		if got := s.marked(quakereport.KindTsunami); got != 0 {
			t.Errorf("MarkFetched calls = %d, want 0", got)
		}
	})
	t.Run("freshness failure still checks tsunami", func(t *testing.T) {
		f := newRouteFeed(t)
		f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tenMinutesAgo}))
		s := newReportStore()
		s.markErr = errors.New("write refused")
		c := newStoreChecker(t, f, &fakeSubs{}, newNotifier(), s)

		err := c.CheckEarthquakes(context.Background())

		if err == nil || !strings.Contains(err.Error(), "store") {
			t.Errorf("err = %v, want a store error", err)
		}
		if got := f.count(tsunamiDS); got != 1 {
			t.Errorf("tsunami fetches = %d, want 1", got)
		}
	})
}

// [F1223-07] 抓到並存好（含 0 筆）才更新新鮮度.
func TestFetchedAtMarkedOnlyAfterSave(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)

	bad, good := quakeSpec{no: 115001, origin: "bad time"}, quakeSpec{no: 115002, origin: tenMinutesAgo}
	for _, tc := range []struct {
		name    string
		baseURL string // 空字串用假氣象署
		quakes  []quakeSpec
		want    int
		stored  int
		wantErr bool
	}{
		{name: "empty response", want: 1},
		{name: "weather bureau returns 500", baseURL: failing.URL, want: 0, wantErr: true},
		{name: "only an unparsable time", quakes: []quakeSpec{bad}, want: 0},
		{name: "one unparsable time among good ones", quakes: []quakeSpec{bad, good}, want: 0, stored: 1},
		{name: "only a report past the retention", quakes: []quakeSpec{{no: 115001, origin: "2026-10-02 20:00:00"}}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newReportStore(), newRouteFeed(t)
			if tc.quakes != nil {
				f.set(quakeDS, quakeBody(tc.quakes...))
			}
			c := newFeedChecker(t, f, &fakeSubs{}, newNotifier(), func(cfg *config.Config) {
				if tc.baseURL != "" {
					cfg.Weather.CWABaseURL = tc.baseURL
				}
			}).WithReportStore(s)

			err := c.CheckEarthquakes(context.Background())

			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got := s.marked(quakereport.KindEarthquake); got != tc.want {
				t.Errorf("MarkFetched(earthquake) calls = %d, want %d", got, tc.want)
			}
			if s.count() != tc.stored {
				t.Errorf("stored = %d, want %d", s.count(), tc.stored)
			}
		})
	}

	t.Run("tsunami with an unparsable time", func(t *testing.T) {
		s, f := newReportStore(), newRouteFeed(t)
		f.set(tsunamiDS, tsunamiBody(tsunamiSpec{no: 7, reportNo: "1", color: "黃色", origin: "bad time"}))
		mustCheck(t, newStoreChecker(t, f, &fakeSubs{}, newNotifier(), s).CheckTsunami)
		if got := s.marked(quakereport.KindTsunami); got != 0 {
			t.Errorf("MarkFetched(tsunami) calls = %d, want 0", got)
		}
	})
}

// [F1223-08] 沒有訂閱者時，新存的地震也順查一次海嘯；過舊的不查.
func TestNewQuakeTriggersTsunamiWithoutSubscribers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
		want   int
	}{
		{"ten minutes old", tenMinutesAgo, 1},
		{"four hours old", fourHoursAgo, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRouteFeed(t)
			f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tc.origin}))
			f.set(tsunamiDS, yellowTsunami())
			n, s := newNotifier(), newReportStore()
			c := newStoreChecker(t, f, &fakeSubs{}, n, s)

			for range 2 {
				mustCheck(t, c.CheckEarthquakes)
				if got := f.count(tsunamiDS); got != tc.want {
					t.Errorf("tsunami fetches = %d, want %d", got, tc.want)
				}
			}
			if s.count() != 1+tc.want || len(n.pushes) != 0 {
				t.Errorf("stored = %d, pushes = %v; want %d stored and no push", s.count(), n.pushes, 1+tc.want)
			}
		})
	}
}

// [F1223-08] 查訂閱失敗那輪不佔觸發鍵：下一輪仍查海嘯並推播.
func TestTsunamiStillPushedAfterLookupFailure(t *testing.T) {
	f := newRouteFeed(t)
	f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tenMinutesAgo}))
	f.set(tsunamiDS, yellowTsunami())
	subs, n := quakeSubs(), newNotifier()
	subs.err = errors.New("mongo down")
	c := newStoreChecker(t, f, subs, n, newReportStore())

	if err := c.CheckEarthquakes(context.Background()); err == nil {
		t.Fatal("first round: want the lookup error")
	}
	subs.err = nil
	mustCheck(t, c.CheckEarthquakes)

	if got := n.count("U1", "[海嘯警報]"); got != 1 {
		t.Errorf("tsunami pushes = %d, want 1", got)
	}
}

// [F1223-07] 寫入卡住只吃掉存檔自己的期限，推播照常且排在存檔之前.
func TestSlowStoreDoesNotBlockPush(t *testing.T) {
	for _, tc := range []struct {
		name      string
		blockSave bool
		blockMark bool
	}{
		{name: "save hangs", blockSave: true},
		{name: "mark fetched hangs", blockMark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRouteFeed(t)
			f.set(quakeDS, quakeBody(quakeSpec{no: 115001, origin: tenMinutesAgo}))
			f.set(tsunamiDS, yellowTsunami())
			n, s := newNotifier(), newReportStore()
			s.blockSave, s.blockMark = tc.blockSave, tc.blockMark
			var atSave [][2]int // 每次進入 Save 時 U1 已收到的地震、海嘯則數
			s.onSave = func() {
				atSave = append(atSave, [2]int{n.count("U1", "[地震報告]"), n.count("U1", "[海嘯警報]")})
			}
			c := newStoreChecker(t, f, quakeSubs(), n, s)
			c.storeTimeout = 50 * time.Millisecond

			for _, check := range []func(context.Context) error{c.CheckEarthquakes, c.CheckTsunami} {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				start := time.Now()
				err := check(ctx)
				cancel()
				if took := time.Since(start); took > 2*time.Second {
					t.Errorf("check returned after %v, want under 2s", took)
				}
				if err == nil || !strings.Contains(err.Error(), "store") {
					t.Errorf("err = %v, want a store error", err)
				}
			}

			if quake, tsunami := n.count("U1", "[地震報告]"), n.count("U1", "[海嘯警報]"); quake != 1 || tsunami != 1 {
				t.Errorf("pushes: earthquake %d, tsunami %d; want 1 and 1", quake, tsunami)
			}
			if len(atSave) == 0 || atSave[0] != [2]int{1, 1} {
				t.Errorf("pushes on entering Save = %v, want the first to be {1 1}", atSave)
			}
		})
	}
}
