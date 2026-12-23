package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/quakereport"
	"context"
	"strings"
	"testing"
)

func quakeListedReader(t *testing.T) *quakeFakeReader {
	t.Helper()
	return &quakeFakeReader{
		reports: []quakereport.Report{quakeRec(t, quakereport.KindLocal, "2026-12-23 10:01", quakeTestHualien)},
		fetched: quakeFetched(t),
	}
}

// [F1223-20] 非 high 或沒有資料來源 → Declined 且不回覆；其餘回一則資料，不看查紀錄白名單.
func TestQuakeRoute(t *testing.T) {
	tests := []struct {
		name       string
		confidence string
		wired      bool
		want       routeOutcome
		replies    int
	}{
		{"high with reader", intent.ConfidenceHigh, true, routeHandled, 1},
		{"low", intent.ConfidenceLow, true, routeDeclined, 0},
		{"empty confidence", "", true, routeDeclined, 0},
		{"reader nil", intent.ConfidenceHigh, false, routeDeclined, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := quakeFixture(t, quakeListedReader(t), "2026-12-23 10:03")
			if !tt.wired {
				f.h.WithQuakeReports(nil)
			}
			m := &textMessage{userID: "U-not-allowlisted", text: quakeTestText, replyToken: "tok"}
			d := &intent.Decision{Intent: intent.QuakeQuery, Confidence: tt.confidence, Args: map[string]string{}}
			if got := f.h.routeQuakeQuery(context.Background(), m, d); got != tt.want {
				t.Errorf("outcome = %v, want %v", got, tt.want)
			}
			if len(f.api.replies) != tt.replies {
				t.Errorf("replies = %d, want %d", len(f.api.replies), tt.replies)
			}
		})
	}

	from, to := quakeAt(t, "2026-12-23 09:03"), quakeAt(t, "2026-12-23 10:04")

	t.Run("from and to reach the queries", func(t *testing.T) {
		r := quakeListedReader(t)
		got := quakeAsk(t, quakeFixture(t, r, "2026-12-23 10:03"), quakeHour())
		if !strings.Contains(got, "查詢範圍：12/23 09:03～12/23 10:03\n") {
			t.Errorf("range line must end at the asked minute:\n%s", got)
		}
		seen := map[string]quakereport.Query{}
		for _, q := range r.queries {
			seen[quakeQueryName(&q)] = q
		}
		for _, kind := range []string{"earthquake", "local"} {
			q := seen[kind]
			if !q.From.Equal(from) || !q.To.Equal(to) || q.Limit != 5 {
				t.Errorf("%s query = %+v, want from %v to %v limit 5", kind, q, from, to)
			}
		}
		if q, ok := seen["tsunami"]; !ok || !q.From.IsZero() || !q.To.IsZero() || q.Limit != 10 {
			t.Errorf("tsunami query = %+v (seen %v), want no time range and limit 10", q, ok)
		}
	})

	t.Run("empty range looks up the latest without a range", func(t *testing.T) {
		r := &quakeFakeReader{fetched: quakeFetched(t)}
		quakeAsk(t, quakeFixture(t, r, "2026-12-23 10:03"), quakeHour())
		for _, q := range r.queries {
			if quakeQueryName(&q) == "latest" {
				if !q.From.IsZero() || !q.To.IsZero() {
					t.Errorf("latest query = %+v, want no time range", q)
				}
				return
			}
		}
		t.Errorf("no query with limit 1 in %+v", r.queries)
	})
}

// [F1223-21] 非 high 的地震查詢直接回資料，不出反問卡.
func TestQuakeLowConfidenceRepliesData(t *testing.T) {
	const rangeLine = "查詢範圍："
	tests := []struct {
		name      string
		decision  *intent.Decision
		args      map[string]string
		wired     bool
		data      bool
		ranged    bool
		card      bool
		qaAnswers int
	}{
		{name: "quake_query low", decision: aiT3eLow(intent.QuakeQuery, ""), wired: true, data: true},
		{name: "quake_query low with range", decision: aiT3eLow(intent.QuakeQuery, ""), args: quakeHour(), wired: true, data: true, ranged: true},
		{name: "ask_question low", decision: aiT3eLow(intent.AskQuestion, intent.QuakeQuery), args: quakeHour(), wired: true, data: true},
		{name: "quake_on low keeps the card", decision: aiT3eLow(intent.QuakeOn, intent.QuakeQuery), wired: true, card: true},
		{name: "quake_query low with a write alt", decision: aiT3eLow(intent.QuakeQuery, intent.LogMeal), wired: true, data: true},
		{name: "reader nil", decision: aiT3eLow(intent.QuakeQuery, ""), qaAnswers: 1},
		{name: "reader nil on alt", decision: aiT3eLow(intent.AskQuestion, intent.QuakeQuery), qaAnswers: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAiT3eFix(t, tt.decision)
			f.now = quakeAt(t, "2026-12-23 10:03")
			r := quakeListedReader(t)
			if tt.wired {
				f.h.WithQuakeReports(r)
			}
			d := *tt.decision
			if tt.args != nil {
				d.Args = tt.args
			}
			m := &textMessage{userID: "U1", text: quakeTestText, replyToken: "tok"}
			if !f.h.intentClarifyGate(context.Background(), m, &d) {
				t.Fatal("gate must handle a low confidence decision")
			}
			got := quakeSent(t, f.api)
			if strings.HasPrefix(got, quakeTitle) != tt.data {
				t.Errorf("data reply = %v, want %v:\n%s", !tt.data, tt.data, got)
			}
			if strings.Contains(got, rangeLine) != tt.ranged {
				t.Errorf("range line present = %v, want %v (不帶時間範圍):\n%s", !tt.ranged, tt.ranged, got)
			}
			if tt.ranged && (len(r.queries) == 0 || !r.queries[0].From.Equal(quakeAt(t, "2026-12-23 09:03"))) {
				t.Errorf("earthquake query = %+v, want From = asked from", r.queries)
			}
			st := aiT3eState(t, f.h)
			if card := st != nil && st.Type == conversation.TypeIntentClarify; card != tt.card {
				t.Errorf("clarify card = %v, want %v", card, tt.card)
			}
			if len(f.qa.asked) != tt.qaAnswers {
				t.Errorf("assistant calls = %d, want %d", len(f.qa.asked), tt.qaAnswers)
			}
		})
	}
}
