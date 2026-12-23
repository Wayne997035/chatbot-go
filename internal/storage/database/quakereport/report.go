// Package quakereport 存氣象署的地震與海嘯報告，給問答讀.
package quakereport

import (
	"context"
	"time"
)

// Kind 報告種類.
type Kind string

// 三種報告；local 是小區域有感，只存不推播.
const (
	KindEarthquake Kind = "earthquake"
	KindLocal      Kind = "local"
	KindTsunami    Kind = "tsunami"
)

// Retention 報告保留多久，從 OriginTime 起算；查詢自己要擋，不能靠 TTL 清理的時機.
const Retention = 30 * 24 * time.Hour

// Report 一筆報告. Magnitude、DepthKM 為 0 代表氣象署沒有提供.
type Report struct {
	// Key 唯一鍵，由寫入端組好；小區域有感的編號會重複，不能只用編號.
	Key         string    `bson:"key"`
	Kind        Kind      `bson:"kind"`
	ReportNo    string    `bson:"reportNo"`
	Serial      string    `bson:"serial"` // 海嘯的第幾報；地震為空字串
	OriginTime  time.Time `bson:"originTime"`
	Magnitude   float64   `bson:"magnitude"`
	DepthKM     float64   `bson:"depthKm"`
	Epicenter   string    `bson:"epicenter"`
	ReportType  string    `bson:"reportType"`
	ReportColor string    `bson:"reportColor"` // 海嘯解除是「綠色」
	Content     string    `bson:"content"`
	FirstSeenAt time.Time `bson:"firstSeenAt"`
	UpdatedAt   time.Time `bson:"updatedAt"`
}

// Query 查詢條件. From、To 為零值代表那一端不限（仍只在保留期內）；範圍是 OriginTime >= From 且 < To.
type Query struct {
	Kinds []Kind
	From  time.Time
	To    time.Time
	Limit int
}

// Page 新到舊的前 Limit 筆，與符合條件的總筆數.
type Page struct {
	Items []Report
	Total int
}

// Reader 問答用的唯讀介面.
type Reader interface {
	Find(ctx context.Context, q Query) (Page, error)
	// FetchedAt 各種類最後一次成功抓取並存好的時間；從沒成功過的種類不在 map 裡.
	FetchedAt(ctx context.Context) (map[Kind]time.Time, error)
}

// Writer 排程用的寫入介面.
type Writer interface {
	// Save 依 Key 新增或更新，回傳這次新增的 Key；FirstSeenAt 只在新增時寫入.
	Save(ctx context.Context, reports []Report) (added []string, err error)
	MarkFetched(ctx context.Context, kind Kind, at time.Time) error
}
