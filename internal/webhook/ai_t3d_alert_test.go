package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/alertsub"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// aiT3dAlertFixture 分類器固定回 d；已訂閱天氣特報（台北市）與地震海嘯的 U1 由呼叫端決定.
func aiT3dAlertFixture(t *testing.T, d *intent.Decision) (*intentFixture, *aiT3dClassifier) {
	t.Helper()
	f := newIntentFixture(t, "")
	c := &aiT3dClassifier{d: *d}
	f.h.WithIntent(c)
	return f, c
}

// aiT3dAlertSay 經 handleTextMessage 全管線送一句；送出前先確認它不是固定指令.
func aiT3dAlertSay(t *testing.T, f *intentFixture, text string) string {
	t.Helper()
	if isFixedCommand(text) {
		t.Fatalf("%q is a fixed command and never reaches the classifier", text)
	}
	f.h.handleTextMessage(context.Background(), "U1", text, "tok")
	return f.api.lastReply(t)
}

// [F1204-17] 開關訂閱 4 個意圖與 list_subscriptions：關閉只出確認卡、開啟走既有流程、列表只讀、讀取失敗轉問答、低信心不動作.
func TestSubscriptionIntentRoutes(t *testing.T) {
	high := func(name string) *intent.Decision { return aiT3dDecisionRef(name, intent.ConfidenceHigh, nil) }

	t.Run("quake_off_confirm", func(t *testing.T) {
		f, _ := aiT3dAlertFixture(t, high(intent.QuakeOff))
		f.subs.put("U1", alertsub.TypeEarthquakeTsunami)
		aiT3dAlertSay(t, f, "幫我關掉地震通知")
		if got := quickReplyTexts(t, f.api); !slices.Equal(got, []string{keywordQuakeOff}) {
			t.Errorf("quick replies = %v, want [%s]", got, keywordQuakeOff)
		}
		if len(f.subs.writes) != 0 || !f.subs.has("U1") {
			t.Errorf("close must only ask for confirmation: writes=%v", f.subs.writes)
		}
		if len(f.qa.asked) != 0 {
			t.Errorf("assistant calls = %d, want 0", len(f.qa.asked))
		}
	})

	t.Run("weather_warning_off_confirm", func(t *testing.T) {
		f, _ := aiT3dAlertFixture(t, high(intent.WeatherWarningOff))
		f.subs.put("U1", alertsub.TypeWeatherWarning, "台北市")
		aiT3dAlertSay(t, f, "幫我關掉天氣特報")
		if got := quickReplyTexts(t, f.api); !slices.Equal(got, []string{keywordWeatherWarningOff}) {
			t.Errorf("quick replies = %v, want [%s]", got, keywordWeatherWarningOff)
		}
		if len(f.subs.writes) != 0 {
			t.Errorf("close must not write before the tap: %v", f.subs.writes)
		}
	})

	t.Run("quake_on_existing_flow", func(t *testing.T) {
		f, _ := aiT3dAlertFixture(t, high(intent.QuakeOn))
		got := aiT3dAlertSay(t, f, "幫我開地震通知")
		ref := newIntentFixture(t, "")
		ref.h.handleEarthquakeTsunamiSubscribe(context.Background(), "U1", "tok")
		if want := ref.api.lastReply(t); got != want {
			t.Errorf("reply = %s, want the existing flow's %s", got, want)
		}
		if !slices.Equal(f.subs.writes, []string{"EnableQuakeTsunami:U1"}) {
			t.Errorf("writes = %v, want [EnableQuakeTsunami:U1]", f.subs.writes)
		}
	})

	t.Run("weather_warning_on_existing_flow", func(t *testing.T) {
		f, _ := aiT3dAlertFixture(t, high(intent.WeatherWarningOn))
		got := aiT3dAlertSay(t, f, "我想收到天氣特報")
		ref := newIntentFixture(t, "")
		ref.h.handleWeatherWarningSubscribe(context.Background(), "U1", "tok")
		if want := ref.api.lastReply(t); got != want {
			t.Errorf("reply = %s, want the existing flow's %s", got, want)
		}
		if st, _ := f.conv.Get(context.Background(), "U1"); st == nil || st.Type != conversation.TypeWeatherRegionSelect {
			t.Errorf("state = %+v, want TypeWeatherRegionSelect", st)
		}
		if len(f.subs.writes) != 0 {
			t.Errorf("nothing is saved before 完成: %v", f.subs.writes)
		}
	})

	t.Run("list", func(t *testing.T) {
		f, _ := aiT3dAlertFixture(t, high(intent.ListSubscriptions))
		f.subs.put("U1", alertsub.TypeWeatherWarning, "台北市")
		f.subs.put("U999", alertsub.TypeEarthquakeTsunami)
		aiT3dAlertSay(t, f, "我開了哪些通知")
		if len(f.subs.writes) != 0 {
			t.Errorf("listing must not write: %v", f.subs.writes)
		}
		for _, u := range f.subs.users {
			if u != "U1" {
				t.Errorf("subscription service saw user %q, want only U1", u)
			}
		}
		if len(f.qa.asked) != 0 {
			t.Errorf("assistant calls = %d, want 0", len(f.qa.asked))
		}
		allowed := []string{keywordWeatherWarningOn, keywordWeatherWarningOff, keywordQuakeOn, keywordQuakeOff}
		for _, q := range quickReplyTexts(t, f.api) {
			if !slices.Contains(allowed, q) {
				t.Errorf("quick reply %q is not a fixed subscription command", q)
			}
		}
	})

	t.Run("list_read_error", func(t *testing.T) {
		f, _ := aiT3dAlertFixture(t, high(intent.ListSubscriptions))
		f.subs.listErr = errors.New("mongo down")
		reply := aiT3dAlertSay(t, f, "我開了哪些通知")
		if len(f.qa.asked) != 1 {
			t.Errorf("assistant calls = %d, want 1", len(f.qa.asked))
		}
		mustContain(t, reply, assistantAnswer)
		if strings.Contains(reply, "未開啟") {
			t.Errorf("a read failure must not be reported as off: %s", reply)
		}
	})

	t.Run("quake_on_low", func(t *testing.T) {
		low := aiT3dDecision(intent.QuakeOn, intent.ConfidenceLow, nil)
		f, _ := aiT3dAlertFixture(t, &low)
		aiT3dAlertSay(t, f, "地震通知是什麼")
		if len(f.subs.writes) != 0 {
			t.Errorf("low confidence must not write (pipeline): %v", f.subs.writes)
		}
		g, _ := aiT3dAlertFixture(t, &low)
		m := &textMessage{userID: "U1", text: "地震通知是什麼", replyToken: "tok"}
		if got := intentRoutes[intent.QuakeOn].Handle(g.h, context.Background(), m, &low); got != routeDeclined {
			t.Errorf("route = %v, want routeDeclined", got)
		}
		if len(g.subs.writes) != 0 {
			t.Errorf("low confidence must not write (route): %v", g.subs.writes)
		}
	})

	// 路由層對 6 個意圖各以低信心直呼：全部 Declined，沒有回覆、沒有寫入、沒有狀態、沒有外送.
	t.Run("low_route_all", func(t *testing.T) {
		names := []string{
			intent.WeatherQuery, intent.ListSubscriptions, intent.WeatherWarningOn,
			intent.WeatherWarningOff, intent.QuakeOn, intent.QuakeOff,
		}
		for _, name := range names {
			t.Run(name, func(t *testing.T) {
				f, geo, _ := aiT3dWeatherFixture(t, high(name), yuchi)
				f.subs.put("U1", alertsub.TypeWeatherWarning, "台北市")
				f.subs.put("U1", alertsub.TypeEarthquakeTsunami)
				args := map[string]string{}
				if name == intent.WeatherQuery {
					args["place"] = "日月潭"
				}
				d := aiT3dDecision(name, intent.ConfidenceLow, args)
				m := &textMessage{userID: "U1", text: "日月潭天氣", replyToken: "tok"}
				if got := intentRoutes[name].Handle(f.h, context.Background(), m, &d); got != routeDeclined {
					t.Errorf("route = %v, want routeDeclined", got)
				}
				if len(f.api.replies) != 0 {
					t.Errorf("replies = %d, want 0", len(f.api.replies))
				}
				if len(f.subs.writes) != 0 {
					t.Errorf("writes = %v, want none", f.subs.writes)
				}
				if st, _ := f.conv.Get(context.Background(), "U1"); st != nil {
					t.Errorf("conversation state = %+v, want none", st)
				}
				if len(geo.calls) != 0 {
					t.Errorf("geocoder calls = %v, want none", geo.calls)
				}
			})
		}
	})
}
