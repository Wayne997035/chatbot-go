package ai

import "testing"

// [F1225-33] 匯出的預設值就是沒設定時實際生效的值.
func TestDefaultMaxTotalAttemptsIsEffective(t *testing.T) {
	got := NewRouter(&Settings{}).settings.MaxTotalAttempts
	if got != DefaultMaxTotalAttempts {
		t.Fatalf("effective MaxTotalAttempts = %d, DefaultMaxTotalAttempts = %d", got, DefaultMaxTotalAttempts)
	}
}
