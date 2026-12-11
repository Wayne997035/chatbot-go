package webhook

import (
	"bytes"
	"chatbot-go/internal/ai"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	weatherstore "chatbot-go/internal/storage/database/weather"
)

// errWeatherRepo 所有查詢都回錯誤的天氣 repo（fakeWeatherRepo 不會回錯誤）.
type errWeatherRepo struct{}

var errWeatherRepoDown = errors.New("weather repo down")

func (errWeatherRepo) FindByDistrict(context.Context, string) ([]weatherstore.WeatherForecast, error) {
	return nil, errWeatherRepoDown
}

func (errWeatherRepo) FindByDistrictAndCity(context.Context, string, string) (*weatherstore.WeatherForecast, error) {
	return nil, errWeatherRepoDown
}

func (errWeatherRepo) FindAllDistricts(context.Context) ([]weatherstore.DistrictEntry, error) {
	return nil, nil
}

func (errWeatherRepo) Upsert(context.Context, *weatherstore.WeatherForecast) error { return nil }

// captureSlog 把預設 slog 換成寫進 buffer 的 JSON handler，結束時還原.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// recordsByMsg 逐行 Unmarshal 後依 msg 篩選.
func recordsByMsg(t *testing.T, buf *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

// [F24-95] 天氣查詢失敗的 log 不能帶使用者輸入原文與位置.
func TestWeatherLookupFailureLogsNoUserText(t *testing.T) {
	const (
		userText = "我家住在假路一百二十三號"
		city     = "假甲市"
		district = "乙丙區"
		address  = city + district + "假街1號"
		cCity    = "假乙市"
		cDist    = "丙丁區"
	)
	newHandler := func(api *lineAPI) *WebhookHandler {
		h := NewWebhookHandler(api.client, nil, weather.NewLookup(errWeatherRepo{}, nil, 60), nil, conversation.NewManager(nil))
		return h
	}
	assertClean := func(t *testing.T, rec map[string]any, forbidden ...string) {
		t.Helper()
		for _, f := range []string{"district", "city"} {
			if _, has := rec[f]; has {
				t.Errorf("%s field must not be logged: %v", f, rec)
			}
		}
		for k, v := range rec {
			enc, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range forbidden {
				if strings.Contains(string(enc), bad) {
					t.Errorf("field %q leaks %q: %v", k, bad, v)
				}
			}
		}
	}
	const wantReply = "查詢天氣資料時發生錯誤"

	t.Run("by district", func(t *testing.T) {
		buf := captureSlog(t)
		api := newLineAPI(t, nil)
		newHandler(api).replyWeatherQuery(context.Background(), "U1", userText, "tok", geocodeExtracted)
		recs := recordsByMsg(t, buf, "weather lookup by district")
		if len(recs) != 1 {
			t.Fatalf("records = %d: %s", len(recs), buf.String())
		}
		assertClean(t, recs[0], userText)
		if recs[0]["query_len"] != float64(utf8.RuneCountInString(userText)) {
			t.Errorf("query_len = %v", recs[0]["query_len"])
		}
		if !strings.Contains(api.lastReply(t), wantReply) {
			t.Errorf("user must still get the error reply: %s", api.lastReply(t))
		}
	})

	t.Run("by shared location", func(t *testing.T) {
		buf := captureSlog(t)
		api := newLineAPI(t, nil)
		newHandler(api).handleLocationMessage(context.Background(), "U1", address, "tok")
		recs := recordsByMsg(t, buf, "weather lookup by location")
		if len(recs) != 1 {
			t.Fatalf("records = %d: %s", len(recs), buf.String())
		}
		assertClean(t, recs[0], city, district)
		if !strings.Contains(api.lastReply(t), wantReply) {
			t.Errorf("user must still get the error reply: %s", api.lastReply(t))
		}
	})

	t.Run("after clarify", func(t *testing.T) {
		buf := captureSlog(t)
		api := newLineAPI(t, nil)
		h := newHandler(api)
		state := &conversation.State{Candidates: []conversation.CandidateLocation{
			{City: cCity, District: cDist, DisplayName: cCity + cDist},
		}}
		h.handleLocationClarify(context.Background(), "U1", "1", "tok", state)
		recs := recordsByMsg(t, buf, "weather lookup after clarify")
		if len(recs) != 1 {
			t.Fatalf("records = %d: %s", len(recs), buf.String())
		}
		assertClean(t, recs[0], cCity, cDist)
		if !strings.Contains(api.lastReply(t), wantReply) {
			t.Errorf("user must still get the error reply: %s", api.lastReply(t))
		}
	})
}

// [F38-06] 地名服務出錯時的 log 不能帶使用者原文：錯誤若夾帶請求 URL（q= 是原文，含百分比編碼），呼叫點要先過 redact.Error.
// 意圖路徑（geocode query failed）驗一次 log 不含原文；單打短句已不送地名服務（決策 ca1567e6），改驗地名服務 0 次且 log 不含原文；captureSlog 不經 production logger 的全域遮蔽.
func TestGeocodeFailureLogsNoUserText(t *testing.T) {
	const userText = "王小明家"
	leaky := fmt.Errorf("nominatim search: http get: %w", &url.Error{
		Op:  "Get",
		URL: "https://nominatim.openstreetmap.org/search?q=" + url.QueryEscape(userText) + "&format=jsonv2",
		Err: errors.New("context deadline exceeded"),
	})
	forbidden := []string{userText, url.QueryEscape(userText), "q="}
	check := func(t *testing.T, buf *bytes.Buffer, msg string) {
		t.Helper()
		recs := recordsByMsg(t, buf, msg)
		if len(recs) != 1 {
			t.Fatalf("%q records = %d: %s", msg, len(recs), buf.String())
		}
		enc, err := json.Marshal(recs[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range forbidden {
			if strings.Contains(string(enc), bad) {
				t.Errorf("%q leaks %q: %s", msg, bad, enc)
			}
		}
		if recs[0]["query_len"] != float64(utf8.RuneCountInString(userText)) {
			t.Errorf("query_len = %v", recs[0]["query_len"])
		}
	}

	// [F1204-09] 「bare place」子測試（單打短句送地名服務失敗的 log）隨該路徑移除（決策 ca1567e6）：
	// 原文不再送地名服務，也就沒有這行 log；改成斷言地名服務 0 次、log 不含原文.
	t.Run("bare place is no longer sent", func(t *testing.T) {
		buf := captureSlog(t)
		geo := &bareGeocoder{err: leaky}
		f := newBareFixture(t, geo, answerJSON("none", "", "high"), true)
		f.say(t, userText)
		if len(geo.calls) != 0 {
			t.Errorf("geocoder calls = %v, want none", geo.calls)
		}
		if strings.Contains(buf.String(), userText) {
			t.Errorf("log leaked the user text: %s", buf.String())
		}
	})

	t.Run("intent extracted place", func(t *testing.T) {
		buf := captureSlog(t)
		f := newBareFixture(t, &bareGeocoder{err: leaky}, answerJSON("none", "", "high"), true)
		f.h.handleGeocodingFallback(context.Background(), "U1", userText, "tok")
		check(t, buf, "geocode query failed")
	})
}

// ---------- [F1204-27] AI 路徑與退路的日誌：欄位、恰 1 行 INFO、不含原文 / userID / args ----------
// 本段頂層識別字一律 aiT4 開頭.

// aiT4UserID 獨特的 userID（33 字、U 開頭），任何 log 行都不得出現.
const aiT4UserID = "Uait4privacy0123456789abcdef01234"

// aiT4Completer 回固定答案的假 completer：Provider / Model 是固定測試值，記呼叫次數；答案要過 Accept 才算成功（與真 Parse 同一道關）.
type aiT4Completer struct {
	mu     sync.Mutex
	answer string
	calls  int
}

func (c *aiT4Completer) Complete(_ context.Context, req *ai.Request) ai.Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if req.Accept != nil && !req.Accept(c.answer) {
		return ai.Result{Errors: []string{"aiT4 fake: answer rejected"}}
	}
	return ai.Result{Text: c.answer, Provider: "aiT4p", Model: "aiT4m", Attempts: 1}
}

func (c *aiT4Completer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// aiT4Answer 規格 §2 契約的 JSON：intent / confidence / alt / also_ask / args 五欄全給.
func aiT4Answer(t *testing.T, name, confidence, alt string, alsoAsk bool, args map[string]string) string {
	t.Helper()
	if args == nil {
		args = map[string]string{}
	}
	b, err := json.Marshal(map[string]any{"intent": name, "confidence": confidence, "alt": alt, "also_ask": alsoAsk, "args": args})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// aiT4Fixture 黃金檔夾具 + 真 intent.New(假 completer) + captureSlog.
func aiT4Fixture(t *testing.T, answer string) (*legacyGoldenFixture, *aiT4Completer, *bytes.Buffer) {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	c := &aiT4Completer{answer: answer}
	f.h.WithIntent(intent.New(c))
	return f, c, captureSlog(t)
}

// aiT4Send 清空 buffer 後以 processEvents 送一則（才會經 handleEventSafely 掛上 req）.
func aiT4Send(t *testing.T, f *legacyGoldenFixture, buf *bytes.Buffer, text string) {
	t.Helper()
	buf.Reset()
	f.h.processEvents(context.Background(), webhookBody(t, textEvent(map[string]string{"type": "user", "userId": aiT4UserID}, text)))
}

// aiT4Records 逐行 Unmarshal 全部 log（壞行 Fatalf）.
func aiT4Records(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func aiT4Pick(recs []map[string]any, msg string) []map[string]any {
	var out []map[string]any
	for _, r := range recs {
		if r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

// aiT4NoLeak 每筆記錄 Marshal 後不得含任何禁字.
func aiT4NoLeak(t *testing.T, recs []map[string]any, forbidden []string) {
	t.Helper()
	for _, r := range recs {
		enc, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range forbidden {
			if strings.Contains(string(enc), bad) {
				t.Errorf("log line leaks %q: %s", bad, enc)
			}
		}
	}
}

// aiT4HasExactKeys 記錄的鍵集合恰為 want.
func aiT4HasExactKeys(t *testing.T, rec map[string]any, want ...string) {
	t.Helper()
	if len(rec) != len(want) {
		t.Errorf("keys = %v, want exactly %v", rec, want)
		return
	}
	for _, k := range want {
		if _, ok := rec[k]; !ok {
			t.Errorf("missing key %q in %v", k, rec)
		}
	}
}

// aiT4SameReq 同一則訊息的記錄 req 全相同且是 16 位小寫 hex；回傳那個 req.
func aiT4SameReq(t *testing.T, recs ...map[string]any) {
	t.Helper()
	first, _ := recs[0]["req"].(string)
	for _, r := range recs {
		req, _ := r["req"].(string)
		if !reqHex16.MatchString(req) || req != first {
			t.Errorf("req of %q = %q, want the same 16-hex id as %q", r["msg"], req, first)
		}
	}
}

// aiT4Want AI 路徑一則訊息的預期.
type aiT4Want struct {
	step, route, intent, confidence string
}

// aiT4CheckAI 一則 AI 判斷成功的訊息：恰 1 行 INFO「text message handled」、恰 1 行「intent routed」（鍵集合與值）、
// 沒有退路 log、禁字 0 出現、同則 req 相同.
func aiT4CheckAI(t *testing.T, buf *bytes.Buffer, w aiT4Want, forbidden []string) []map[string]any {
	t.Helper()
	recs := aiT4Records(t, buf)
	handled := aiT4Pick(recs, "text message handled")
	if len(handled) != 1 || handled[0]["level"] != "INFO" || handled[0]["step"] != w.step {
		t.Fatalf("text message handled = %v, want exactly 1 INFO line with step %q: %s", handled, w.step, buf.String())
	}
	routed := aiT4Pick(recs, "intent routed")
	if len(routed) != 1 {
		t.Fatalf("intent routed records = %d, want 1: %s", len(routed), buf.String())
	}
	r := routed[0]
	aiT4HasExactKeys(t, r, "time", "level", "msg", "intent", "confidence", "route", "req")
	if r["level"] != "INFO" || r["intent"] != w.intent || r["confidence"] != w.confidence || r["route"] != w.route {
		t.Errorf("intent routed = %v, want intent=%s confidence=%s route=%s", r, w.intent, w.confidence, w.route)
	}
	if n := len(aiT4Pick(recs, "intent fallback to legacy")); n != 0 {
		t.Errorf("intent fallback to legacy records = %d, want 0 on the AI path", n)
	}
	same := []map[string]any{handled[0], r}
	same = append(same, aiT4Pick(recs, "intent classified")...)
	aiT4SameReq(t, same...)
	aiT4NoLeak(t, recs, forbidden)
	return recs
}

func aiT4Forbidden(text string, fragments ...string) []string {
	return append([]string{aiT4UserID, text}, fragments...)
}

// [F1204-27] AI 路徑每個出口的日誌：route 值、恰 1 行「intent routed」與「text message handled」、同則 req 相同、不含原文 / userID / args.
func TestAIIntentLogsFieldsWithoutUserText(t *testing.T) {
	const meal = "午餐吃了牛肉麵"
	mealFragments := []string{"牛肉麵", "吃了"}

	t.Run("log_meal_handled", func(t *testing.T) {
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceHigh, "", false, nil)
		aiT4Send(t, f, buf, meal)
		recs := aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "handled", intent.LogMeal, intent.ConfidenceHigh}, aiT4Forbidden(meal, mealFragments...))
		if len(f.meals.Items) != 1 {
			t.Errorf("meals = %d, want 1", len(f.meals.Items))
		}
		classified := aiT4Pick(recs, "intent classified")
		if len(classified) != 1 {
			t.Fatalf("intent classified records = %d, want 1", len(classified))
		}
		aiT4HasExactKeys(t, classified[0], "time", "level", "msg", "intent", "confidence", "provider", "model", "latency_ms", "req")
		if classified[0]["provider"] != "aiT4p" || classified[0]["model"] != "aiT4m" {
			t.Errorf("provider/model = %v/%v, want aiT4p/aiT4m", classified[0]["provider"], classified[0]["model"])
		}
	})

	t.Run("guard_rewrites_carry_req", func(t *testing.T) { // [F1211-07]：守門改寫的 log 要對得回是哪一則訊息，而且不帶原文
		for _, c2 := range []struct {
			text, msg string
			want      aiT4Want
		}{
			{"我體重50公斤 午餐吃了牛肉麵", "intent guard: meal with body data asked", aiT4Want{"aiIntent", "gate", intent.LogMeal, intent.ConfidenceLow}},
			{"跑步 30分鐘 身高 175", "intent guard: sport with body data forced to ask", aiT4Want{"aiIntent", "handled", intent.LogWorkout, intent.ConfidenceHigh}},
		} {
			f, c, buf := aiT4Fixture(t, "")
			c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceLow, intent.LogWorkout, false, nil)
			aiT4Send(t, f, buf, c2.text)
			recs := aiT4CheckAI(t, buf, c2.want, aiT4Forbidden(c2.text, "牛肉麵", "跑步"))
			guard, routed := aiT4Pick(recs, c2.msg), aiT4Pick(recs, "intent routed")
			if len(guard) != 1 || len(routed) != 1 {
				t.Fatalf("%q records = %d, intent routed = %d, want 1/1", c2.msg, len(guard), len(routed))
			}
			aiT4HasExactKeys(t, guard[0], "time", "level", "msg", "intent", "confidence", "req")
			if guard[0]["req"] == "" || guard[0]["req"] != routed[0]["req"] {
				t.Errorf("guard req = %v, routed req = %v, want the same non-empty id", guard[0]["req"], routed[0]["req"])
			}
		}
	})

	t.Run("also_ask_handled", func(t *testing.T) {
		const text = "午餐吃了牛肉麵 熱量多少"
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceHigh, "", true, nil)
		aiT4Send(t, f, buf, text)
		aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "handled", intent.LogMeal, intent.ConfidenceHigh}, aiT4Forbidden(text, "牛肉麵", "熱量"))
		if len(f.meals.Items) != 1 {
			t.Errorf("meals = %d, want 1", len(f.meals.Items))
		}
	})

	t.Run("add_to_meal_args", func(t *testing.T) {
		const text = "再加一杯珍奶"
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.AddToMeal, intent.ConfidenceHigh, "", false, map[string]string{"food": "一杯珍奶"})
		aiT4Send(t, f, buf, text)
		aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "handled", intent.AddToMeal, intent.ConfidenceHigh}, aiT4Forbidden(text, "一杯珍奶", "珍奶"))
	})

	t.Run("declined_to_assistant", func(t *testing.T) {
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceHigh, "", false, nil)
		f.h.mealRepo = nil
		aiT4Send(t, f, buf, meal)
		aiT4CheckAI(t, buf, aiT4Want{"assistant", "declined", intent.LogMeal, intent.ConfidenceHigh}, aiT4Forbidden(meal, mealFragments...))
		if len(f.meals.Items) != 0 || f.qa.count() != 1 {
			t.Errorf("meals=%d qa=%d, want 0 meals and 1 assistant call", len(f.meals.Items), f.qa.count())
		}
	})

	t.Run("gate_veto_card", func(t *testing.T) {
		const text = "午餐吃了牛肉麵 是不是太油"
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceHigh, "", false, nil)
		aiT4Send(t, f, buf, text)
		recs := aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "gate", intent.LogMeal, intent.ConfidenceHigh}, aiT4Forbidden(text, "牛肉麵", "太油"))
		if n := len(aiT4Pick(recs, "intent clarify card")); n != 1 {
			t.Errorf("intent clarify card records = %d, want 1", n)
		}
		if len(f.meals.Items) != 0 {
			t.Errorf("meals = %d, want 0 (the veto asks first)", len(f.meals.Items))
		}
	})

	t.Run("gate_answer", func(t *testing.T) {
		const text = "跑步 會消耗比較多就對了"
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.AskQuestion, intent.ConfidenceLow, intent.Chitchat, false, nil)
		aiT4Send(t, f, buf, text)
		recs := aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "gate", intent.AskQuestion, intent.ConfidenceLow}, aiT4Forbidden(text, "消耗", "跑步"))
		if n := len(aiT4Pick(recs, "intent clarify card")); n != 0 {
			t.Errorf("intent clarify card records = %d, want 0 (all-read candidates are answered directly)", n)
		}
		if f.qa.count() != 1 {
			t.Errorf("assistant calls = %d, want 1", f.qa.count())
		}
	})

	t.Run("clarify_button", func(t *testing.T) {
		const button = "記成一餐"
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceLow, "", false, nil)
		aiT4Send(t, f, buf, meal)
		aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "gate", intent.LogMeal, intent.ConfidenceLow}, aiT4Forbidden(meal, mealFragments...))
		buf.Reset()
		aiT4Send(t, f, buf, button)
		aiT4CheckAI(t, buf, aiT4Want{"conversation", "handled", intent.LogMeal, intent.ConfidenceHigh}, aiT4Forbidden(meal, "牛肉麵", button))
		if len(f.meals.Items) != 1 || c.count() != 1 {
			t.Errorf("meals=%d classifier calls=%d, want 1 meal and 1 classifier call (the tap must not call the AI)", len(f.meals.Items), c.count())
		}
	})

	t.Run("cache_hit", func(t *testing.T) {
		const text = "今天心情不錯出門走走"
		f, _, _ := aiT2CacheFixture(t, aiT2Decision(intent.Chitchat, intent.ConfidenceHigh))
		c := &aiT4Completer{answer: aiT4Answer(t, intent.Chitchat, intent.ConfidenceHigh, "", false, nil)}
		f.h.WithIntent(intent.New(c))
		buf := captureSlog(t)
		forbidden := aiT4Forbidden(text, "心情", "出門")
		aiT4Send(t, f, buf, text)
		aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "handled", intent.Chitchat, intent.ConfidenceHigh}, forbidden)
		aiT4Send(t, f, buf, text)
		recs := aiT4CheckAI(t, buf, aiT4Want{"aiIntent", "handled", intent.Chitchat, intent.ConfidenceHigh}, forbidden)
		classified := aiT4Pick(recs, "intent classified")
		if len(classified) != 1 || classified[0]["cache"] != true {
			t.Errorf("second message intent classified = %v, want exactly 1 with cache=true", classified)
		}
		if c.count() != 1 {
			t.Errorf("classifier calls = %d, want 1", c.count())
		}
	})

	t.Run("unrouted_to_assistant", func(t *testing.T) {
		old, had := intentRoutes[intent.LogMeal]
		delete(intentRoutes, intent.LogMeal)
		t.Cleanup(func() {
			if had {
				intentRoutes[intent.LogMeal] = old
			}
		})
		f, c, buf := aiT4Fixture(t, "")
		c.answer = aiT4Answer(t, intent.LogMeal, intent.ConfidenceHigh, "", false, nil)
		aiT4Send(t, f, buf, meal)
		aiT4CheckAI(t, buf, aiT4Want{"assistant", "unrouted", intent.LogMeal, intent.ConfidenceHigh}, aiT4Forbidden(meal, mealFragments...))
		if len(f.meals.Items) != 0 || f.qa.count() != 1 {
			t.Errorf("meals=%d qa=%d, want 0 meals and 1 assistant call", len(f.meals.Items), f.qa.count())
		}
	})
}

// [F1204-27] 退路（AI 不可用的六種觸發）的日誌：恰 1 行 INFO「text message handled」且不是 aiIntent、沒有「intent routed」、
// fallback 原因對、不含原文 / userID、fallback 與 classify failed 的 req 等於同則的步驟行.
func TestFallbackLogsFieldsWithoutUserText(t *testing.T) {
	// 觸發名 → 預期原因；"" = 分類器 nil（disabled 刻意不記 log）.
	wantReason := map[string]string{
		"classifier nil":                   "",
		"classifier returns timeout error": "timeout",
		"all providers failed":             "unavailable",
		"invalid output":                   "invalid_output",
		"daily limit exhausted":            "daily_limit",
		"remaining time below 46s":         "budget",
	}
	// 有「intent classify failed」的觸發（真的叫了分類器）.
	classifyFailed := map[string]bool{"classifier returns timeout error": true, "all providers failed": true, "invalid output": true}
	texts := []string{"午餐吃了牛肉麵", "深蹲 60公斤 5組5下", "跑步 會消耗比較多就對了"}
	forbidden := append([]string{"U1"}, texts...)
	forbidden = append(forbidden, "牛肉麵", "深蹲", "消耗")

	for _, trig := range aiT2Triggers() {
		reason, known := wantReason[trig.name]
		if !known {
			t.Fatalf("trigger %q is not in the expected-reason table: aiT2Triggers changed, update this test", trig.name)
		}
		t.Run(trig.name, func(t *testing.T) {
			f := newLegacyGoldenFixture(t)
			trig.setup(t, f)
			buf := captureSlog(t)
			for _, text := range texts {
				buf.Reset()
				f.send(t, text)
				recs := aiT4Records(t, buf)
				handled := aiT4Pick(recs, "text message handled")
				if len(handled) != 1 || handled[0]["level"] != "INFO" || handled[0]["step"] == "aiIntent" {
					t.Fatalf("text message handled = %v, want exactly 1 INFO line whose step is not aiIntent: %s", handled, buf.String())
				}
				if n := len(aiT4Pick(recs, "intent routed")); n != 0 {
					t.Errorf("intent routed records = %d, want 0 on the fallback path", n)
				}
				fallbacks := aiT4Pick(recs, "intent fallback to legacy")
				wantFallbacks := 1
				if reason == "" {
					wantFallbacks = 0
				}
				if len(fallbacks) != wantFallbacks {
					t.Fatalf("intent fallback to legacy records = %d, want %d: %s", len(fallbacks), wantFallbacks, buf.String())
				}
				same := []map[string]any{handled[0]}
				for _, fb := range fallbacks {
					if fb["fallback"] != reason {
						t.Errorf("fallback = %v, want %q", fb["fallback"], reason)
					}
					same = append(same, fb)
				}
				failed := aiT4Pick(recs, "intent classify failed")
				if classifyFailed[trig.name] != (len(failed) == 1) || len(failed) > 1 {
					t.Errorf("intent classify failed records = %d, want %v", len(failed), classifyFailed[trig.name])
				}
				same = append(same, failed...)
				aiT4SameReq(t, same...)
				aiT4NoLeak(t, recs, forbidden)
			}
		})
	}
}
