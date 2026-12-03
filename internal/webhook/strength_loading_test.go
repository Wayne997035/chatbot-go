package webhook

import (
	"chatbot-go/internal/assistant"
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/fitness"
	"chatbot-go/internal/line"
	"chatbot-go/internal/nutrition"
	"chatbot-go/internal/storage/storagetest"
	"chatbot-go/internal/weather"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// [F1203-23] 動畫秒數 = 逾時向上取 5 的倍數，夾在 5–60.
func TestLoadingSecondsFor(t *testing.T) {
	tests := []struct {
		in   time.Duration
		want int
	}{
		{18 * time.Second, 20},
		{5 * time.Second, 5},
		{21 * time.Second, 25},
		{40 * time.Second, 40},
		{1 * time.Second, 5},
		{90 * time.Second, 60},
		{20 * time.Second, 20},
		{0, 5},
		{18*time.Second + time.Millisecond, 20},
	}
	for _, tc := range tests {
		if got := loadingSecondsFor(tc.in); got != tc.want {
			t.Errorf("loadingSecondsFor(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// loadingSecondsRecorder 記下 /loading 收到的 loadingSeconds.
type loadingSecondsRecorder struct {
	mu      sync.Mutex
	seconds []int
	client  *line.Client
}

func newLoadingSecondsRecorder(t *testing.T) *loadingSecondsRecorder {
	t.Helper()
	rec := &loadingSecondsRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loading" {
			return
		}
		data, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		var payload struct {
			LoadingSeconds int `json:"loadingSeconds"`
		}
		_ = json.Unmarshal(data, &payload)
		rec.mu.Lock()
		rec.seconds = append(rec.seconds, payload.LoadingSeconds)
		rec.mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	rec.client = line.NewClient(&line.Config{Token: "t", ReplyURL: srv.URL + "/reply", LoadingURL: srv.URL + "/loading"}, nil)
	return rec
}

func (r *loadingSecondsRecorder) got() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.seconds...)
}

func sendStrengthSample(t *testing.T, parser *fitness.StrengthParser) []int {
	t.Helper()
	rec := newLoadingSecondsRecorder(t)
	qa := &qaCompleter{answer: assistantAnswer}
	h := NewWebhookHandler(rec.client, newFakeUserRepo(), weather.NewLookup(&emptyWeatherRepo{}, nil, 60), nil, conversation.NewMemoryManager()).
		WithNutrition(nil, &storagetest.Meals{}, nil).
		WithFitness(&storagetest.Workouts{}, storagetest.NewProfiles()).
		WithAssistant(assistant.New(&assistant.Config{Completer: qa}), nil).
		WithStrength(parser)
	h.clock = func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, nutrition.Taipei) }
	h.processEvents(context.Background(), webhookBody(t, textEvent(fromUser, strengthSample)))
	return rec.got()
}

// [F1203-23] 預設逾時 18 秒 → 動畫 20 秒；WithTimeout(25s) → 25 秒（動畫跟著逾時走）.
func TestStrengthLoadingSecondsFollowTimeout(t *testing.T) {
	tests := []struct {
		name   string
		parser *fitness.StrengthParser
		want   int
	}{
		{"default", fitness.NewStrengthParser(&fakeStrengthCompleter{answers: []string{strengthSampleAnswer}}), 20},
		{"25s", fitness.NewStrengthParser(&fakeStrengthCompleter{answers: []string{strengthSampleAnswer}}).WithTimeout(25 * time.Second), 25},
		{"5s", fitness.NewStrengthParser(&fakeStrengthCompleter{answers: []string{strengthSampleAnswer}}).WithTimeout(5 * time.Second), 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := sendStrengthSample(t, tc.parser)
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("loadingSeconds = %v, want exactly [%d]", got, tc.want)
			}
		})
	}
}
