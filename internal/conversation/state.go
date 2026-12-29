package conversation

import (
	"chatbot-go/internal/platform/localcache"
	"chatbot-go/internal/redact"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// StateType 對話狀態類型.
type StateType string

const (
	// TypeWeatherRegionSelect 天氣特報地區選擇狀態.
	TypeWeatherRegionSelect StateType = "weather_region_select"

	// TypeLocationClarify 地點澄清狀態（多候選地點時使用）.
	TypeLocationClarify StateType = "location_clarify"

	// TypeWorkoutDuration 已選運動種類，等待輸入時間或距離.
	TypeWorkoutDuration StateType = "workout_duration"

	// TypeWorkoutConfirm AI 解析出的運動，等待使用者確認.
	TypeWorkoutConfirm StateType = "workout_confirm"

	// TypeDeleteDataConfirm 等待確認刪除個人健康資料.
	TypeDeleteDataConfirm StateType = "delete_data_confirm"

	// TypeMealClarify 打字記餐太籠統，等使用者補充（或補照片）.
	TypeMealClarify StateType = "meal_clarify"

	// TypeMealPlace 等使用者說這餐在哪裡吃（輸入店名或傳位置）.
	TypeMealPlace StateType = "meal_place"

	// TypeRecordFix [F34-63] 客人按了「修正這筆」，下一句直接進修改規劃器；只存型別，不存紀錄 ID 或文字.
	TypeRecordFix StateType = "record_fix"

	// TypeStrengthSets [F1203-53] 重訓句有動作與重量但沒有可數的東西，已回問組數，等使用者回答；只存待記的原句.
	TypeStrengthSets StateType = "strength_sets"

	// TypeIntentClarify [F1204-20] AI 沒把握時出的反問卡，等使用者按按鈕；狀態欄位 IntentClarify [F1204-19].
	TypeIntentClarify StateType = "intent_clarify"

	// TypeDayClarify [F1214-18] 句子沒說清楚是哪一天，已出「是哪一天？」按鈕卡，等使用者按日期；狀態欄位 DayClarify.
	TypeDayClarify StateType = "day_clarify"

	// TypeWeatherPlace [F1232-01] 有日期範圍的天氣問題沒講地名，已反問想看哪裡，等使用者回地名或傳位置；狀態欄位 WeatherPlace.
	TypeWeatherPlace StateType = "weather_place"

	stateTTL  = 5 * time.Minute
	keyPrefix = "conv:"

	// maxLocalStates 本地備援最多保留的狀態數（localcache 容量）.
	// [F24-62] 下限由 TestLocalStateCapacityKeepsConcurrentUsers、上限由 TestLocalStateCapacityIsBounded 守.
	maxLocalStates = 1000

	// memoryBackendMax NewMemoryManager 假 Redis 的容量，避免測試中滿載拒收.
	memoryBackendMax = 10000
)

// CandidateLocation 候選地點.
type CandidateLocation struct {
	City        string `json:"city"`
	District    string `json:"district"`
	DisplayName string `json:"displayName"`
	Source      string `json:"source"` // "fuzzy" | "geocode"
}

// PendingWorkout 尚未存檔的運動紀錄.
type PendingWorkout struct {
	Activity    string  `json:"activity"`
	DurationMin float64 `json:"durationMin,omitempty"`
	DistanceKM  float64 `json:"distanceKm,omitempty"`
	Calories    float64 `json:"calories,omitempty"`
	// DayOffset [F1214-18] 這筆運動要記到哪一天（0 = 今天，-1 = 昨天…）；舊狀態沒有此欄位 = 0.
	DayOffset int `json:"dayOffset,omitempty"`
	// DayStated [F1214-48] 原句講了日期（含今天）；舊狀態沒有此欄位 = false，改以 DayOffset != 0 判.
	DayStated bool `json:"dayStated,omitempty"`
}

// PendingMeal 打字記餐的進行中資料.
type PendingMeal struct {
	Text      string `json:"text,omitempty"`     // 使用者原本的描述（追問時）
	MealType  string `json:"mealType,omitempty"` // 第一次估算時判斷的餐別
	DayOffset int    `json:"dayOffset,omitempty"`
	MealID    string `json:"mealId,omitempty"` // 要補店家的那一餐
}

// PendingStrength [F1203-53] 回問組數時待記的重訓原句（只存在狀態後端，不進 log）.
type PendingStrength struct {
	Text string `json:"text"`
}

// [F1225-80] PendingIntentClarify.Kind 的值；空字串 = 通用反問卡.
const (
	// IntentClarifyMixed 「記成運動 / 更新身體資料」混合句卡.
	IntentClarifyMixed = "mixed"
	// IntentClarifyPick 改紀錄的候選卡.
	IntentClarifyPick = "pick"
)

// PendingIntentClarify [F1204-19] 反問卡待回時的原句與候選意圖（只存在狀態後端，不進 log）.
// Args 只在原決策的意圖本身是寫入候選（Candidates[0]）時存，點到另一個候選時不帶.
type PendingIntentClarify struct {
	Text       string            `json:"text"`
	Candidates []string          `json:"candidates"`
	Args       map[string]string `json:"args,omitempty"`
	// [F1225-80] 以下給打字回答用；舊狀態缺欄位時按鈕照舊，只是打字接不上.
	Kind     string   `json:"kind,omitempty"`
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	// ButtonTexts 混合卡各選項按鈕送出的字.
	ButtonTexts []string `json:"buttonTexts,omitempty"`
	// Nonce 改紀錄候選卡的暫存代號.
	Nonce string `json:"nonce,omitempty"`
}

// PendingDayClarify [F1214-18] 「是哪一天？」反問卡待回時的原句與意圖（只存在狀態後端，不進 log）.
// Intent 是 intent 套件的意圖名（log_workout / log_meal）.
type PendingDayClarify struct {
	Text   string `json:"text"`
	Intent string `json:"intent"`
	// [F1225-83] 打字回答用：問句、卡上各選項、各選項對應的日期字（「12/10」）.
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	Days     []string `json:"days,omitempty"`
}

// PendingWeatherPlace [F1232-01] 反問地點時的原句與日期範圍（只存在狀態後端，不進 log）.
type PendingWeatherPlace struct {
	Text string `json:"text"`
	From string `json:"from"`
	To   string `json:"to"`
}

// State 對話狀態.
type State struct {
	Type       StateType           `json:"type"`
	Regions    []string            `json:"regions"`
	Candidates []CandidateLocation `json:"candidates,omitempty"`
	Workout    *PendingWorkout     `json:"workout,omitempty"`
	Meal       *PendingMeal        `json:"meal,omitempty"`
	Strength   *PendingStrength    `json:"strength,omitempty"`

	IntentClarify *PendingIntentClarify `json:"intentClarify,omitempty"`
	DayClarify    *PendingDayClarify    `json:"dayClarify,omitempty"`
	WeatherPlace  *PendingWeatherPlace  `json:"weatherPlace,omitempty"`
}

// store 狀態儲存後端（Redis）.
type store interface {
	get(ctx context.Context, key string) (string, bool, error)
	set(ctx context.Context, key, value string, ttl time.Duration) error
	del(ctx context.Context, key string) error
}

// Manager 對話狀態管理器.
type Manager struct {
	backend store                         // Redis；未設定時為 nil
	local   *localcache.Cache[localEntry] // Redis 未設定或出錯時使用（純快取，滿載會淘汰）
	tombs   *localcache.Cache[struct{}]   // [F24-61] 刪除標記：不淘汰，遮蔽 Redis 裡尚未刪掉的舊值，直到過期
	ttl     time.Duration
}

// localEntry 本地備援中的一筆狀態.
type localEntry struct {
	value string
}

// ErrStateRead Redis 讀取對話狀態失敗（與「沒有狀態」不同）；用 errors.Is 判斷.
var ErrStateRead = errors.New("read conversation state from shared store")

// newManager 建立管理器；now 供測試注入時鐘.
// [F24-31] 本地備援用 localcache（純快取、有容量）取代手寫 map.
func newManager(backend store, now func() time.Time) *Manager {
	return &Manager{
		backend: backend,
		local:   localcache.NewWithClock[localEntry]("conversation", maxLocalStates, stateTTL, now),
		// [F24-61] 刪除標記是正確性紀錄，不能被容量淘汰；筆數受 TTL 限制，且只在 Redis DEL 失敗時寫入
		tombs: localcache.NewNoEvictWithClock[struct{}]("conversation.tombstone", stateTTL, maxLocalStates, now),
		ttl:   stateTTL,
	}
}

// NewManager 建立對話狀態管理器；redisClient 為 nil 時狀態存在程式內記憶體（重啟或休眠後遺失，只適用單一執行個體）.
func NewManager(redisClient *redis.Client) *Manager {
	// [F24-01] 一律備好記憶體後端，Redis 未設定或出錯時使用
	if redisClient != nil {
		return newManager(redisStore{client: redisClient}, time.Now)
	}
	slog.Warn("conversation state: Redis not configured, keeping state in memory")
	return newManager(nil, time.Now)
}

// NewMemoryManager 建立只存在記憶體的對話狀態管理器（測試用）；另掛一份記憶體當假 Redis，讓需要共享儲存的狀態也能存取.
func NewMemoryManager() *Manager {
	return NewMemoryManagerWithClock(time.Now)
}

// NewMemoryManagerWithClock 同 NewMemoryManager，但到期判斷用傳入的時鐘（測試用，模擬時間經過）.
// [F24-98] 假 Redis 與本地快取都用同一個時鐘，否則一邊過期、另一邊還讀得到.
func NewMemoryManagerWithClock(now func() time.Time) *Manager {
	fake := cacheStore{c: localcache.NewWithClock[string]("conversation_shared_fake", memoryBackendMax, stateTTL, now)}
	return newManager(fake, now)
}

// Available 是否能保存多輪對話狀態.
func (m *Manager) Available() bool {
	return m != nil && m.local != nil
}

// Get 取得使用者對話狀態；找不到或無法保存狀態時回傳 nil, nil.
// Redis 讀取失敗時記 Warn 並視為沒有狀態；要分辨「讀不到」請用 GetStrict.
func (m *Manager) Get(ctx context.Context, userID string) (*State, error) {
	state, err := m.GetStrict(ctx, userID)
	if errors.Is(err, ErrStateRead) {
		// [F24-02] Redis 讀取出錯，視為沒有
		slog.Warn("conversation state: Redis read failed, treating as no state", "error", redact.Error(err))
		return nil, nil
	}
	return state, err
}

// GetStrict 同 Get，但 Redis 讀取失敗時回傳 error（可用 errors.Is(err, ErrStateRead) 判斷）.
// [F24-63] 呼叫端需要分辨「沒有狀態」與「讀不到」時使用（例如刪除確認的保守處置）.
func (m *Manager) GetStrict(ctx context.Context, userID string) (*State, error) {
	if !m.Available() {
		return nil, nil
	}
	key := keyPrefix + userID
	// [F24-04] 本地有值就是最後一次寫入（Redis 出錯期間存的），優先於 Redis
	entry, found := m.local.Get(key)
	val := entry.value
	if !found && m.backend != nil {
		// [F24-61] 刪除標記命中：Redis 裡可能還留著舊值，不讀它
		if _, tombstoned := m.tombs.Get(key); tombstoned {
			return nil, nil
		}
		v, ok, err := m.backend.get(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("get conversation state: %w: %w", ErrStateRead, err)
		}
		if !ok {
			return nil, nil
		}
		val, found = v, true
	}
	if !found {
		return nil, nil
	}
	var state State
	if err := json.Unmarshal([]byte(val), &state); err != nil {
		return nil, fmt.Errorf("decode conversation state: %w", err)
	}
	return &state, nil
}

// Set 儲存使用者對話狀態；刪除確認只存共享的 Redis，沒有 Redis 或寫入失敗時回 error.
func (m *Manager) Set(ctx context.Context, userID string, state *State) error {
	if !m.Available() {
		return nil
	}
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode conversation state: %w", err)
	}
	key := keyPrefix + userID
	// [F24-05] 不可逆操作的確認狀態不能只存在單台記憶體
	needShared := state.Type == TypeDeleteDataConfirm
	if m.backend == nil {
		if needShared {
			return fmt.Errorf("set conversation state: %w", errSharedStoreRequired)
		}
		m.tombs.Delete(key) // [F24-61]
		m.local.SetTTL(key, localEntry{value: string(data)}, m.ttl)
		return nil
	}
	// [F24-02] Redis 出錯時退回記憶體；Redis 寫入成功時清掉記憶體舊狀態與刪除標記
	if err := m.backend.set(ctx, key, string(data), m.ttl); err != nil {
		if needShared {
			return fmt.Errorf("set conversation state: %w", err)
		}
		slog.Warn("conversation state: Redis write failed, keeping state in memory", "error", redact.Error(err))
		// [F24-61] 刪除標記保留到 Redis 確認寫入：本地項消失後，不得讀回 Redis 裡使用者已刪除的舊狀態.
		m.local.SetTTL(key, localEntry{value: string(data)}, m.ttl)
		return nil
	}
	m.tombs.Delete(key) // [F24-61]
	m.local.Delete(key)
	return nil
}

// Delete 刪除使用者對話狀態.
func (m *Manager) Delete(ctx context.Context, userID string) error {
	if !m.Available() {
		return nil
	}
	key := keyPrefix + userID
	// [F24-02] 記憶體那份一定先刪
	m.local.Delete(key)
	if m.backend != nil {
		if err := m.backend.del(ctx, key); err != nil {
			// [F24-04][F24-61] Redis 舊值還在；留不淘汰的刪除標記，Get 之後不會讀回它
			m.tombs.Set(key, struct{}{})
			return fmt.Errorf("delete conversation state: %w", err)
		}
	}
	return nil
}

// errSharedStoreRequired 該狀態必須存在共享儲存（Redis），但沒有設定.
var errSharedStoreRequired = errors.New("shared store (Redis) required")

type redisStore struct {
	client *redis.Client
}

func (r redisStore) get(ctx context.Context, key string) (value string, found bool, err error) {
	value, err = r.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

func (r redisStore) set(ctx context.Context, key, value string, ttl time.Duration) error {
	return r.client.Set(ctx, key, value, ttl).Err()
}

func (r redisStore) del(ctx context.Context, key string) error {
	return r.client.Del(ctx, key).Err()
}

// cacheStore 以 localcache 實作的 store（NewMemoryManager 的假 Redis）.
type cacheStore struct {
	c *localcache.Cache[string]
}

func (s cacheStore) get(_ context.Context, key string) (value string, found bool, err error) {
	value, found = s.c.Get(key)
	return value, found, nil
}

func (s cacheStore) set(_ context.Context, key, value string, ttl time.Duration) error {
	s.c.SetTTL(key, value, ttl)
	return nil
}

func (s cacheStore) del(_ context.Context, key string) error {
	s.c.Delete(key)
	return nil
}
