package integration

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// TestMongoDB 提供測試用的 MongoDB.
// 整個套件共用一個 container，每個測試用自己的資料庫，互相看不到資料；每個測試各開一個 container 會讓 CI 逾時.
type TestMongoDB struct {
	Client   *mongo.Client
	Database *mongo.Database
}

var (
	mongoOnce      sync.Once
	mongoContainer testcontainers.Container
	mongoURI       string
	errMongoStart  error
	mongoDBSeq     atomic.Int64
)

// startMongo 啟動共用的 MongoDB container，使用動態分配的 port，避免與現有服務衝突.
func startMongo(ctx context.Context) (testcontainers.Container, string, error) {
	// 不設 MONGO_INITDB_ROOT_USERNAME/PASSWORD：設了的話 image 會先啟動一個只聽容器內 127.0.0.1 的暫時 mongod
	// 建帳號、關掉再正式啟動，等待條件可能在暫時那台就成立，測試連線時正式的還沒起來（CI 偶發 connection refused）.
	// 測試 container 用完即丟，不需要帳號密碼；mongod 只啟動一次，「ready」就是真的 ready.
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "mongo:8.0",
			ExposedPorts: []string{"27017/tcp"},
			Env: map[string]string{
				// MongoDB 8.0 在 Linux kernel 6.19+（GitHub Actions runner）啟動即退出（SERVER-121912）.
				// 讓 glibc 持有 rseq，tcmalloc 改用 per-thread cache，避開 mongod 的啟動檢查.
				"GLIBC_TUNABLES": "glibc.pthread.rseq=1",
			},
			WaitingFor: wait.ForAll(
				wait.ForLog("Waiting for connections").WithOccurrence(1),
				wait.ForListeningPort("27017/tcp"),
			).WithDeadline(90 * time.Second), // 使用 WithDeadline 取代棄用的 WithStartupTimeout
		},
		Started: true,
	})
	if err != nil {
		return c, "", fmt.Errorf("start MongoDB container: %w", err)
	}
	host, err := c.Host(ctx)
	if err != nil {
		return c, "", fmt.Errorf("get MongoDB host: %w", err)
	}
	port, err := c.MappedPort(ctx, "27017/tcp")
	if err != nil {
		return c, "", fmt.Errorf("get MongoDB port: %w", err)
	}
	return c, fmt.Sprintf("mongodb://%s:%s", host, port.Port()), nil
}

// SetupTestMongoDB 連上共用的 container，回傳這個測試專用的資料庫；測試結束時刪掉該資料庫.
func SetupTestMongoDB(t *testing.T) *TestMongoDB {
	t.Helper()
	ctx := context.Background()
	mongoOnce.Do(func() { mongoContainer, mongoURI, errMongoStart = startMongo(ctx) })
	if errMongoStart != nil {
		t.Fatal(errMongoStart)
	}

	client, err := mongo.Connect(options.Client().ApplyURI(mongoURI))
	if err != nil {
		t.Fatalf("Failed to connect to MongoDB: %v", err)
	}
	tm := &TestMongoDB{Client: client, Database: client.Database(fmt.Sprintf("chatbot_go_test_%d", mongoDBSeq.Add(1)))}
	// 先註冊清理，後面任何一步失敗都會斷線並刪掉資料庫.
	t.Cleanup(func() { tm.Cleanup(t) })

	pingCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx, nil); err != nil {
		t.Fatalf("Failed to ping MongoDB: %v\ncontainer log tail:\n%s", err, logTail(ctx, mongoContainer, 40))
	}
	return tm
}

// terminateMongo 停止並刪除共用的 container；沒有測試用到就什麼都不做.
func terminateMongo() error {
	if mongoContainer == nil {
		return nil
	}
	if err := testcontainers.TerminateContainer(mongoContainer); err != nil {
		return fmt.Errorf("terminate MongoDB container: %w", err)
	}
	return nil
}

// logTail 回傳 container 最後 n 行 log；連線失敗時用來判斷 mongod 是還沒起來還是已經退出.
func logTail(ctx context.Context, c testcontainers.Container, n int) string {
	r, err := c.Logs(ctx)
	if err != nil {
		return fmt.Sprintf("(cannot read container logs: %v)", err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return fmt.Sprintf("(cannot read container logs: %v)", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// Cleanup 刪除這個測試的資料庫並斷開連線；container 由 TestMain 停止.
func (tm *TestMongoDB) Cleanup(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := tm.Database.Drop(ctx); err != nil {
		t.Logf("Failed to drop test database: %v", err)
	}
	if err := tm.Client.Disconnect(ctx); err != nil {
		t.Logf("Failed to disconnect MongoDB client: %v", err)
	}
}

// GetCollection 獲取指定的 collection.
func (tm *TestMongoDB) GetCollection(name string) *mongo.Collection {
	return tm.Database.Collection(name)
}
