// Package workout 運動紀錄儲存.
package workout

import (
	"errors"
	"time"
)

// ErrConflict [F33-20] 讀出之後被別人改過（版本不符）；與「不存在或不屬於該使用者」（false, nil）不同.
var ErrConflict = errors.New("workout: version conflict")

// 紀錄來源.
const (
	SourceText       = "text"
	SourceAI         = "ai"
	SourceScreenshot = "screenshot"
)

// DurationMin 的來源 [F1203-25]：日後編輯據此判斷分鐘能不能重算；空字串 = 舊資料或沒有分鐘（不明）.
const (
	// DurationBasisUser 分鐘來自使用者輸入或運動 App 數據（含使用者事後改的分鐘）.
	DurationBasisUser = "user"
	// DurationBasisEstimate 分鐘由本系統推算（重訓依組數、距離換算分鐘）.
	DurationBasisEstimate = "estimate"
)

// Exercise [F1203-05] 一筆運動紀錄裡的單一動作明細（重訓）.
type Exercise struct {
	Name     string  `bson:"name"`
	Sets     int     `bson:"sets,omitempty"` // 使用者寫的組數（預設 1 已套用）；EachSide 時為每側
	Reps     int     `bson:"reps,omitempty"`
	Seconds  int     `bson:"seconds,omitempty"` // [F1203-29] 計時動作每組持續秒數（Reps==0 才是計時動作）；舊紀錄 Sets 0/1 + Seconds = 1 組，數值相同
	WeightKG float64 `bson:"weightKg,omitempty"`
	EachSide bool    `bson:"eachSide,omitempty"`
}

// Workout 一筆運動紀錄.
type Workout struct {
	ID          string  `bson:"_id"`
	UserID      string  `bson:"userId"`
	Activity    string  `bson:"activity"`
	DurationMin float64 `bson:"durationMin"`
	DistanceKM  float64 `bson:"distanceKm,omitempty"`
	Calories    float64 `bson:"calories"`
	Source      string  `bson:"source"`
	// Details [F1203-05] 重訓動作明細（選填）；舊文件沒有這個欄位解碼為 nil，不遷移.
	Details []Exercise `bson:"details,omitempty"`
	// DurationBasis [F1203-25] 分鐘來源（DurationBasisUser / DurationBasisEstimate）；舊文件沒有這個欄位讀回空字串，不遷移.
	DurationBasis string    `bson:"durationBasis,omitempty"`
	DoneAt        time.Time `bson:"doneAt"`
	CreateTime    time.Time `bson:"createTime"`
	// Version [F33-20] 樂觀鎖版本；舊文件沒有這個欄位視為 0. Update 成功時加 1.
	Version int64 `bson:"version"`
}
