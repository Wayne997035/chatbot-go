package integration

import (
	"fmt"
	"os"
	"testing"
)

// TestMain 全部測試跑完後停掉共用的 MongoDB container.
func TestMain(m *testing.M) {
	code := m.Run()
	if err := terminateMongo(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}
