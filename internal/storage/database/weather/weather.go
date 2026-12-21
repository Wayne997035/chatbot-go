package weatherstore

// WeatherForecast 天氣預報儲存結構.
type WeatherForecast struct {
	ID         string            `bson:"_id"              json:"id"`
	City       string            `bson:"city"             json:"city"`
	District   string            `bson:"district"         json:"district"`
	Elements   []ForecastElement `bson:"weatherForecast"  json:"weatherForecast"`
	CreateTime string            `bson:"createTime"       json:"createTime"`
	// NextDays [F1215-75] 同步當下的明天、後天中午所在時段的預報（每段帶 StartTime）；天氣卡的「明天」段依「顯示當下」
	// 的日期從這裡挑（過了午夜、下一次同步前，同步時的明天已經是今天，要改用後天那段）. 舊文件與部署後第一次同步前為空.
	// bson 不加 omitempty：同步沒抓到時要把舊值蓋成空，不能留著前一次的時段.
	NextDays []ForecastElement `bson:"nextDays" json:"nextDays,omitempty"`
	// Dataset 來源資料集代號（例 F-D0047-003）；啟動補抓判斷用，不進 API 回應；舊文件沒有此欄位 [F30-52].
	Dataset string `bson:"dataset,omitempty" json:"-"`
}

// ForecastElement 天氣預報單一元素.
type ForecastElement struct {
	ElementName string `bson:"elementName" json:"elementName"`
	Description string `bson:"description" json:"description"`
	Value       string `bson:"value"       json:"value"`
	StartTime   string `bson:"startTime"   json:"startTime,omitempty"`
}

// DistrictEntry 代表一筆 city+district 組合.
type DistrictEntry struct {
	City     string `bson:"city"`
	District string `bson:"district"`
}
