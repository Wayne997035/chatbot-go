package ai

import (
	"chatbot-go/internal/imgmeta"
	"chatbot-go/internal/redact"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Router 依序嘗試各供應商與其候選模型，直到取得可用回答.
type Router struct {
	providers map[string]Provider
	settings  Settings

	mu    sync.Mutex
	lists map[listKey]*candidateList
	dead  map[modelKey]time.Time
	down  map[providerKey]time.Time
	// limited 剛回 429 的模型與延後到期時間；只是排到最後、不是排除，所以與 dead 分開. [F1224-01]
	limited map[modelKey]time.Time

	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

type listKey struct {
	provider   string
	capability Capability
}

// providerKey 供應商層冷卻的鍵：文字與看圖分開，一種能力故障不牽連另一種.
type providerKey struct {
	provider   string
	capability Capability
}

type modelKey struct {
	provider   string
	capability Capability
	model      string
}

type candidateList struct {
	models  []string
	expires time.Time
}

// NewRouter 建立路由；providers 中為 nil 的會被忽略（未設定金鑰）.
func NewRouter(settings *Settings, providers ...Provider) *Router {
	r := &Router{
		providers: make(map[string]Provider),
		settings:  settings.withDefaults(),
		lists:     make(map[listKey]*candidateList),
		dead:      make(map[modelKey]time.Time),
		down:      make(map[providerKey]time.Time),
		limited:   make(map[modelKey]time.Time),
		now:       time.Now,
		sleep:     sleepContext,
	}
	for _, p := range providers {
		if p != nil {
			r.providers[p.Name()] = p
		}
	}
	return r
}

// Configured 回傳已設定金鑰的供應商（依名稱排序）.
func (r *Router) Configured() []string {
	names := make([]string, 0, len(r.providers))
	for name := range r.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Complete 依序嘗試各供應商，回傳第一個可用回答；全部失敗時 Result.OK() 為 false. 不會 panic 也不回傳 error.
func (r *Router) Complete(ctx context.Context, req *Request) Result {
	var res Result
	// [F37-34] 照片送任何供應商前，在這唯一一處剝掉 JPEG 隱私中繼資料；放在 Take 之前，被拒的照片不扣 AI 額度.
	clean, err := sanitizeImages(req)
	if err != nil {
		slog.Warn("AI image rejected before sending", "error", redact.Error(err))
		res.ImageRejected = true
		res.Errors = append(res.Errors, "照片無法剝除中繼資料，未送出："+redact.Error(err))
		return res
	}
	req = clean
	// [F36-01] 唯一生成入口先扣額度：規劃器重問、問答重試自動算進去；扣不到就不打任何供應商.
	if !Take(ctx, req.Final) {
		res.Skipped = true
		res.Errors = append(res.Errors, "這則訊息的 AI 額度已用完")
		return res
	}
	order := r.settings.TextOrder
	if req.Capability() == Vision {
		order = r.settings.VisionOrder
	}
	if len(req.Order) > 0 {
		order = req.Order
	}
	ordered := r.coolestLast(order, req.Capability())
	var capped, deferred []*providerRun // [F1224-02] 第一輪被次數上限擋住的、有跳過限流模型的供應商，各依嘗試順序.
	for i, name := range ordered {
		p, ok := r.providers[name]
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			res.Errors = append(res.Errors, "請求已逾時或取消")
			break
		}
		// [F36-02] 跨供應商合計已試滿就停.
		if res.Attempts >= r.settings.MaxTotalAttempts {
			break
		}
		later := ordered[i+1:]
		run := &providerRun{provider: p, tried: make(map[string]bool)}
		waiting := r.configuredCount(later)
		if text, model := r.walk(ctx, run, req, &res, r.attemptCeiling(req, waiting, res.Attempts), waiting); text != "" {
			res.Text, res.Provider, res.Model = text, name, model
			return res
		}
		if run.capped {
			capped = append(capped, run)
		}
		if run.skipped {
			deferred = append(deferred, run)
		}
	}
	r.retryDeferred(ctx, capped, deferred, req, &res)
	if len(r.providers) == 0 {
		res.Errors = append(res.Errors, "沒有可用的 AI 供應商（未設定 API key）")
	}
	return res
}

// providerRun [F1224-02] 一家供應商在一次請求裡跨兩輪的狀態.
type providerRun struct {
	provider Provider
	// tried 兩輪共用：同一請求不重打同一模型，MaxAttempts 上限跨兩輪合計.
	tried map[string]bool
	// again 已經進第二輪.
	again bool
	// allowLimited 第二輪：限流中的模型也可以打.
	allowLimited bool
	// skipped 有模型因限流被跳過.
	skipped bool
	// capped 第一輪因為要替後面的供應商留次數而停下，可能還有沒打過的模型. [F1224-53]
	capped bool
}

// retryDeferred [F1224-02] 第二輪：第一輪沒拿到回答、還有次數、而且有供應商跳過限流模型時才走，避免全部限流就零嘗試.
// [F1224-53] 先走被次數上限擋住的（只打沒被限流的模型），再走有跳過的；看圖與 ReserveLater 照樣替後面每一家留 1 次. 額度不重扣.
func (r *Router) retryDeferred(ctx context.Context, capped, deferred []*providerRun, req *Request, res *Result) {
	if len(deferred) == 0 {
		return
	}
	runs := slices.Concat(capped, deferred) // 同一家可能兩張名單都有.
	reserving := req.Capability() == Vision || req.ReserveLater
	for i, run := range runs {
		if ctx.Err() != nil || res.Attempts >= r.settings.MaxTotalAttempts {
			return
		}
		run.again, run.allowLimited = true, i >= len(capped)
		waiting := untriedRuns(runs[i+1:])
		if reserving && run.allowLimited && len(run.tried) > 0 && waiting > 0 && res.Attempts+waiting >= r.settings.MaxTotalAttempts {
			continue // [F1224-53] 剩下的次數只夠還沒打到的每一家各一次：打過的那家先讓.
		}
		if text, model := r.walk(ctx, run, req, res, r.attemptCeiling(req, waiting, res.Attempts), waiting); text != "" {
			res.Text, res.Provider, res.Model = text, run.provider.Name(), model
			return
		}
	}
}

// untriedRuns [F1224-53] 這次請求還一次都沒打過的供應商數；同一家在兩張名單裡不重複佔名額.
func untriedRuns(runs []*providerRun) int {
	n := 0
	for _, run := range runs {
		if len(run.tried) == 0 {
			n++
		}
	}
	return n
}

// coolestLast 把冷卻中的供應商排到最後，兩組各自保持原順序（全部冷卻時仍會依序嘗試）.
//
// [F33-04] 只是「不先試」而不是完全跳過：三家都冷卻或其他家都失敗時，請求仍有機會成功.
func (r *Router) coolestLast(order []string, c Capability) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	ready := make([]string, 0, len(order))
	var cooled []string
	seen := make(map[string]bool, len(order))
	for _, name := range order {
		if seen[name] { // [F40-20] 重複名稱只留第一次：同一家不走兩次，也不在 attemptCeiling 多佔名額
			continue
		}
		seen[name] = true
		if until, ok := r.down[providerKey{name, c}]; ok && now.Before(until) {
			cooled = append(cooled, name)
			continue
		}
		ready = append(ready, name)
	}
	return append(ready, cooled...)
}

// visionAttemptTimeout 看圖單次與每家預算的下限：看圖模型處理一張照片常超過文字的 8 秒；
// 照片請求本身有 40 秒（webhook imageAnalysisTimeout），呼叫端期限仍在 walk 裡優先.
const visionAttemptTimeout = 15 * time.Second

// attemptCeiling 這一家最多可以把 res.Attempts 用到多少.
// 看圖：替後面每一家已設定的供應商各留 1 次（至少給這家 1 次），所以 3 次上限不會全花在前兩家；
// 正式環境 groq 429 後 nvidia 兩個看圖模型逾時，3 次用完、40 秒只用了 12.6 秒、第三家一次都沒試.
// 名單內查紀錄（Request.ReserveLater）：同一算式；真模型重播（c805b74 第 1 次）groq、gemini 連續 429 把 3 次用完，nvidia 一次都沒試. [F1209-25]
// 其餘文字：維持同一家連試多個模型（groq 429 換同家第二個模型是常見的成功路徑），上限照舊.
func (r *Router) attemptCeiling(req *Request, later, used int) int {
	if req.Capability() != Vision && !req.ReserveLater { // [F40-91][F1209-25] 只有看圖與帶 ReserveLater 的請求替後面的供應商留次數
		return r.settings.MaxTotalAttempts
	}
	return max(r.settings.MaxTotalAttempts-later, used+1)
}

// configuredCount 名單裡已設定的供應商數；attemptCeiling 與 walk 的時間保留共用 [F1209-27].
func (r *Router) configuredCount(names []string) int {
	n := 0
	for _, name := range names {
		if _, ok := r.providers[name]; ok {
			n++
		}
	}
	return n
}

// attemptLimits 這家供應商這次請求的單次上限與每家預算（呼叫端期限由 walk 另外套，仍優先）.
func (r *Router) attemptLimits(p Provider, req *Request) (attemptTimeout, budget time.Duration) {
	attemptTimeout, budget = r.settings.AttemptTimeout, r.settings.ProviderBudget
	if lp, ok := p.(limitsProvider); ok {
		// [F33-07] Claude 自帶 25s/25s：付費問答模型回答較慢，不套 8s/10s；呼叫端期限仍在下面優先.
		attemptTimeout, budget = lp.Limits()
	}
	if req.Capability() == Vision { // [F40-92] 看圖單次與每家預算至少 15 秒
		// 每家預算也跟著放寬，否則 10 秒預算會先截斷 15 秒的單次.
		attemptTimeout, budget = max(attemptTimeout, visionAttemptTimeout), max(budget, visionAttemptTimeout)
	}
	// [F1209-22] 呼叫端要求的時限下限：單次與每家預算取較大者（呼叫端期限仍在下面優先）.
	attemptTimeout, budget = max(attemptTimeout, req.MinAttempt), max(budget, req.MinAttempt)
	// [F1204-06] 這次請求自帶的單次上限（分類 2.5 秒）：只縮短不放寬，看圖放寬與上面的下限之後再套，卡死的第一家才不吃光階段預算.
	// 下限（查紀錄）與上限（分類）沒有呼叫端同時設；兩者都設時上限勝出.
	if req.AttemptTimeout > 0 && req.AttemptTimeout < attemptTimeout {
		attemptTimeout = req.AttemptTimeout
	}
	return attemptTimeout, budget
}

// walk 嘗試一家供應商的候選模型，最多把 res.Attempts 用到 ceiling；回傳空字串表示這家沒有可用回答.
func (r *Router) walk(ctx context.Context, run *providerRun, req *Request, res *Result, ceiling, later int) (text, model string) {
	p, tried := run.provider, run.tried
	capability := req.Capability()
	// 所有時間比較都用 r.now 這個時鐘；呼叫端 ctx 的期限換算成「還剩多久」再放進來.
	attemptTimeout, budget := r.attemptLimits(p, req)
	deadline := r.now().Add(budget)
	if d, ok := ctx.Deadline(); ok {
		if callerDeadline := r.now().Add(time.Until(d)); callerDeadline.Before(deadline) {
			deadline = callerDeadline
		}
	}
	deadline = r.reserveForLater(ctx, req, later, deadline)
	waited := make(map[string]bool)
	limit := min(ceiling, r.settings.MaxTotalAttempts)
	anyFloored := false
	attemptsBefore := res.Attempts // 這家這次打過模型沒有：等完限流會從 tried 刪掉模型，所以用次數差.
	errsBefore := len(res.Errors)  // [F1209-32] 進 walk 時的原因數：這家這次一筆都沒留才補沉默原因
	for len(tried) < r.settings.MaxAttempts && res.Attempts < limit {
		var floored bool
		model, floored = r.nextModel(ctx, run, capability, res, attemptTimeout, deadline, req.MinParamsB)
		anyFloored = anyFloored || floored
		if model == "" {
			if !run.again { // [F1224-02] 第二輪沒有候選時不加任何行：第一輪已留過原因.
				noteExhausted(res, run, req.MinParamsB, anyFloored, len(res.Errors) == errsBefore, res.Attempts > attemptsBefore)
			}
			return "", ""
		}
		if !r.now().Before(deadline) {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 超過 %s 時間上限，換下一家", p.Name(), budget))
			return "", ""
		}
		tried[model] = true
		res.Attempts++ // [F36-02] 一次 p.Call = 一個；Accept 不合格也算.
		text, err := r.attempt(ctx, p, model, req, attemptTimeout, deadline)
		if err == nil {
			r.promote(p.Name(), capability, model)
			r.clearRateLimit(modelKey{p.Name(), capability, model})
			return text, model
		}
		slog.Warn("AI attempt failed", "detail", shortError(p.Name(), model, err))
		res.Errors = append(res.Errors, shortError(p.Name(), model, err))
		r.noteProviderDown(ctx, p.Name(), capability, err)
		if ctx.Err() != nil {
			return "", ""
		}
		if r.handleFailure(ctx, p.Name(), capability, model, err, deadline, waited, res.Attempts < limit) {
			delete(tried, model) // 已等過限流，再試同一個模型.
		}
	}
	run.capped = res.Attempts >= limit && len(tried) < r.settings.MaxAttempts
	return "", ""
}

// reserveForLater [F1209-27] 帶 ReserveLater 的文字請求：替後面每一家各留 ReserveSlice 的時間，第一家不能吃光呼叫端的窗口；
// 窗口比保留總和還短時，這家至少拿到 min(ReserveSlice, 剩餘)；沒有呼叫端期限、看圖或後面沒有供應商時原樣回傳.
func (r *Router) reserveForLater(ctx context.Context, req *Request, later int, deadline time.Time) time.Time {
	if !req.ReserveLater || req.Capability() == Vision || later <= 0 {
		return deadline
	}
	d, ok := ctx.Deadline()
	if !ok {
		return deadline
	}
	remain := time.Until(d)
	hold := max(remain-time.Duration(later)*r.settings.ReserveSlice, min(r.settings.ReserveSlice, remain))
	if held := r.now().Add(hold); held.Before(deadline) {
		return held
	}
	return deadline
}

// noteExhausted 這家第一輪挑不出模型時留下原因；silent 表示這家這次還沒留過任何一行，called 表示這次打過它的模型.
func noteExhausted(res *Result, run *providerRun, floor float64, floored, silent, called bool) {
	name := run.provider.Name()
	switch {
	case run.skipped && silent: // [F1224-01] 被跳過的模型都在下限之上，原因是限流、不是下限或冷卻.
		res.Errors = append(res.Errors, name+": 模型剛被限流，先試下一家")
		slog.Info("AI models recently rate limited, trying the next provider first", "provider", name)
	case floored && called: // 夠大的模型試過了才換下一家，不能寫成這家沒有夠大的模型.
		res.Errors = append(res.Errors, fmt.Sprintf("%s: 沒有其他達 %gB 以上、可再試的模型，換下一家", name, floor))
		slog.Info("AI provider has no other model above the size floor", "provider", name, "floor", floor)
	case floored: // [F1209-21] 不能沉默：留下原因讓 log 看得到為什麼這家沒被打
		res.Errors = append(res.Errors, fmt.Sprintf("%s: 沒有達 %gB 以上的可用模型，換下一家", name, floor))
		slog.Warn("AI candidates all below size floor", "provider", name, "floor", floor)
	case silent:
		noteNoUsableModel(res, name)
	}
}

// noteNoUsableModel [F1209-32] 不是下限、列模型也沒報錯卻沒有候選：全部冷卻中或清單為空，不能沉默.
func noteNoUsableModel(res *Result, provider string) {
	res.Errors = append(res.Errors, fmt.Sprintf("%s: 沒有可用模型（冷卻中或清單為空），換下一家", provider))
	slog.Warn("AI provider has no usable model", "provider", provider)
}

// callTimeout 單次呼叫的逾時：不超過 AttemptTimeout，也不超過這家剩下的預算（含呼叫端期限）.
//
// [F33-03] 以前單次 = 整家剩餘預算，一個卡住的模型就吃光整家時間；用剩餘時間（而不是絕對時刻）
// 設定逾時，因為 deadline 是以 r.now 計算的，不一定等於系統時鐘.
func (r *Router) callTimeout(attemptTimeout time.Duration, deadline time.Time) time.Duration {
	return min(attemptTimeout, deadline.Sub(r.now()))
}

// attempt 呼叫一次模型並檢查回答.
func (r *Router) attempt(
	ctx context.Context, p Provider, model string, req *Request, attemptTimeout time.Duration, deadline time.Time,
) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, r.callTimeout(attemptTimeout, deadline))
	defer cancel()
	// [F37-34] 這是全專案唯一的 p.Call：req 在 Router.Complete 開頭已剝除照片中繼資料；不要在別處再加 Call 或第二個 Sanitize.
	text, err := p.Call(callCtx, model, req)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(stripReasoning(text))
	if text == "" {
		return "", ErrEmpty
	}
	if req.Accept != nil && !req.Accept(text) {
		return "", ErrRejected
	}
	return text, nil
}

// handleFailure 處理失敗：不可用的模型進入冷卻；短暫限流則原地等待並回傳 true（重試同模型）；其他限流把模型延後.
func (r *Router) handleFailure(
	ctx context.Context, provider string, c Capability, model string, err error, deadline time.Time, waited map[string]bool, mayRetry bool,
) bool {
	if cooldown := unusableFor(err); cooldown > 0 {
		r.markDead(provider, c, model, cooldown)
		return false
	}
	if r.waitForSameModel(ctx, provider, model, err, deadline, waited, mayRetry) {
		// [F1224-04] 等完就要重試的這次不算限流延後；[F1224-54] 等待期間別的請求可能寫了延後，也清掉，否則重試會被跳過.
		r.clearRateLimit(modelKey{provider, c, model})
		return true
	}
	r.deferRateLimited(modelKey{provider, c, model}, err)
	return false
}

// waitForSameModel 短暫限流且等得起時原地等待，回傳 true 表示接著重試同模型.
func (r *Router) waitForSameModel(
	ctx context.Context, provider, model string, err error, deadline time.Time, waited map[string]bool, mayRetry bool,
) bool {
	if !mayRetry { // [F40-19] 這家已沒有次數：等完也不會再試同一個模型，所以不等
		return false
	}
	wait, ok := retryWait(err)
	if !ok || waited[model] || wait > r.settings.RateLimitWait || !r.now().Add(wait).Before(deadline) {
		return false
	}
	waited[model] = true
	slog.Info("AI rate limited, waiting before retrying the same model", "provider", provider, "model", model, "wait", wait)
	return r.sleep(ctx, wait) == nil
}

// [F1224-03] 429 後模型延後的時間範圍. 下限同整家冷卻的預設：只是排到最後，多延不會讓請求變成零嘗試.
const (
	minRateLimitCooldown = time.Minute
	maxRateLimitCooldown = 10 * time.Minute
)

// rateLimitCooldown [F1224-03] 取供應商建議的等待時間並夾在上下限內；沒有提示就是下限.
func rateLimitCooldown(err error) time.Duration {
	wait, _ := retryWait(err)
	return min(max(wait, minRateLimitCooldown), maxRateLimitCooldown)
}

// deferRateLimited [F1224-01] 429 的模型記下延後到期時間；其他錯誤不記.
func (r *Router) deferRateLimited(key modelKey, err error) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.limited[key] = r.now().Add(rateLimitCooldown(err))
}

// rateLimited [F1224-03] 這個模型是否還在延後中；過期的紀錄順手刪掉.
func (r *Router) rateLimited(key modelKey) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	until, ok := r.limited[key]
	if ok && !r.now().Before(until) {
		delete(r.limited, key)
		return false
	}
	return ok
}

// clearRateLimit [F1224-03] 呼叫成功就解除延後.
func (r *Router) clearRateLimit(key modelKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.limited, key)
}

// belowFloor [F1209-21] 模型名判得出參數量且小於下限；floor 為 0 或判不出（0）都不算.
func belowFloor(model string, floor float64) bool {
	if floor <= 0 {
		return false
	}
	p := modelParamsB(model)
	return p > 0 && p < floor
}

// nextModel 回傳下一個尚未嘗試且未冷卻的候選模型；floored 表示這次挑選有候選因低於 floor 被跳過.
// [F1209-21] 跳過只發生在挑選當下：不進 tried、不算 Attempts、不改 r.lists 與 Settings.Models.
func (r *Router) nextModel(
	ctx context.Context, run *providerRun, c Capability, res *Result,
	attemptTimeout time.Duration, deadline time.Time, floor float64,
) (model string, floored bool) {
	for _, m := range r.candidates(ctx, run.provider, c, res, attemptTimeout, deadline) {
		if belowFloor(m, floor) {
			floored = true
			continue
		}
		if run.tried[m] {
			continue
		}
		if !run.allowLimited && r.rateLimited(modelKey{run.provider.Name(), c, m}) {
			run.skipped = true // [F1224-01] 不進 tried、不算次數.
			continue
		}
		return m, floored
	}
	return "", floored
}

func (r *Router) candidates(
	ctx context.Context, p Provider, c Capability, res *Result, attemptTimeout time.Duration, deadline time.Time,
) []string {
	// [F33-01] 營運者指定了清單：照清單順序，不列模型、不快取、不 promote.
	if list := r.settings.Models[p.Name()]; len(list) > 0 {
		return r.configuredCandidates(p, c, list)
	}
	key := listKey{p.Name(), c}
	r.mu.Lock()
	cached := r.lists[key]
	r.mu.Unlock()

	if cached == nil || r.now().After(cached.expires) {
		// [F33-03] 列模型也會卡住，同樣受單次上限約束；逾時視為供應商故障.
		listCtx, cancel := context.WithTimeout(ctx, r.callTimeout(attemptTimeout, deadline))
		models, err := p.Candidates(listCtx, c)
		cancel()
		if err != nil {
			res.Errors = append(res.Errors, shortError(p.Name(), "list", err))
			r.noteProviderDown(ctx, p.Name(), c, err)
			return nil
		}
		slog.Info("AI candidates", "provider", p.Name(), "capability", c.String(), "models", strings.Join(first(models, 8), ", "))
		cached = &candidateList{models: models, expires: r.now().Add(r.settings.CandidateTTL)}
		r.mu.Lock()
		r.lists[key] = cached
		r.mu.Unlock()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	usable := make([]string, 0, len(cached.models))
	for _, m := range cached.models {
		if until, dead := r.dead[modelKey{p.Name(), c, m}]; dead && r.now().Before(until) {
			continue
		}
		usable = append(usable, m)
	}
	return usable
}

// configuredCandidates 清單模式的候選：原順序扣掉冷卻中的模型；看圖請求再濾掉不能看圖的.
// 過濾後為空就是這家沒有候選，NEVER 退回自動排名.
func (r *Router) configuredCandidates(p Provider, c Capability, list []string) []string {
	checker, _ := p.(visionChecker)
	r.mu.Lock()
	defer r.mu.Unlock()
	usable := make([]string, 0, len(list))
	for _, m := range list {
		if c == Vision && checker != nil && !checker.SupportsVision(m) {
			continue
		}
		if until, dead := r.dead[modelKey{p.Name(), c, m}]; dead && r.now().Before(until) {
			continue
		}
		usable = append(usable, m)
	}
	return usable
}

// callerDeadlineSlack [F33-35] 單次期限由呼叫端期限換算而來（router.go walk 兩次取時間），
// 子 ctx 可能比呼叫端 ctx 早幾 ns~µs 到期，這時呼叫端 ctx 的計時器還沒跑、ctx.Err() 仍是 nil.
// 實測（真時鐘、呼叫端期限 20ms）會誤記冷卻，所以「期限已過」要容許這點換算誤差.
const callerDeadlineSlack = 5 * time.Millisecond

// callerDeadlineReached [F33-35] 失敗是不是呼叫端造成的：ctx 已結束，或這次失敗是逾時且呼叫端期限已到（含換算誤差）.
// 只放寬逾時類錯誤；期限附近回的 5xx 等仍算供應商的錯.
func callerDeadlineReached(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	d, ok := ctx.Deadline()
	return ok && errors.Is(err, context.DeadlineExceeded) && time.Until(d) <= callerDeadlineSlack
}

// noteProviderDown 供應商端故障才冷卻整家（鍵含能力）；呼叫端取消或期限到不是供應商的錯，不記.
func (r *Router) noteProviderDown(ctx context.Context, provider string, c Capability, err error) {
	if callerDeadlineReached(ctx, err) || !providerDown(err) {
		return
	}
	r.markProviderDown(provider, c, r.settings.ProviderCooldown)
}

// markProviderDown 自己取鎖：多個請求同時觸發時以 r.mu 序列化.
func (r *Router) markProviderDown(provider string, c Capability, cooldown time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.down[providerKey{provider, c}] = r.now().Add(cooldown)
}

func (r *Router) markDead(provider string, c Capability, model string, cooldown time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead[modelKey{provider, c, model}] = r.now().Add(cooldown)
}

// promote 把成功的模型移到最前面，其他候選保留當備援.
func (r *Router) promote(provider string, c Capability, model string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.lists[listKey{provider, c}]
	if list == nil || len(list.models) == 0 || list.models[0] == model {
		return
	}
	reordered := []string{model}
	for _, m := range list.models {
		if m != model {
			reordered = append(reordered, m)
		}
	}
	list.models = reordered
}

var thinkBlock = regexp.MustCompile(`(?s)<think>.*?</think>`)

func stripReasoning(s string) string {
	return thinkBlock.ReplaceAllString(s, "")
}

func first(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// sanitizeImages [F37-34] 回傳一份淺拷貝的請求，Images 換成剝除過中繼資料的副本；呼叫端的 Request 與位元組不會被改.
// 沒有照片時原樣回傳。任何一張失敗整個請求就不送（fail-closed）.
func sanitizeImages(req *Request) (*Request, error) {
	if len(req.Images) == 0 {
		return req, nil
	}
	cp := *req
	cp.Images = make([]Image, len(req.Images))
	for i, img := range req.Images {
		data, err := imgmeta.Sanitize(img.Data)
		if err != nil {
			return nil, fmt.Errorf("image %d: %w", i, err)
		}
		cp.Images[i] = Image{MIME: img.MIME, Data: data}
	}
	return &cp, nil
}
