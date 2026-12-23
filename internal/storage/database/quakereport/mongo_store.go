package quakereport

import (
	"chatbot-go/internal/storage/dblog"
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// CollectionName [F1223-01] 報告集合（沒有任何使用者資料、無跨集合參照）.
const CollectionName = "quake_reports"

// fetchCollectionName [F1223-04] 各種類最後成功抓取時間的集合；一個種類一個文件（_id 就是 kind）.
const fetchCollectionName = "quake_fetches"

// indexTimeout 建索引的時間上限.
const indexTimeout = 10 * time.Second

// MongoStore Reader 與 Writer 的 MongoDB 實作.
type MongoStore struct {
	reports *mongo.Collection
	fetches *mongo.Collection
}

var (
	_ Reader = (*MongoStore)(nil)
	_ Writer = (*MongoStore)(nil)
)

// NewMongoStore [F1223-01] 建立 MongoDB 版存檔端並建索引；建索引失敗只 Warn、不擋啟動.
func NewMongoStore(db *mongo.Database) *MongoStore {
	s := &MongoStore{reports: db.Collection(CollectionName), fetches: db.Collection(fetchCollectionName)}
	ctx, cancel := context.WithTimeout(context.Background(), indexTimeout)
	defer cancel()
	// [F1223-03] key 唯一；originTime TTL 只當清理用，保留期的正確性在 Find 的查詢條件.
	indexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "key", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "originTime", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(int32(Retention / time.Second))},
	}
	// 逐一建立：其中一個失敗不影響另一個.
	for _, index := range indexes {
		if _, err := s.reports.Indexes().CreateOne(ctx, index); err != nil {
			slog.Warn("quake_reports index creation", "error", err)
		}
	}
	return s
}

// Save [F1223-01] 依 Key upsert，回傳這次新增的 Key；FirstSeenAt 只在新增時寫入.
func (s *MongoStore) Save(ctx context.Context, reports []Report) ([]string, error) {
	if len(reports) == 0 {
		return nil, nil
	}
	writes := make([]mongo.WriteModel, len(reports))
	for i := range reports {
		writes[i] = upsertModel(&reports[i])
	}
	res, err := s.reports.BulkWrite(ctx, writes)
	dblog.Write(ctx, CollectionName, dblog.ActionUpsert, err)
	if err != nil {
		return nil, fmt.Errorf("save quake reports: %w", err)
	}
	var added []string
	for i := range reports {
		if _, ok := res.UpsertedIDs[int64(i)]; ok {
			added = append(added, reports[i].Key)
		}
	}
	return added, nil
}

// upsertModel 一筆報告的 upsert；key 由查詢條件帶入新文件.
func upsertModel(r *Report) *mongo.UpdateOneModel {
	set := bson.M{
		"kind":        r.Kind,
		"reportNo":    r.ReportNo,
		"serial":      r.Serial,
		"originTime":  r.OriginTime,
		"magnitude":   r.Magnitude,
		"depthKm":     r.DepthKM,
		"epicenter":   r.Epicenter,
		"reportType":  r.ReportType,
		"reportColor": r.ReportColor,
		"content":     r.Content,
		"updatedAt":   r.UpdatedAt,
	}
	return mongo.NewUpdateOneModel().
		SetFilter(bson.M{"key": r.Key}).
		SetUpdate(bson.M{"$set": set, "$setOnInsert": bson.M{"firstSeenAt": r.FirstSeenAt}}).
		SetUpsert(true)
}

// Find [F1223-02] 依種類與發生時間查詢，新到舊；只回保留期內的報告.
func (s *MongoStore) Find(ctx context.Context, q Query) (Page, error) { //nolint:gocritic // 介面 Reader 規定 Query 傳值，呼叫端才能直接寫字面值.
	if len(q.Kinds) == 0 {
		return Page{}, nil
	}
	from := time.Now().Add(-Retention)
	if q.From.After(from) {
		from = q.From
	}
	originTime := bson.M{"$gte": from}
	if !q.To.IsZero() {
		originTime["$lt"] = q.To
	}
	filter := bson.M{"kind": bson.M{"$in": q.Kinds}, "originTime": originTime}

	total, err := s.reports.CountDocuments(ctx, filter)
	if err != nil {
		return Page{}, fmt.Errorf("count quake reports: %w", err)
	}
	opts := options.Find().SetSort(bson.D{{Key: "originTime", Value: -1}, {Key: "key", Value: 1}})
	if q.Limit > 0 {
		opts.SetLimit(int64(q.Limit))
	}
	cur, err := s.reports.Find(ctx, filter, opts)
	if err != nil {
		return Page{}, fmt.Errorf("find quake reports: %w", err)
	}
	var items []Report
	if err := cur.All(ctx, &items); err != nil {
		return Page{}, fmt.Errorf("decode quake reports: %w", err)
	}
	return Page{Items: items, Total: int(total)}, nil
}

// MarkFetched [F1223-04] 記下這個種類最後一次成功抓取並存好的時間.
func (s *MongoStore) MarkFetched(ctx context.Context, kind Kind, at time.Time) error {
	_, err := s.fetches.UpdateOne(ctx, bson.M{"_id": kind}, bson.M{"$set": bson.M{"fetchedAt": at}},
		options.UpdateOne().SetUpsert(true))
	dblog.Write(ctx, fetchCollectionName, dblog.ActionUpsert, err)
	if err != nil {
		return fmt.Errorf("mark %s fetched: %w", kind, err)
	}
	return nil
}

// fetchDoc quake_fetches 的文件.
type fetchDoc struct {
	Kind      Kind      `bson:"_id"`
	FetchedAt time.Time `bson:"fetchedAt"`
}

// FetchedAt [F1223-04] 各種類最後成功抓取時間；從沒成功過的種類不在 map 裡.
func (s *MongoStore) FetchedAt(ctx context.Context) (map[Kind]time.Time, error) {
	cur, err := s.fetches.Find(ctx, bson.M{})
	if err != nil {
		return nil, fmt.Errorf("find quake fetch times: %w", err)
	}
	var docs []fetchDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("decode quake fetch times: %w", err)
	}
	out := make(map[Kind]time.Time, len(docs))
	for _, d := range docs {
		out[d.Kind] = d.FetchedAt
	}
	return out, nil
}
