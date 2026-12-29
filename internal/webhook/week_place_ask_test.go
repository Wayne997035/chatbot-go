package webhook

import (
	"bytes"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/models"
	"chatbot-go/internal/storage/database/alertsub"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// 期望值一律寫字面值（不引用正式碼的常數），改了使用者看到的字測試要紅.
const (
	wpPromptText = "想看哪裡的天氣？點下面的選項，或直接打地名（鄉鎮區或縣市）、傳送位置都可以。"
	wpQuestion   = "這週天氣預報分析"
	wpAnalysis   = "一週分析回覆"
	wpStateType  = conversation.StateType("weather_place")
)

// mustAskWeekPlace [F1232-01] 回覆是反問、沒有走問答、反問句不帶上次地點.
func mustAskWeekPlace(t *testing.T, f *intentFixture, reply string, qaBefore int) {
	t.Helper()
	text := replyTextOf(t, reply)
	if !strings.HasPrefix(text, "想看哪裡的天氣？") || strings.Contains(text, "內湖") {
		t.Errorf("want the where-do-you-want question, got: %s", text)
	}
	if len(f.qa.asked) != qaBefore {
		t.Errorf("assistant asked %d more times, want 0", len(f.qa.asked)-qaBefore)
	}
}

// wpFixture 分類器固定回「帶日期範圍、沒有地名」的天氣問題；一週分析是假接縫.
func wpFixture(t *testing.T) (*intentFixture, *weekSeam, *aiT2Classifier) {
	t.Helper()
	seam := installWeekSeam(t, wpAnalysis)
	f, c := weekFixture(t, weekDecision(""))
	f.h = f.h.WithSubscription(f.subs)
	return f, seam, c
}

func wpState(t *testing.T, f *intentFixture) *conversation.State {
	t.Helper()
	st, err := f.h.convManager.Get(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// wpAskIt 走到「等地點」.
func wpAskIt(t *testing.T, f *intentFixture) {
	t.Helper()
	f.say(t, wpQuestion)
	if st := wpState(t, f); st == nil || st.Type != wpStateType {
		t.Fatalf("state = %+v, want waiting for a place; reply=%s", st, f.api.lastReply(t))
	}
}

// wpEvent 非文字訊息走 handleMessage（清狀態的規則在那裡）.
func wpEvent(f *intentFixture, t *testing.T, msg *models.Message) string {
	t.Helper()
	f.h.handleMessage(context.Background(), &models.Event{
		Type: "message", ReplyToken: "tok", Source: models.Source{Type: "user", UserID: "U1"}, Message: *msg,
	})
	return f.api.lastReply(t)
}

func wpLocation(address string) *models.Message {
	return &models.Message{Type: "location", Address: address}
}

func TestWeekPlaceAsk(t *testing.T) {
	t.Run("no place asks instead of the assistant", func(t *testing.T) {
		f, seam, _ := wpFixture(t)
		reply := f.say(t, wpQuestion)
		mustAskWeekPlace(t, f, reply, 0)
		if got := replyTextOf(t, reply); got != wpPromptText || seam.builds() != 0 {
			t.Errorf("builds=%d reply=%q", seam.builds(), got)
		}
		st := wpState(t, f)
		if st == nil || st.Type != wpStateType {
			t.Fatalf("state = %+v", st)
		}
	})
	t.Run("several last places asks", func(t *testing.T) {
		f, seam, _ := wpFixture(t)
		f.say(t, "中正區")
		mustAskWeekPlace(t, f, f.say(t, "那明天呢"), 0)
		if seam.builds() != 0 {
			t.Errorf("builds=%d, want 0", seam.builds())
		}
	})
	t.Run("unknown place from the classifier goes to the assistant", func(t *testing.T) {
		f, seam, c := wpFixture(t)
		c.setRes(weekDecision("火星"))
		reply := f.say(t, "火星這週天氣")
		if !strings.Contains(reply, assistantAnswer) || strings.Contains(reply, "想看哪裡") || seam.builds() != 0 || wpState(t, f) != nil {
			t.Errorf("builds=%d reply=%s", seam.builds(), reply)
		}
	})
	t.Run("right after weather uses the last place without asking", func(t *testing.T) {
		f, seam, _ := wpFixture(t)
		f.say(t, "內湖")
		if reply := f.say(t, "那明天呢"); replyTextOf(t, reply) != wpAnalysis || seam.builds() != 1 || wpState(t, f) != nil {
			t.Errorf("builds=%d reply=%s", seam.builds(), reply)
		}
	})
	t.Run("no state store asks for the place in the same sentence", func(t *testing.T) {
		f, _, _ := wpFixture(t)
		f.h.convManager = nil
		long := strings.Repeat("長", 50)
		reply := f.say(t, long)
		want := "想看哪裡的天氣？請連地名一起傳，例如「板橋區 " + strings.Repeat("長", 40) + "」。"
		if got := replyTextOf(t, reply); got != want || len(f.quickReplyLabels(t)) != 0 {
			t.Errorf("reply = %q, want %q without buttons", got, want)
		}
	})
	t.Run("data erased after the message was sent", func(t *testing.T) {
		f, _, _ := wpFixture(t)
		markErased(t, f.h.erased, context.Background(), "U1")
		f.h.handleTextMessage(sentMinuteAgo(), "U1", wpQuestion, "tok")
		if got := replyTextOf(t, f.api.lastReply(t)); got != erasedMessage || wpState(t, f) != nil {
			t.Errorf("reply = %q state = %+v", got, wpState(t, f))
		}
	})
	t.Run("logs carry no question, place or user", weekPlaceLogsAreClean)
}

func weekPlaceLogsAreClean(t *testing.T) {
	f, _, _ := wpFixture(t)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	wpAskIt(t, f)
	f.say(t, "內湖")
	var lines []string
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "week place") {
			lines = append(lines, l)
		}
	}
	joined := strings.Join(lines, "\n")
	if len(lines) != 2 {
		t.Fatalf("week place log lines = %d, want ask and reply:\n%s", len(lines), joined)
	}
	for _, banned := range []string{"內湖", wpQuestion, "U1"} {
		if strings.Contains(joined, banned) {
			t.Errorf("log carries %q:\n%s", banned, joined)
		}
	}
}

// [F1232-02] 上次地點、訂閱地區（最多 3 個、不重複）、傳送位置、取消.
func TestWeekPlaceAskOptions(t *testing.T) {
	const location, cancel = "傳送位置=", "取消=取消"
	same := func(places ...string) []string {
		out := make([]string, 0, len(places)+2)
		for _, p := range places {
			out = append(out, p+"="+p)
		}
		return append(out, location, cancel)
	}
	lastNeihu := func(f *intentFixture) {
		f.h.locations.Remember(context.Background(), "U1", "台北市", "內湖區")
	}
	warning := func(f *intentFixture) {
		f.subs.put("U1", alertsub.TypeWeatherWarning, "高雄市", "台北市內湖區", "臺中市", "台中市", "新北市板橋區", "花蓮縣")
	}
	tests := []struct {
		name  string
		setup func(f *intentFixture)
		want  []string
	}{
		{"nothing known", func(*intentFixture) {}, same()},
		{
			"last place first, then three subscribed without repeats",
			func(f *intentFixture) { lastNeihu(f); warning(f) },
			same("台北市內湖區", "高雄市", "台中市", "新北市板橋區"),
		},
		{
			"county level last place has no 台灣 prefix",
			func(f *intentFixture) { f.h.locations.Remember(context.Background(), "U1", "台灣", "臺北市") },
			same("台北市"),
		},
		{
			"other subscription types and switched off regions are ignored",
			func(f *intentFixture) {
				warning(f)
				item := f.subs.items["U1"][alertsub.TypeWeatherWarning]
				item.Enabled = false
				f.subs.items["U1"][alertsub.TypeWeatherWarning] = item
				f.subs.put("U1", alertsub.TypeEarthquakeTsunami, "台南市")
			},
			same(),
		},
		{
			"subscription read failure keeps the other options",
			func(f *intentFixture) { lastNeihu(f); warning(f); f.subs.listErr = errors.New("boom") },
			same("台北市內湖區"),
		},
		{"no location memory", func(f *intentFixture) { lastNeihu(f); f.h.locations = nil }, same()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, seam, _ := wpFixture(t)
			tt.setup(f)
			mustAskWeekPlace(t, f, f.say(t, wpQuestion), 0)
			if got := f.quickReplyLabels(t); !slices.Equal(got, tt.want) {
				t.Errorf("buttons = %v, want %v", got, tt.want)
			}
			if seam.builds() != 0 {
				t.Errorf("the last place is only an option: builds=%d", seam.builds())
			}
		})
	}
}

// [F1232-03] 回地名或傳位置 → 原本的問題與日期範圍.
func TestWeekPlaceAnswer(t *testing.T) {
	const neihu = "台北市 內湖區"
	tests := []struct {
		name, text, address, label string
	}{
		{name: "district", text: "內湖", label: neihu},
		{name: "follow up wording", text: "那內湖呢", label: neihu},
		{name: "trailing 的", text: "內湖的", label: neihu},
		{name: "trailing 天氣", text: "內湖天氣", label: neihu},
		{name: "trailing 的天氣", text: "內湖的天氣", label: neihu},
		{name: "trailing 天氣 with a question mark", text: "內湖天氣？", label: neihu},
		{name: "trailing 天氣呢", text: "內湖天氣呢", label: neihu},
		{name: "trailing 天氣如何", text: "內湖天氣如何", label: neihu},
		{name: "trailing 的天氣怎麼樣", text: "內湖的天氣怎麼樣？", label: neihu},
		{name: "trailing 天氣預報", text: "那內湖天氣預報呢", label: neihu},
		{name: "trailing 天氣如何呢", text: "內湖天氣如何呢", label: neihu},
		{name: "trailing 天氣如何啊", text: "內湖天氣如何啊？", label: neihu},
		{name: "trailing 天氣如何呀", text: "內湖天氣如何呀？", label: neihu},
		{name: "trailing 天氣呀", text: "內湖天氣呀", label: neihu},
		{name: "trailing 天氣咧", text: "內湖天氣咧", label: neihu},
		{name: "trailing 天氣嗎", text: "內湖天氣嗎", label: neihu},
		{name: "trailing 天氣好嗎", text: "內湖天氣好嗎", label: neihu},
		{name: "button text", text: "台北市內湖區", label: neihu},
		{name: "county only", text: "台北", label: "臺北市"},
		{name: "location message", address: "110台北市內湖區成功路四段1號", label: neihu},
		{name: "location message with 臺", address: "臺北市士林區中正路1號", label: "台北市 士林區"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, seam, c := wpFixture(t)
			wpAskIt(t, f)
			var reply string
			if tt.address != "" {
				reply = wpEvent(f, t, wpLocation(tt.address))
			} else {
				reply = f.say(t, tt.text)
			}
			if got := replyTextOf(t, reply); got != wpAnalysis || seam.builds() != 1 {
				t.Fatalf("builds=%d reply=%s, want the week analysis", seam.builds(), reply)
			}
			req := seam.lastReq(t)
			if req.UserText != wpQuestion || req.From != "2026-12-22" || req.To != "2026-12-28" {
				t.Errorf("request text=%q range=%s~%s, want the original question and range", req.UserText, req.From, req.To)
			}
			if len(req.Places) != 1 || req.Places[0].Label != tt.label {
				t.Errorf("places = %+v, want %s", req.Places, tt.label)
			}
			if c.count() != 1 || len(f.qa.asked) != 0 || wpState(t, f) != nil {
				t.Errorf("classifier=%d qa=%d state=%+v, want 1 0 nil", c.count(), len(f.qa.asked), wpState(t, f))
			}
		})
	}
	t.Run("same name in two cities analyzes both", func(t *testing.T) {
		f, seam, _ := wpFixture(t)
		wpAskIt(t, f)
		f.say(t, "中正區")
		if req := seam.lastReq(t); len(req.Places) != 2 || req.UserText != wpQuestion {
			t.Errorf("request = %+v", req)
		}
	})
	t.Run("no forecast says so without asking again", weekPlaceWithoutForecast)
}

func weekPlaceWithoutForecast(t *testing.T) {
	for name, send := range map[string]func(f *intentFixture) string{
		"內湖": func(f *intentFixture) string { return f.say(t, "內湖") },
		"台北市內湖區": func(f *intentFixture) string {
			return wpEvent(f, t, wpLocation("台北市內湖區成功路四段1號"))
		},
	} {
		seam := installWeekSeam(t) // 沒有任何可回的內容
		f, _ := weekFixture(t, weekDecision(""))
		wpAskIt(t, f)
		reply := send(f)
		want := "找不到「" + name + "」的天氣資料，請改打所在鄉鎮區（如：大安區）或直接傳送位置"
		if got := replyTextOf(t, reply); got != want || seam.builds() != 1 {
			t.Errorf("builds=%d reply=%q, want %q", seam.builds(), got, want)
		}
		if len(f.qa.asked) != 0 || wpState(t, f) != nil {
			t.Errorf("%s: qa=%d state=%+v, want 0 nil", name, len(f.qa.asked), wpState(t, f))
		}
	}
}

// [F1232-04] 不是地名 → 狀態清掉、照常處理；「取消」→ 已取消.
func TestWeekPlaceAnswerOther(t *testing.T) {
	// thenPlaceGetsCard 之後打地名回今天的天氣卡，不再接到一週分析.
	thenPlaceGetsCard := func(t *testing.T, f *intentFixture, seam *weekSeam) {
		t.Helper()
		if st := wpState(t, f); st != nil {
			t.Errorf("state = %+v, want cleared", st)
		}
		mustContain(t, f.say(t, "內湖"), "內湖區", "降雨機率")
		if seam.builds() != 0 {
			t.Errorf("builds=%d, want 0", seam.builds())
		}
	}
	for _, text := range []string{"取消", "算了"} {
		t.Run(text, func(t *testing.T) {
			f, seam, c := wpFixture(t)
			wpAskIt(t, f)
			if got := replyTextOf(t, f.say(t, text)); got != "已取消" || c.count() != 1 {
				t.Errorf("classifier=%d reply=%q", c.count(), got)
			}
			thenPlaceGetsCard(t, f, seam)
		})
	}
	// 非官方地名與帶別的字的句子都當新訊息：交分類器.
	for _, text := range []string{"士林夜市好吃嗎", "內湖明天會下雨嗎", "內湖天氣好不好", "天母", "午餐吃了牛肉麵"} {
		t.Run(text, func(t *testing.T) {
			f, seam, c := wpFixture(t)
			wpAskIt(t, f)
			c.setRes(&intent.Decision{Intent: intent.Chitchat, Confidence: intent.ConfidenceHigh, Args: map[string]string{}})
			reply := f.say(t, text)
			if c.count() != 2 || !strings.Contains(reply, assistantAnswer) {
				t.Errorf("classifier=%d reply=%s, want the normal route", c.count(), reply)
			}
			thenPlaceGetsCard(t, f, seam)
		})
	}
	t.Run("another weather question is answered on its own", func(t *testing.T) {
		f, seam, c := wpFixture(t)
		wpAskIt(t, f)
		c.setRes(weekDecision("士林"))
		f.say(t, "士林下週會下雨嗎")
		if req := seam.lastReq(t); req.UserText != "士林下週會下雨嗎" || req.Places[0].Label != "台北市 士林區" || wpState(t, f) != nil {
			t.Errorf("request = %+v state = %+v", req, wpState(t, f))
		}
	})
	t.Run("sticker", func(t *testing.T) {
		f, seam, _ := wpFixture(t)
		wpAskIt(t, f)
		wpEvent(f, t, &models.Message{Type: "sticker", PackageID: "1", StickerID: "1"})
		thenPlaceGetsCard(t, f, seam)
	})
}
