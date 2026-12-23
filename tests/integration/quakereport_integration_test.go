package integration

import (
	"chatbot-go/internal/storage/database/quakereport"
	"context"
	"slices"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func itReport(key string, kind quakereport.Kind, origin time.Time) quakereport.Report {
	seen := time.Now().UTC().Truncate(time.Second)
	return quakereport.Report{
		Key: key, Kind: kind, ReportNo: "115001", Serial: "1", OriginTime: origin, Magnitude: 5.8, DepthKM: 10,
		Epicenter: "花蓮縣近海", ReportType: "地震報告", ReportColor: "黃色", Content: "內文", FirstSeenAt: seen, UpdatedAt: seen,
	}
}

func saveReports(t *testing.T, s *quakereport.MongoStore, reports ...quakereport.Report) []string {
	t.Helper()
	added, err := s.Save(context.Background(), reports)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	return added
}

// [F1223-01] 依 Key upsert：重存不新增、FirstSeenAt 只寫一次.
func TestQuakeStoreSave(t *testing.T) {
	db := getTestDB(t)
	s := quakereport.NewMongoStore(db)
	ctx := context.Background()
	coll := db.Collection(quakereport.CollectionName)
	origin := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	first := itReport("eq:1", quakereport.KindEarthquake, origin)
	if added := saveReports(t, s, first); !slices.Equal(added, []string{"eq:1"}) {
		t.Errorf("first save added = %v, want [eq:1]", added)
	}

	second := first
	second.Magnitude = 6.3
	second.FirstSeenAt = first.FirstSeenAt.Add(time.Hour)
	second.UpdatedAt = second.FirstSeenAt
	if added := saveReports(t, s, second); len(added) != 0 {
		t.Errorf("second save added = %v, want none", added)
	}
	var got []quakereport.Report
	cur, err := coll.Find(ctx, bson.M{})
	if err != nil {
		t.Fatal(err)
	}
	if err := cur.All(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("documents = %d, want 1", len(got))
	}
	if got[0].Magnitude != 6.3 {
		t.Errorf("magnitude = %v, want 6.3", got[0].Magnitude)
	}
	if !got[0].FirstSeenAt.Equal(first.FirstSeenAt) {
		t.Errorf("FirstSeenAt = %v, want the first value %v", got[0].FirstSeenAt, first.FirstSeenAt)
	}
	assertSameReport(t, &got[0], &second, first.FirstSeenAt)

	added := saveReports(t, s, second, itReport("eq:2", quakereport.KindEarthquake, origin))
	if !slices.Equal(added, []string{"eq:2"}) {
		t.Errorf("mixed batch added = %v, want [eq:2]", added)
	}

	if added, err := s.Save(ctx, []quakereport.Report{}); added != nil || err != nil {
		t.Errorf("empty save = %v, %v; want nil, nil", added, err)
	}
}

// assertSameReport 每個欄位都寫得進、讀得回；時間用 Equal 比.
func assertSameReport(t *testing.T, got, want *quakereport.Report, firstSeen time.Time) {
	t.Helper()
	if !got.OriginTime.Equal(want.OriginTime) || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("times = %v / %v, want %v / %v", got.OriginTime, got.UpdatedAt, want.OriginTime, want.UpdatedAt)
	}
	same := *got
	same.OriginTime, same.UpdatedAt, same.FirstSeenAt = want.OriginTime, want.UpdatedAt, want.FirstSeenAt
	if same != *want {
		t.Errorf("stored report:\n got %+v\nwant %+v (first seen %v)", same, *want, firstSeen)
	}
}

// [F1223-02] 種類、時間範圍、保留期、排序、筆數上限與總數.
func TestQuakeStoreFind(t *testing.T) {
	db := getTestDB(t)
	s := quakereport.NewMongoStore(db)
	ctx := context.Background()
	// 先拿掉 TTL 索引：31 天前那筆不能靠清理時機才查不到.
	if err := db.Collection(quakereport.CollectionName).Indexes().DropOne(ctx, "originTime_1"); err != nil {
		t.Fatalf("drop ttl index: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	day := 24 * time.Hour
	t1, t2, t3 := now.Add(-3*day), now.Add(-2*day), now.Add(-day)
	saveReports(t, s,
		itReport("eq:1", quakereport.KindEarthquake, t1),
		itReport("eq:2", quakereport.KindEarthquake, t2),
		itReport("eq:3", quakereport.KindEarthquake, t3),
		itReport("ts:1:1", quakereport.KindTsunami, t2),
		itReport("eq:old", quakereport.KindEarthquake, now.Add(-31*day)),
	)
	quakes := []quakereport.Kind{quakereport.KindEarthquake}

	for _, tc := range []struct {
		name  string
		query quakereport.Query
		want  []string
		total int
	}{
		{"earthquake only", quakereport.Query{Kinds: quakes, Limit: 10}, []string{"eq:3", "eq:2", "eq:1"}, 3},
		{"from is inclusive", quakereport.Query{Kinds: quakes, From: t2, Limit: 10}, []string{"eq:3", "eq:2"}, 2},
		{"to is exclusive", quakereport.Query{Kinds: quakes, To: t3, Limit: 10}, []string{"eq:2", "eq:1"}, 2},
		{"limit keeps the newest", quakereport.Query{Kinds: quakes, Limit: 2}, []string{"eq:3", "eq:2"}, 3},
		{"limit zero is unlimited", quakereport.Query{Kinds: quakes}, []string{"eq:3", "eq:2", "eq:1"}, 3},
		{"from before the retention", quakereport.Query{Kinds: quakes, From: now.Add(-40 * day)}, []string{"eq:3", "eq:2", "eq:1"}, 3},
		{"no kinds", quakereport.Query{}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := s.Find(ctx, tc.query)
			if err != nil {
				t.Fatalf("find: %v", err)
			}
			var keys []string
			for i := range page.Items {
				keys = append(keys, page.Items[i].Key)
			}
			if !slices.Equal(keys, tc.want) || page.Total != tc.total {
				t.Errorf("keys = %v total = %d, want %v total %d", keys, page.Total, tc.want, tc.total)
			}
		})
	}
}

// [F1223-03] key 唯一索引、originTime TTL 30 天.
func TestQuakeStoreIndexes(t *testing.T) {
	db := getTestDB(t)
	quakereport.NewMongoStore(db)

	specs, err := db.Collection(quakereport.CollectionName).Indexes().ListSpecifications(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var unique bool
	var ttl int32 = -1
	for _, sp := range specs {
		var keys bson.D
		if err := bson.Unmarshal(sp.KeysDocument, &keys); err != nil {
			t.Fatal(err)
		}
		switch {
		case len(keys) == 1 && keys[0].Key == "key":
			unique = sp.Unique != nil && *sp.Unique
		case len(keys) == 1 && keys[0].Key == "originTime" && sp.ExpireAfterSeconds != nil:
			ttl = *sp.ExpireAfterSeconds
		}
	}
	if !unique {
		t.Error("key index is not unique")
	}
	if ttl != 2592000 {
		t.Errorf("originTime expireAfterSeconds = %d, want 2592000", ttl)
	}
}

// [F1223-04] 新鮮度：一個種類一筆，重寫覆蓋.
func TestQuakeStoreFetchedAt(t *testing.T) {
	s := quakereport.NewMongoStore(getTestDB(t))
	ctx := context.Background()

	got, err := s.FetchedAt(ctx)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("before any mark = %v, %v; want an empty non-nil map", got, err)
	}

	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	second := first.Add(time.Minute)
	for _, at := range []time.Time{first, second} {
		if err := s.MarkFetched(ctx, quakereport.KindEarthquake, at); err != nil {
			t.Fatalf("mark: %v", err)
		}
	}
	got, err = s.FetchedAt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at, ok := got[quakereport.KindEarthquake]
	if !ok || len(got) != 1 || !at.Equal(second) {
		t.Errorf("fetched at = %v, want only earthquake at %v", got, second)
	}
}
