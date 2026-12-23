package app

import (
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/storage/database/quakereport"
	"testing"
)

// [F1223-05][F1223-20] 接線守衛：排程存報告的地方與問答讀報告的地方是同一個 MongoDB 儲存庫；
// 少接任一邊，地震問句會退回一般問答或永遠讀不到資料，而且其他測試都看不出來.
func TestBuildWiresQuakeReports(t *testing.T) {
	a, err := build(&config.Config{}, unreachableDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	reader, ok := a.webhook.QuakeReports().(*quakereport.MongoStore)
	if !ok || reader == nil {
		t.Fatalf("webhook reads reports from %T, want the MongoDB store", a.webhook.QuakeReports())
	}
	writer, ok := a.alertChecker.ReportStore().(*quakereport.MongoStore)
	if !ok || writer == nil {
		t.Fatalf("the alert checker saves reports to %T, want the MongoDB store", a.alertChecker.ReportStore())
	}
	if reader != writer {
		t.Error("the scheduler and the reply path use different stores")
	}
}
