package webhook

import (
	"chatbot-go/internal/ai"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// [F1204-04] 新分流管線（textSteps: staleDeleteConfirm → conversation → fixedCommand → aiIntent → assistant）的測試.
// 夾具重用 T0 的黃金檔夾具（運動、餐點、身體資料、地名服務、問答、重訓 AI 全接齊），本檔頂層識別字一律 aiT2 開頭.

// aiT2Classifier 計次的假分類器：res/err 固定回覆；block 時卡到 ctx 結束（模擬逾時）；記錄收到的封閉旗標.
type aiT2Classifier struct {
	mu    sync.Mutex
	calls int
	texts []string // 每次收到的原文（只在測試裡記，用來分辨是哪幾句被送去分類）
	hints []intent.Hints
	res   intent.Decision
	err   error
	block bool
}

func (c *aiT2Classifier) Classify(ctx context.Context, text string, hints intent.Hints) (intent.Decision, error) {
	c.mu.Lock()
	c.calls++
	c.texts = append(c.texts, text)
	c.hints = append(c.hints, hints)
	res, err, block := c.res, c.err, c.block
	c.mu.Unlock()
	if block {
		<-ctx.Done()
		return intent.Decision{}, intent.ErrUnavailable
	}
	return res, err
}

func (c *aiT2Classifier) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// aiT2RawCompleter 不管 Accept、一律回固定文字的 completer（模擬供應商回了不合格式的內容）.
type aiT2RawCompleter struct{ text string }

func (c aiT2RawCompleter) Complete(context.Context, *ai.Request) ai.Result {
	return ai.Result{Text: c.text, Provider: "fake", Model: "m"}
}

// aiT2Divergent 一個「如果被叫到就會讓結果和黃金檔不同」的分類結果：判成閒聊 high（稽核：被叫到 → 落問答，不寫入）.
var aiT2Divergent = intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}

// aiT2Trigger 規格 §5 退路表的一種觸發；setup 設好夾具並回傳這個情境的分類器（nil = 沒有分類器），noCall = 這個觸發下分類器一次都不該被叫.
type aiT2Trigger struct {
	name   string
	noCall bool
	setup  func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier
}

func aiT2Triggers() []aiT2Trigger {
	return []aiT2Trigger{
		{"classifier nil", false, func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier {
			f.h.WithIntent(nil)
			return nil
		}},
		{"classifier returns timeout error", false, func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier {
			c := &aiT2Classifier{err: context.DeadlineExceeded}
			f.h.WithIntent(c)
			return c
		}},
		{"all providers failed", false, func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier {
			f.h.WithIntent(intent.New(&legacyGoldenCompleter{})) // 沒有答案 = 每次都失敗
			return nil
		}},
		{"invalid output", false, func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier {
			f.h.WithIntent(intent.New(aiT2RawCompleter{text: `{"intent":"delete_all","confidence":"high"}`}))
			return nil
		}},
		{"daily limit exhausted", true, func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier {
			// 上限設 1 並先用掉那 1 次；字面值 300 的版本見 TestIntentDailyLimitPerUser.
			f.h.WithLimits(&DailyLimits{Intent: 1})
			if !f.h.withinDailyLimit(context.Background(), "intent:count", fromUser["userId"], 1) {
				t.Fatal("first daily count must be within the limit")
			}
			c := &aiT2Classifier{res: aiT2Divergent}
			f.h.WithIntent(c)
			return c
		}},
		{"remaining time below 46s", true, func(t *testing.T, f *legacyGoldenFixture) *aiT2Classifier {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			t.Cleanup(cancel)
			f.parent = ctx
			c := &aiT2Classifier{res: aiT2Divergent}
			f.h.WithIntent(c)
			return c
		}},
	}
}

// [F1204-04] AI 不可用的每一種觸發，每句語料的結果都與 b083edf 黃金檔相同（規格 §5 退路表）；沒有分類器被叫到（額度、時間不足）也相同.
func TestFallbackMatchesLegacyGolden(t *testing.T) {
	golden := legacyGoldenLoad(t)
	for _, trig := range aiT2Triggers() {
		t.Run(trig.name, func(t *testing.T) {
			total := 0
			rows := 0
			for i := range golden {
				row := &golden[i]
				if row.SkipReason != "" {
					continue
				}
				var c *aiT2Classifier
				got := legacyGoldenRunWith(t, row.ID, row.Text, func(f *legacyGoldenFixture) { c = trig.setup(t, f) })
				if c != nil {
					total += c.count()
				}
				if diff := legacyGoldenDiff(t, row.Expected, got); diff != "" {
					t.Errorf("%s: fallback result differs from the golden file: %s", row.ID, diff)
				}
				rows++
			}
			if rows < 100 {
				t.Fatalf("only %d golden rows were compared", rows)
			}
			if trig.noCall && total != 0 {
				t.Errorf("classifier was called %d times, want 0 for this trigger", total)
			}
			if trig.name == "classifier returns timeout error" && total == 0 {
				t.Error("the failing classifier was never consulted: the trigger is vacuous")
			}
		})
	}
}

// [F1204-04] 真的逾時：分類階段上限到了（ctx 到期），退路結果與黃金檔相同.
func TestFallbackRealClassifierTimeout(t *testing.T) {
	golden := legacyGoldenLoad(t)
	want := map[string]bool{"A1": true, "A4": true, "C03": true}
	checked := 0
	for i := range golden {
		row := &golden[i]
		if row.SkipReason != "" || !want[row.ID] {
			continue
		}
		f := newLegacyGoldenFixture(t)
		c := &aiT2Classifier{block: true}
		f.h.WithIntent(c).WithLimits(&DailyLimits{IntentTimeout: 50 * time.Millisecond})
		// 沒有期限的 ctx：階段上限 = 設定值 50ms（有期限時 < 2 秒的階段預算本來就不叫）.
		f.h.handleTextMessage(context.Background(), fromUser["userId"], row.Text, "tok")
		got := f.observe(t, []legacyGoldenTurn{aiT2LastTurn(t, f)})
		if c.count() != 1 {
			t.Errorf("%s: classifier calls = %d, want 1", row.ID, c.count())
		}
		if diff := legacyGoldenDiff(t, row.Expected, got); diff != "" {
			t.Errorf("%s: timeout fallback differs from the golden file: %s", row.ID, diff)
		}
		checked++
	}
	if checked != len(want) {
		t.Fatalf("checked %d rows, want %d", checked, len(want))
	}
}

// aiT2Fixture 黃金檔夾具 + 計次分類器.
func aiT2Fixture(t *testing.T, res *intent.Decision) (*legacyGoldenFixture, *aiT2Classifier) {
	t.Helper()
	f := newLegacyGoldenFixture(t)
	c := &aiT2Classifier{res: *res}
	f.h.WithIntent(c)
	return f, c
}

// [F1204-04] 高信心但 handler 前置條件不成立（Declined）→ 問答，不回 legacy 規則搶訊息.
func TestDeclinedGoesToAssistantNotLegacy(t *testing.T) {
	const text = "午餐吃了牛肉麵"
	// 正對照：AI 停用時 legacy 規則把它記成一餐、不問答.
	off := newLegacyGoldenFixture(t)
	off.send(t, text)
	if len(off.meals.Items) != 1 || off.qa.count() != 0 {
		t.Fatalf("control: legacy must record the meal without the assistant: meals=%d qa=%d", len(off.meals.Items), off.qa.count())
	}

	old := intentRoutes[intent.LogMeal]
	t.Cleanup(func() { intentRoutes[intent.LogMeal] = old })
	intentRoutes[intent.LogMeal] = intentRoute{func(*WebhookHandler, context.Context, *textMessage, *intent.Decision) routeOutcome {
		return routeDeclined
	}}
	f, c := aiT2Fixture(t, &intent.Decision{Intent: intent.LogMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{}})
	turn := f.send(t, text)

	if c.count() != 1 {
		t.Errorf("classifier calls = %d, want 1", c.count())
	}
	if len(f.meals.Items) != 0 || f.estimate.count() != 0 {
		t.Errorf("Declined must not fall back to the legacy meal rule: meals=%d estimates=%d", len(f.meals.Items), f.estimate.count())
	}
	if f.qa.count() != 1 {
		t.Errorf("assistant calls = %d, want 1", f.qa.count())
	}
	if len(turn.Replies) != 1 || !strings.Contains(turn.Replies[0][0].Text, legacyGoldenQAAnswer) {
		t.Errorf("want exactly one reply carrying the assistant answer, got %+v", turn.Replies)
	}
}

// aiT2Decision 高信心與低信心的四種意圖.
func aiT2Decision(name, confidence string) *intent.Decision {
	d := &intent.Decision{Intent: name, Confidence: confidence, Args: map[string]string{}}
	if name == intent.WeatherQuery {
		d.Args["place"] = "日月潭"
	}
	return d
}

// [F1204-04][F1204-29] 分派表接手全部意圖後，高信心的記餐、記運動、查天氣、改紀錄經各自的 route 留下痕跡；
// 非 high 一律不分派不寫入；問答類意圖走問答.
func TestIntentRoutesDispatchByConfidence(t *testing.T) {
	type fixture struct {
		f   *editFixture
		geo *legacyGoldenGeocoder
		c   *aiT2Classifier
	}
	setup := func(t *testing.T, res *intent.Decision) fixture {
		t.Helper()
		f := newEditFixture(t, noodleText)
		f.seedMeal(t, "U1", "麵包", 250, f.now.Add(-time.Hour)) // runRecordEdit 要有可改的紀錄才會叫規劃器
		geo := &legacyGoldenGeocoder{}
		f.h.geocoder = geo
		c := &aiT2Classifier{res: *res}
		f.h.WithIntent(c)
		return fixture{f, geo, c}
	}
	cases := []struct {
		name, intent, text string
		// effect 這個意圖高信心時留下的痕跡次數（寫入或呼叫）.
		effect func(fx fixture) int
	}{
		{"log_meal", intent.LogMeal, "午餐吃了牛肉麵", func(fx fixture) int { return len(fx.f.meals.Items) }},
		{"log_workout", intent.LogWorkout, "深蹲 60公斤 5組5下", func(fx fixture) int { return len(fx.f.workouts.Items) }},
		{"weather_query", intent.WeatherQuery, "日月潭天氣", func(fx fixture) int { return len(fx.geo.queries()) }},
		{"edit_record", intent.EditRecord, "把午餐改成牛肉麵", func(fx fixture) int { return int(fx.f.planner.calls.Load()) }},
	}
	t.Run("high_confidence_dispatched", func(t *testing.T) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fx := setup(t, aiT2Decision(tc.intent, intent.ConfidenceHigh))
				before := tc.effect(fx)
				fx.f.sayAs(t, "U1", tc.text)
				if fx.c.count() != 1 {
					t.Errorf("classifier calls = %d, want 1", fx.c.count())
				}
				if got := tc.effect(fx) - before; got == 0 {
					t.Errorf("high confidence %s must reach its handler (no write or call observed)", tc.intent)
				}
			})
		}
	})
	t.Run("low_confidence_not_dispatched", func(t *testing.T) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fx := setup(t, aiT2Decision(tc.intent, intent.ConfidenceLow))
				qaBefore := len(fx.f.qa.asked)
				mealsBefore := len(fx.f.meals.Items) // setup 為了改紀錄先放了一筆餐點
				fx.f.sayAs(t, "U1", tc.text)
				if fx.c.count() != 1 {
					t.Errorf("classifier calls = %d, want 1", fx.c.count())
				}
				if len(fx.f.meals.Items) != mealsBefore || len(fx.f.workouts.Items) != 0 || len(fx.geo.queries()) != 0 || fx.f.planner.calls.Load() != 0 {
					t.Errorf("no write or call allowed: meals=%d (was %d) workouts=%d geocoder=%v planner=%d",
						len(fx.f.meals.Items), mealsBefore, len(fx.f.workouts.Items), fx.geo.queries(), fx.f.planner.calls.Load())
				}
				// [F1204-19] 寫入類低信心出反問卡（規格 §2 規則 2），讀類（weather_query）以原文問答（規則 3）.
				wantQA, wantCard := 1, false
				if tc.intent != intent.WeatherQuery {
					wantQA, wantCard = 0, true
				}
				if got := len(fx.f.qa.asked) - qaBefore; got != wantQA {
					t.Errorf("assistant calls = %d, want exactly %d", got, wantQA)
				}
				st, _ := fx.f.h.convManager.Get(context.Background(), "U1")
				if gotCard := st != nil && st.Type == conversation.TypeIntentClarify; gotCard != wantCard {
					t.Errorf("clarify card state = %v, want %v (state %+v)", gotCard, wantCard, st)
				}
				if wantCard && !strings.Contains(fx.f.api.lastReply(t), "我不太確定你的意思，要我做哪一個？") {
					t.Errorf("reply = %s, want the clarify card", fx.f.api.lastReply(t))
				}
			})
		}
	})
	t.Run("read_intents_go_to_assistant", func(t *testing.T) {
		for _, name := range []string{intent.AskQuestion, intent.Chitchat, intent.None} {
			fx := setup(t, aiT2Decision(name, intent.ConfidenceHigh))
			qaBefore := len(fx.f.qa.asked)
			fx.f.sayAs(t, "U1", "跑步 會消耗比較多就對了")
			if got := len(fx.f.qa.asked) - qaBefore; got != 1 || len(fx.f.workouts.Items) != 0 {
				t.Errorf("%s: assistant calls = %d, workouts = %d; want 1 and 0", name, got, len(fx.f.workouts.Items))
			}
		}
	})
}

// [F1204-04] AI 路徑絕不用 geocodeBareText：單打短句交給分類器判，地名服務只收 Parse 驗證過的 place.
func TestAIPathNeverBareGeocode(t *testing.T) {
	for _, name := range []string{intent.None, intent.Chitchat, intent.AskQuestion} {
		for _, text := range []string{"天母", "陽明山", "日月潭", "中山", "游30分鐘嗎"} {
			f, c := aiT2Fixture(t, aiT2Decision(name, intent.ConfidenceHigh))
			turn := f.send(t, text)
			if c.count() != 1 {
				t.Errorf("%s/%s: classifier calls = %d, want 1", name, text, c.count())
			}
			if got := f.geo.queries(); len(got) != 0 {
				t.Errorf("%s/%s: the raw text reached the geocoder: %v", name, text, got)
			}
			if f.qa.count() != 1 || len(turn.Replies) != 1 {
				t.Errorf("%s/%s: want the assistant to answer once, qa=%d replies=%d", name, text, f.qa.count(), len(turn.Replies))
			}
		}
	}
	// 對照：AI 判 weather_query 並抽出 place → 地名服務恰 1 次，參數就是 place 本身（不是原文）.
	f, _ := aiT2Fixture(t, aiT2Decision(intent.WeatherQuery, intent.ConfidenceHigh))
	f.send(t, "請問日月潭好玩嗎")
	if got := f.geo.queries(); len(got) != 1 || got[0] != "日月潭" {
		t.Errorf("geocoder queries = %v, want exactly [日月潭]", got)
	}
}

// [F1204-04] 進行中的對話不經 AI；狀態過期（清掉）後同一句要叫分類器.
func TestConversationSkipsAI(t *testing.T) {
	f := newLegacyGoldenFixture(t)
	c := &aiT2Classifier{err: intent.ErrUnavailable} // 第 1 句走退路（legacy 回問組數、建立對話狀態）
	f.h.WithIntent(c)

	f.send(t, legacyAskSetsText)
	if st, err := f.h.convManager.Get(context.Background(), fromUser["userId"]); err != nil || st == nil || st.Type != conversation.TypeStrengthSets {
		t.Fatalf("setup: want a strength-sets conversation state, got %+v err=%v", st, err)
	}
	callsBefore := c.count()
	if callsBefore != 1 {
		t.Fatalf("first message must consult the classifier once, got %d", callsBefore)
	}

	f.send(t, "5組5下")
	if got := c.count(); got != callsBefore {
		t.Errorf("answer inside a conversation called the classifier: %d -> %d", callsBefore, got)
	}
	if len(f.workouts.Items) != 1 {
		t.Errorf("the answer must be handled by the conversation: workouts = %d, want 1", len(f.workouts.Items))
	}

	// 狀態過期：同樣的一句回到 AI 步驟.
	if err := f.h.convManager.Delete(context.Background(), fromUser["userId"]); err != nil {
		t.Fatal(err)
	}
	f.send(t, "5組5下")
	if got := c.count(); got != callsBefore+1 {
		t.Errorf("after the state expired the same sentence must call the classifier once: %d -> %d", callsBefore, got)
	}
}

// [F1204-05] 固定指令（程式產生的按鈕字）分類器 0 次、恰好 1 則回覆；加一個字或手打別名必須叫分類器 1 次（先經 AI）.
func TestFixedCommandsSkipAI(t *testing.T) {
	fixed := []string{
		keywordToday, keywordWeek, keywordLogWorkout, keywordHelp, keywordWeather, keywordTodayMeals,
		keywordAsk, keywordCancel, keywordConfirm, keywordFixThis, "跑步", "3公里", keywordWeatherWarningOn,
		"問 今天天氣如何", "記錄：牛肉麵",
	}
	for _, text := range fixed {
		t.Run("fixed/"+text, func(t *testing.T) {
			f, c := aiT2Fixture(t, aiT2Decision(intent.None, intent.ConfidenceHigh))
			turn := f.send(t, text)
			if c.count() != 0 {
				t.Errorf("fixed command %q called the classifier %d times", text, c.count())
			}
			if len(turn.Replies) != 1 {
				t.Errorf("replies = %d, want exactly 1", len(turn.Replies))
			}
		})
	}
	aliases := []string{"今日統計嗎", "功能", "選單", "help", "?", "週統計", "今天消耗", "我的資料", "使用說明", "只吃一半"}
	for _, text := range aliases {
		t.Run("typed/"+text, func(t *testing.T) {
			f, c := aiT2Fixture(t, aiT2Decision(intent.None, intent.ConfidenceHigh))
			turn := f.send(t, text)
			if c.count() != 1 {
				t.Errorf("typed %q must go through the classifier once, got %d", text, c.count())
			}
			if len(turn.Replies) != 1 {
				t.Errorf("replies = %d, want exactly 1", len(turn.Replies))
			}
		})
	}
	// AI 停用時別名仍由退路的別名表接住（行為與 b083edf 相同）.
	t.Run("aliases still work as the fallback when AI is off", func(t *testing.T) {
		f := newLegacyGoldenFixture(t)
		turn := f.send(t, "功能")
		if len(turn.Replies) != 1 || turn.Replies[0][0].Text != helpMessage {
			t.Errorf("alias 功能 with AI off must reply helpMessage, got %+v", turn.Replies)
		}
	})
}

// [F1204-04] LastTurnOfferedEdit 旗標：只在使用者的肯定短句且助理剛提議改紀錄時才為真（封閉旗標，不送自由文字）.
func TestClassifierHintsAreClosedFlags(t *testing.T) {
	f, c := aiT2Fixture(t, aiT2Decision(intent.None, intent.ConfidenceHigh))
	f.send(t, "午餐吃了牛肉麵")
	if len(c.hints) != 1 || c.hints[0] != (intent.Hints{}) {
		t.Errorf("a plain sentence must carry no flags, got %+v", c.hints)
	}
}

// aiT2LastTurn 夾具目前所有回覆組成的一輪（直呼 handleTextMessage 時沒有 send 的回傳值可用）.
func aiT2LastTurn(t *testing.T, f *legacyGoldenFixture) legacyGoldenTurn {
	t.Helper()
	turn := legacyGoldenTurn{Replies: [][]legacyGoldenMsg{}}
	for _, r := range f.api.replies {
		turn.Replies = append(turn.Replies, legacyGoldenMessages(t, r))
	}
	return turn
}

// aiT2CacheFixture 黃金檔夾具 + miniredis 當 h.limiter（分類快取與每日計數都走它）.
func aiT2CacheFixture(t *testing.T, res *intent.Decision) (*legacyGoldenFixture, *aiT2Classifier, *miniredis.Miniredis) {
	t.Helper()
	f, c := aiT2Fixture(t, res)
	mr := miniredis.RunT(t)
	f.h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = f.h.limiter.Close() })
	return f, c, mr
}

// [F1204-07] 同句分類快取：第 2 次同一句分類器 0 次、每日額度不再 +1；update_profile 不入快取、失敗不快取；
// 鍵與值不含 userID 與原文；Redis nil 或掛掉 = 不快取、照常分類.
func TestClassifyCache(t *testing.T) {
	const text = "今天心情不錯出門走走"
	chitchat := &intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}}

	t.Run("second identical sentence skips the classifier and does not count against the daily limit", func(t *testing.T) {
		f, c, _ := aiT2CacheFixture(t, chitchat)
		f.h.WithLimits(&DailyLimits{Intent: 2})
		const other, third = "另一句完全不同的話", "第三句也不一樣的話"
		f.send(t, text)
		f.send(t, text) // 命中：不叫分類器、不扣額度
		f.send(t, other)
		f.send(t, third) // 額度 2 次已被 text 與 other 用掉 → 走退路，分類器不被叫
		if want := []string{text, other}; !slices.Equal(c.texts, want) {
			t.Errorf("classifier saw %q, want %q: the repeated sentence must be a free cache hit, the third distinct one is over the limit", c.texts, want)
		}
		if f.qa.count() != 4 {
			t.Errorf("assistant calls = %d, want 4 (every message answered)", f.qa.count())
		}
	})

	t.Run("key has no userID and value has no original text", func(t *testing.T) {
		f, c, mr := aiT2CacheFixture(t, chitchat)
		f.send(t, text)
		f.h.handleTextMessage(context.Background(), "U2", text, "tok") // 另一個人說同一句：命中
		if c.count() != 1 {
			t.Fatalf("classifier calls = %d, want 1 (the key must not depend on the user)", c.count())
		}
		keys := mr.Keys()
		var cacheKeys []string
		for _, k := range keys {
			if strings.HasPrefix(k, intentCachePrefix) {
				cacheKeys = append(cacheKeys, k)
			}
		}
		if len(cacheKeys) != 1 {
			t.Fatalf("cache keys = %v, want exactly one", cacheKeys)
		}
		val, err := mr.Get(cacheKeys[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{text, fromUser["userId"], "U2"} {
			if strings.Contains(cacheKeys[0], secret) || strings.Contains(val, secret) {
				t.Errorf("cache entry leaks %q: key=%s value=%s", secret, cacheKeys[0], val)
			}
		}
		if ttl := mr.TTL(cacheKeys[0]); ttl != 24*time.Hour {
			t.Errorf("TTL = %v, want 24h", ttl)
		}
	})

	t.Run("update_profile is never cached", func(t *testing.T) {
		f, c, mr := aiT2CacheFixture(t, &intent.Decision{Intent: intent.UpdateProfile, Confidence: intent.ConfidenceHigh, Args: map[string]string{"weight_kg": "65"}})
		f.send(t, "體重 65 公斤是我現在的數字")
		f.send(t, "體重 65 公斤是我現在的數字")
		if c.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 (update_profile carries body numbers and must not be cached)", c.count())
		}
		for _, k := range mr.Keys() {
			if strings.HasPrefix(k, intentCachePrefix) {
				t.Errorf("an update_profile result was cached under %s", k)
			}
		}
	})

	t.Run("failures are not cached", func(t *testing.T) {
		f, c, mr := aiT2CacheFixture(t, &intent.Decision{})
		c.err = intent.ErrUnavailable
		f.send(t, text)
		c.mu.Lock()
		c.err, c.res = nil, *chitchat
		c.mu.Unlock()
		f.send(t, text)
		if c.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 (a failed classification must not be cached)", c.count())
		}
		if n := len(mr.Keys()); n == 0 {
			t.Error("the successful second classification should have been cached")
		}
	})

	// [F1209-11] 舊 v1 鍵（舊 prompt 的結果）不讀：預先寫入 v1 鍵的合法值，同句仍要叫分類器.
	t.Run("old_v1_key_not_read", func(t *testing.T) {
		f, c, mr := aiT2CacheFixture(t, chitchat)
		oldKey := "intentcls:v1:" + strings.TrimPrefix(intentCacheKey(text), intentCachePrefix)
		if err := mr.Set(oldKey, `{"intent":"chitchat","confidence":"high","alt":"","also_ask":false,"args":{}}`); err != nil {
			t.Fatal(err)
		}
		f.send(t, text)
		if c.count() != 1 {
			t.Errorf("classifier calls = %d, want 1 (a v1 key written by the old prompt must not be read)", c.count())
		}
	})

	t.Run("a corrupt cached value is a miss", func(t *testing.T) {
		f, c, mr := aiT2CacheFixture(t, chitchat)
		f.send(t, text)
		for _, k := range mr.Keys() {
			if strings.HasPrefix(k, intentCachePrefix) {
				if err := mr.Set(k, `{"intent":"delete_all","confidence":"high","alt":"","also_ask":false,"args":{}}`); err != nil {
					t.Fatal(err)
				}
			}
		}
		f.send(t, text)
		if c.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 (an unvalidated cached value must not be trusted)", c.count())
		}
	})

	t.Run("no redis means no cache", func(t *testing.T) {
		f, c := aiT2Fixture(t, chitchat) // 沒有接 Redis（limiter 為 nil）
		f.send(t, text)
		f.send(t, text)
		if c.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 without Redis", c.count())
		}
	})

	t.Run("redis down means classify as usual", func(t *testing.T) {
		f, c, mr := aiT2CacheFixture(t, chitchat)
		_ = f.h.limiter.Close()
		f.h.limiter = redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1, DialTimeout: 50 * time.Millisecond})
		t.Cleanup(func() { _ = f.h.limiter.Close() })
		mr.Close()
		f.send(t, text)
		f.send(t, text)
		if c.count() != 2 {
			t.Errorf("classifier calls = %d, want 2 when Redis is down", c.count())
		}
		if f.qa.count() != 2 {
			t.Errorf("assistant calls = %d, want 2: Redis down must not break replies", f.qa.count())
		}
	})
}

// [F1223-25] 前綴升 v4：舊快取的 ask_question 不得蓋掉新意圖 quake_query.
func TestIntentCachePrefixIsV4(t *testing.T) {
	if intentCachePrefix != "intentcls:v4:" {
		t.Errorf("intentCachePrefix = %q, want intentcls:v4:", intentCachePrefix)
	}
}

// [F1223-25] 預先放 v3 鍵的合法決策：同句仍要叫分類 AI.
func TestIntentCacheIgnoresV3(t *testing.T) {
	const text = "剛剛是不是地震"
	f, c, mr := aiT2CacheFixture(t, aiT2Decision(intent.AskQuestion, intent.ConfidenceHigh))
	oldKey := "intentcls:v3:" + strings.TrimPrefix(intentCacheKey(text), intentCachePrefix)
	if err := mr.Set(oldKey, `{"intent":"ask_question","confidence":"high","alt":"","also_ask":false,"args":{}}`); err != nil {
		t.Fatal(err)
	}
	f.send(t, text)
	if c.count() != 1 {
		t.Errorf("classifier calls = %d, want 1 (a v3 key must not be read)", c.count())
	}
}

// [F1223-25] 帶時間範圍的 quake_query 不入快取（「剛剛」不得回到舊窗口）；沒有 args 的可以快取.
func TestQuakeRangeNotCached(t *testing.T) {
	tests := []struct {
		name string
		args map[string]string
		want bool
	}{
		{"with range", map[string]string{"from": "2026-12-23 09:03", "to": "2026-12-23 10:03"}, false},
		{"no args", map[string]string{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := intent.Decision{Intent: intent.QuakeQuery, Confidence: intent.ConfidenceHigh, Args: tt.args}
			if got := cachableIntent(&res); got != tt.want {
				t.Errorf("cachableIntent = %v, want %v", got, tt.want)
			}
		})
	}
}

// [F1221-15] 帶日期範圍（args 有數字）的分類結果不入快取：同一句第二次仍問分類 AI.
func TestIntentCacheSkipsDateRange(t *testing.T) {
	res := &intent.Decision{
		Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh,
		Args: map[string]string{"place": "內湖", "from": "2026-12-22", "to": "2026-12-22"},
	}
	f, c, mr := aiT2CacheFixture(t, res)
	f.send(t, "內湖今天天氣")
	f.send(t, "內湖今天天氣")
	if c.count() != 2 {
		t.Errorf("classifier calls = %d, want 2 (a decision with a date range must not be cached)", c.count())
	}
	for _, k := range mr.Keys() {
		if strings.HasPrefix(k, intentCachePrefix) {
			t.Errorf("a date-range decision was cached under %s", k)
		}
	}
}
