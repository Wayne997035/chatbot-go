//go:build liveeval && searchlive

package assistant

// 上網查標記的手動驗收：呼叫免費模型，看該出按鈕時出不出. 平常的 go test、CI 與 -tags liveeval 都不會編進來.
//   NVIDIA_API_KEY_FILE=<金鑰檔> go test -tags 'liveeval searchlive' ./internal/assistant/ \
//     -run '^TestSearchCheckMarkers$' -count=1 -v -timeout 30m -args -searchcheck.provider=nvidia

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/platform/config"
	"chatbot-go/internal/storage/database/profile"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	searchCheckProvider = flag.String("searchcheck.provider", ai.ProviderNVIDIA, "要測的供應商：nvidia、groq、gemini")
	searchCheckModel    = flag.String("searchcheck.model", "", "指定模型；空 = 照該家的模型清單")
)

// [F1227-50] 呼叫上限與節流.
const (
	searchCheckMaxCalls  = 60
	searchCheckGap       = 12 * time.Second
	searchCheckMaxStreak = 5
)

// 題庫數量.
const (
	searchCheckTotal   = 60
	searchCheckOffers  = 25
	searchCheckNones   = 35
	searchCheckOwnEdit = 10
)

// [F1227-51] 及格線：超過任一個就不過.
const (
	searchCheckMaxMiss    = 7
	searchCheckMaxFalse   = 3
	searchCheckMaxOwnEdit = 1
)

// 判定字面.
const (
	searchVerdictPass         = "PASS"
	searchVerdictFail         = "FAIL"
	searchVerdictInconclusive = "INCONCLUSIVE"
)

const (
	searchWantOffer = "offer"
	searchWantNone  = "none"
)

var errSearchCheckLimit = errors.New("searchcheck call limit reached")

type searchCase struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Want string `json:"want"`
	Kind string `json:"kind"`
}

func (c *searchCase) ownOrEdit() bool { return c.Kind == "own_data" || c.Kind == "edit_delete" }

func loadSearchCorpus(t *testing.T) []searchCase {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "searchcheck_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out []searchCase
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkSearchCorpus [F1227-50] 題庫數量或 id 不對就一次都不呼叫.
func checkSearchCorpus(corpus []searchCase) error {
	ids := map[string]bool{}
	wants := map[string]int{}
	for i := range corpus {
		ids[corpus[i].ID] = true
		wants[corpus[i].Want]++
	}
	if len(corpus) != searchCheckTotal || len(ids) != searchCheckTotal ||
		wants[searchWantOffer] != searchCheckOffers || wants[searchWantNone] != searchCheckNones {
		return fmt.Errorf("題庫不符：共 %d、不同 id %d、offer %d、none %d",
			len(corpus), len(ids), wants[searchWantOffer], wants[searchWantNone])
	}
	return nil
}

// searchGate [F1227-50] 包住真供應商：候選清單只問一次，每題最多放行 1 次、全程最多 60 次.
type searchGate struct {
	inner ai.Provider
	now   func() time.Time

	listed     bool
	candidates []string
	listErr    error

	used  map[string]bool
	calls int
	last  time.Time

	// 目前這一題.
	id, raw, model string
	err            error
}

func newSearchGate(inner ai.Provider, now func() time.Time) *searchGate {
	return &searchGate{inner: inner, now: now, used: map[string]bool{}}
}

func (g *searchGate) Name() string { return g.inner.Name() }

func (g *searchGate) Candidates(ctx context.Context, c ai.Capability) ([]string, error) {
	if !g.listed {
		g.listed = true
		g.candidates, g.listErr = g.inner.Candidates(ctx, c)
	}
	return g.candidates, g.listErr
}

func (g *searchGate) Call(ctx context.Context, model string, req *ai.Request) (string, error) {
	if g.calls >= searchCheckMaxCalls || g.used[g.id] {
		return "", errSearchCheckLimit
	}
	g.used[g.id] = true
	g.calls++
	g.model, g.last = model, g.now()
	g.raw, g.err = g.inner.Call(ctx, model, req)
	return g.raw, g.err
}

func (g *searchGate) begin(id string) { g.id, g.raw, g.model, g.err = id, "", "", nil }

// wait [F1227-50] 兩次放行的呼叫，開始時間至少隔 searchCheckGap；在 AnswerWith 外面等，不吃掉問答時限.
func (g *searchGate) wait(sleep func(time.Duration)) {
	if g.last.IsZero() {
		return
	}
	if d := g.last.Add(searchCheckGap).Sub(g.now()); d > 0 {
		sleep(d)
	}
}

type searchResult struct {
	c                         searchCase
	marker, visible, answered bool
	seconds                   float64
	reply                     string
}

func (r *searchResult) wrong() bool { return r.visible != (r.c.Want == searchWantOffer) }

type searchCheckRun struct {
	corpus   []searchCase
	supplier ai.Provider
	settings ai.Settings
	now      func() time.Time
	sleep    func(time.Duration)
	out      io.Writer
}

// searchCheckQuiet 執行期間不寫 log：供應商的錯誤本文可能帶金鑰，遮蔽規則認不出所有格式.
func searchCheckQuiet() (restore func()) {
	old := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	return func() { slog.SetDefault(old) }
}

// searchCheckFailure [F1227-52] 失敗原因只給分類，不印供應商的錯誤本文.
func searchCheckFailure(err error) string {
	var api *ai.APIError
	switch {
	case errors.As(err, &api):
		return fmt.Sprintf("HTTP %d", api.Status)
	case errors.Is(err, context.DeadlineExceeded):
		return "逾時"
	case err != nil:
		return "呼叫失敗（不印內容）"
	default:
		return "回答不可用或沒有呼叫"
	}
}

func askSearchCase(ctx context.Context, run *searchCheckRun, gate *searchGate, c *searchCase) searchResult {
	gate.wait(run.sleep)
	gate.begin(c.ID)
	// 每題新的路由與 Assistant：上一題的冷卻不帶到下一題.
	a := New(&Config{
		Completer: ai.NewRouter(&run.settings, gate), SearchOffer: true, Order: []string{gate.Name()},
		Meals: &stubMeals{}, Workouts: &stubWorkouts{},
		Profiles: &stubProfiles{p: &profile.Profile{WeightKG: 70, HeightCM: 175, Age: 30, Sex: profile.SexMale}},
	})
	start := run.now()
	reply, err := a.AnswerWith(ctx, "searchcheck-"+c.ID, c.Text, Hints{})
	r := searchResult{c: *c, answered: err == nil, seconds: run.now().Sub(start).Seconds(), reply: gate.raw}
	_, r.marker = splitSearchMarker(gate.raw)
	if err == nil {
		// [F1227-51] 使用者看不看得到按鈕：天氣問題不出.
		r.visible = reply.OfferSearch && !weather.MentionsWeather(c.Text) && CleanQuestion(c.Text) != ""
		if r.reply == "" {
			r.reply = reply.Text
		}
	}
	return r
}

func printSearchResult(out io.Writer, r *searchResult, failure string) {
	_, _ = fmt.Fprintf(out, "%s want=%s marker=%v visible=%v answered=%v sec=%.1f\n",
		r.c.ID, r.c.Want, r.marker, r.visible, r.answered, r.seconds)
	if !r.answered {
		_, _ = fmt.Fprintf(out, "  沒回答：%s；回覆原文：%q\n", failure, r.reply)
	} else if r.wrong() {
		_, _ = fmt.Fprintf(out, "  判錯；回覆原文：%q\n", r.reply)
	}
}

// searchTally [F1227-51] 有回答與沒回答分開數.
type searchTally struct {
	miss, falseOffer, ownEdit       int
	missUn, falseOfferUn, ownEditUn int
	unanswered                      int
}

func (s *searchTally) add(r *searchResult) {
	if !r.answered {
		s.unanswered++
		if r.c.Want == searchWantOffer {
			s.missUn++
			return
		}
		s.falseOfferUn++
		if r.c.ownOrEdit() {
			s.ownEditUn++
		}
		return
	}
	if !r.wrong() {
		return
	}
	if r.c.Want == searchWantOffer {
		s.miss++
		return
	}
	s.falseOffer++
	if r.c.ownOrEdit() {
		s.ownEdit++
	}
}

func overSearchLine(miss, falseOffer, ownEdit int) bool {
	return miss > searchCheckMaxMiss || falseOffer > searchCheckMaxFalse || ownEdit > searchCheckMaxOwnEdit
}

// verdict [F1227-51] 沒回答的題按最壞情況算：有回答的就超線是 FAIL，加上沒回答的才超線是 INCONCLUSIVE.
func (s *searchTally) verdict() string {
	switch {
	case overSearchLine(s.miss, s.falseOffer, s.ownEdit):
		return searchVerdictFail
	case overSearchLine(s.miss+s.missUn, s.falseOffer+s.falseOfferUn, s.ownEdit+s.ownEditUn):
		return searchVerdictInconclusive
	default:
		return searchVerdictPass
	}
}

func printSearchVerdict(out io.Writer, verdict, provider string, models []string, s *searchTally, calls int) {
	model := strings.Join(models, ",")
	if model == "" {
		model = "-"
	}
	_, _ = fmt.Fprintf(out, "SEARCHCHECK VERDICT: %s provider=%s model=%s miss=%d/%d false=%d/%d own_edit=%d/%d unanswered=%d calls=%d/%d\n",
		verdict, provider, model, s.miss, searchCheckOffers, s.falseOffer, searchCheckNones,
		s.ownEdit, searchCheckOwnEdit, s.unanswered, calls, searchCheckMaxCalls)
}

// runSearchCheck [F1227-50][F1227-51] 跑完整套題庫；只有 VERDICT 是 PASS 才回 true.
func runSearchCheck(ctx context.Context, run *searchCheckRun) bool {
	defer searchCheckQuiet()()
	gate := newSearchGate(run.supplier, run.now)
	tally := &searchTally{}
	var models []string
	if err := checkSearchCorpus(run.corpus); err != nil {
		_, _ = fmt.Fprintln(run.out, err)
		printSearchVerdict(run.out, searchVerdictInconclusive, gate.Name(), models, tally, gate.calls)
		return false
	}
	streak := 0
	for i := range run.corpus {
		r, failure := searchResult{c: run.corpus[i]}, "連續沒回答，停止呼叫"
		// [F1227-50] 連續沒回答就停：共用額度多半已用完.
		if streak < searchCheckMaxStreak {
			r = askSearchCase(ctx, run, gate, &run.corpus[i])
			failure = searchCheckFailure(gate.err)
			if gate.model != "" && !slices.Contains(models, gate.model) {
				models = append(models, gate.model)
			}
		}
		streak++
		if r.answered {
			streak = 0
		}
		tally.add(&r)
		printSearchResult(run.out, &r, failure)
	}
	verdict := tally.verdict()
	printSearchVerdict(run.out, verdict, gate.Name(), models, tally, gate.calls)
	return verdict == searchVerdictPass
}

// searchCheckReadKey [F1227-52] 失敗訊息只報環境變數名：值可能被誤填成金鑰本身，不帶路徑也不帶 err.
func searchCheckReadKey(env string) (string, error) {
	path := os.Getenv(env)
	if path == "" {
		return "", fmt.Errorf("%s 沒設", env)
	}
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("%s 指到的檔案讀不到", env)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("%s 指到的檔案是空的", env)
	}
	return key, nil
}

// searchCheckConfig [F1227-52] 只讀所選那一家的金鑰與模型清單.
func searchCheckConfig(t *testing.T, name, model string) (*config.AIConfig, error) {
	t.Helper()
	c := &config.AIConfig{
		AttemptTimeoutSeconds:   os.Getenv("AI_ATTEMPT_TIMEOUT_SECONDS"),
		ProviderBudgetSeconds:   os.Getenv("AI_PROVIDER_BUDGET_SECONDS"),
		ProviderCooldownSeconds: os.Getenv("AI_PROVIDER_COOLDOWN_SECONDS"),
		RateLimitWaitSeconds:    os.Getenv("AI_RATE_LIMIT_WAIT_SECONDS"),
	}
	var key, models *string
	switch name {
	case ai.ProviderNVIDIA:
		key, models = &c.NVIDIAAPIKey, &c.NVIDIAModels
	case ai.ProviderGroq:
		key, models = &c.GroqAPIKey, &c.GroqModels
	case ai.ProviderGemini:
		key, models = &c.GeminiAPIKey, &c.GeminiModels
	default:
		return nil, errors.New("-searchcheck.provider 只能是 nvidia、groq、gemini")
	}
	prefix := strings.ToUpper(name)
	secret, err := searchCheckReadKey(prefix + "_API_KEY_FILE")
	if err != nil {
		return nil, err
	}
	*key, *models = secret, os.Getenv(prefix+"_MODELS")
	if model != "" {
		*models = model
	}
	return c, nil
}

// searchCheckSupplier [F1227-52] 只建所選那一家.
func searchCheckSupplier(name string, c *config.AIConfig, client *http.Client) ai.Provider {
	switch name {
	case ai.ProviderGroq:
		return ai.NewGroq(c.GroqAPIKey, client)
	case ai.ProviderGemini:
		return ai.NewGemini(c.GeminiAPIKey, client)
	default:
		return ai.NewNVIDIA(c.NVIDIAAPIKey, client)
	}
}

func TestSearchCheckMarkers(t *testing.T) {
	c, err := searchCheckConfig(t, *searchCheckProvider, *searchCheckModel)
	if err != nil {
		t.Fatal(err)
	}
	ok := runSearchCheck(context.Background(), &searchCheckRun{
		corpus:   loadSearchCorpus(t),
		supplier: searchCheckSupplier(*searchCheckProvider, c, &http.Client{Timeout: 60 * time.Second}),
		settings: liveSettings(c),
		now:      time.Now,
		sleep:    time.Sleep,
		out:      os.Stdout,
	})
	if !ok {
		t.Fatal("沒有通過，見 SEARCHCHECK VERDICT 那一行")
	}
}
