package alert

import (
	"chatbot-go/internal/models"
	"chatbot-go/internal/storage/database/quakereport"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// defaultStoreTimeout 一次存檔的時間上限；寫入卡住只能吃掉這段時間.
const defaultStoreTimeout = 10 * time.Second

// 不存一筆報告的兩種原因.
var (
	errReportTime   = errors.New("unparsable report time")
	errReportTooOld = errors.New("report older than the retention")
)

// WithReportStore [F1223-05] 設定地震與海嘯報告的存檔端；設了之後不論有沒有訂閱者都抓並存.
func (c *Checker) WithReportStore(w quakereport.Writer) *Checker {
	c.reports = w
	return c
}

// ReportStore 目前接上的存檔端（給接線測試看）.
func (c *Checker) ReportStore() quakereport.Writer { return c.reports }

// storeReports [F1223-07] 存一批報告，成功（含 0 筆）才更新新鮮度；回傳新增的 Key.
// complete 為 false 代表這批有報告存不進去，新鮮度不更新，否則會把缺資料說成查無.
// 更新新鮮度失敗時仍回傳新增集合，呼叫端照樣用它判斷海嘯順查.
func (c *Checker) storeReports(
	ctx context.Context, kind quakereport.Kind, reports []quakereport.Report, complete bool,
) (map[string]bool, error) {
	if c.reports == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.storeTimeout)
	defer cancel()

	keys, err := c.reports.Save(ctx, reports)
	if err != nil {
		return nil, fmt.Errorf("store %s reports: %w", kind, err)
	}
	added := make(map[string]bool, len(keys))
	for _, k := range keys {
		added[k] = true
	}
	if !complete {
		return added, nil
	}
	if err := c.reports.MarkFetched(ctx, kind, c.now()); err != nil {
		return added, fmt.Errorf("store %s reports: mark fetched: %w", kind, err)
	}
	return added, nil
}

// earthquakeKey [F1223-06] 顯著有感地震的唯一鍵.
func earthquakeKey(earthquakeNo int) string {
	return "eq:" + strconv.Itoa(earthquakeNo)
}

// storeEarthquakes [F1223-06] 把回應裡的地震轉成報告後存檔；沒設存檔端時什麼都不做.
func (c *Checker) storeEarthquakes(ctx context.Context, list []models.CWAEarthquake) (map[string]bool, error) {
	if c.reports == nil {
		return nil, nil
	}
	reports := make([]quakereport.Report, 0, len(list))
	complete, now := true, c.now() // 同一批共用一個首次看到的時間，才不會因為差幾毫秒分出假的先後.
	for i := range list {
		eq := &list[i]
		report, err := c.newReport(quakereport.KindEarthquake, &eq.EarthquakeInfo, now)
		if err != nil {
			complete = complete && !errors.Is(err, errReportTime)
			continue
		}
		report.Key = earthquakeKey(eq.EarthquakeNo)
		report.ReportNo = strconv.Itoa(eq.EarthquakeNo)
		report.ReportType = eq.ReportType
		report.Content = eq.ReportContent
		reports = append(reports, report)
	}
	return c.storeReports(ctx, quakereport.KindEarthquake, reports, complete)
}

// storeTsunamis [F1223-06] 同 storeEarthquakes；同一個 TsunamiNo 的每一報各存一筆.
func (c *Checker) storeTsunamis(ctx context.Context, list []models.CWATsunami) (map[string]bool, error) {
	if c.reports == nil {
		return nil, nil
	}
	reports := make([]quakereport.Report, 0, len(list))
	complete, now := true, c.now() // 同一批共用一個首次看到的時間，才不會因為差幾毫秒分出假的先後.
	for i := range list {
		t := &list[i]
		report, err := c.newReport(quakereport.KindTsunami, &t.EarthquakeInfo, now)
		if err != nil {
			complete = complete && !errors.Is(err, errReportTime)
			continue
		}
		report.Key = "ts:" + strconv.Itoa(t.TsunamiNo) + ":" + t.ReportNo
		report.ReportNo = strconv.Itoa(t.TsunamiNo)
		report.Serial = t.ReportNo
		report.ReportType = t.ReportType
		report.ReportColor = t.ReportColor
		report.Content = t.ReportContent
		reports = append(reports, report)
	}
	return c.storeReports(ctx, quakereport.KindTsunami, reports, complete)
}

// newReport [F1223-06] 填入兩種報告共用的欄位；發生時間解析不了回 errReportTime、早於保留期回 errReportTooOld（都不存）.
func (c *Checker) newReport(kind quakereport.Kind, info *models.CWAEarthquakeInfo, now time.Time) (quakereport.Report, error) {
	origin, ok := parseCWATime(info.OriginTime)
	if !ok {
		// [F1208-59] 氣象署原始字串寫進 log 前有長度上界.
		slog.Warn("unparsable report time, not stored", "kind", kind, "value", boundedAlertID(info.OriginTime))
		return quakereport.Report{}, errReportTime
	}
	if now.Sub(origin) > quakereport.Retention {
		return quakereport.Report{}, errReportTooOld
	}
	return quakereport.Report{
		Kind:        kind,
		OriginTime:  origin.UTC(),
		Magnitude:   info.Magnitude.Value,
		DepthKM:     info.FocalDepth,
		Epicenter:   info.EpiCenter.Location,
		FirstSeenAt: now,
		UpdatedAt:   now,
	}, nil
}
