package webhook

import (
	"chatbot-go/internal/geocoding"
	"chatbot-go/internal/intent"
	"context"
	"slices"
	"strings"
	"testing"
)

// aiT3dClassifier 依原文回固定 Decision 的假分類器（不經 Parse）.
type aiT3dClassifier struct {
	d     intent.Decision
	calls int
}

func (c *aiT3dClassifier) Classify(_ context.Context, _ string, _ intent.Hints) (intent.Decision, error) {
	c.calls++
	return c.d, nil
}

// aiT3dDecision 組一筆 Decision（Args 永遠非 nil，與 intent.Parse 一致）.
func aiT3dDecision(name, confidence string, args map[string]string) intent.Decision {
	if args == nil {
		args = map[string]string{}
	}
	return intent.Decision{Intent: name, Confidence: confidence, Args: args}
}

// aiT3dWeatherSay 經 handleTextMessage 全管線送一句；送出前先確認它不是固定指令（固定指令不經 AI，測不到本單路由）.
func aiT3dWeatherSay(t *testing.T, f *intentFixture, text string) string {
	t.Helper()
	if isFixedCommand(text) {
		t.Fatalf("%q is a fixed command and never reaches the classifier", text)
	}
	f.h.handleTextMessage(context.Background(), "U1", text, "tok")
	return f.api.lastReply(t)
}

// aiT3dDecisionRef 同 aiT3dDecision，回指標給夾具用（Decision 96 bytes，傳值會觸發 hugeParam）.
func aiT3dDecisionRef(name, confidence string, args map[string]string) *intent.Decision {
	d := aiT3dDecision(name, confidence, args)
	return &d
}

// aiT3dWeatherFixture 地名服務對任何地名回 results；分類器固定回 d.
func aiT3dWeatherFixture(t *testing.T, d *intent.Decision, results []geocoding.GeocodeResult) (*intentFixture, *recordingGeocoder, *aiT3dClassifier) {
	t.Helper()
	f, geo := newGeoFixture(t, "", results)
	c := &aiT3dClassifier{d: *d}
	f.h.WithIntent(c)
	return f, geo, c
}

// [F1204-16] weather_query：地名服務只收 d.Args["place"]（且是原文子字串、2~50 字）；不合 → 問答、地名服務 0 次.
func TestWeatherQueryOnlyExtractedPlace(t *testing.T) {
	long := strings.Repeat("山", 51)
	cases := []struct {
		name, text, place string
		noPlaceKey        bool
		confidence        string
		results           []geocoding.GeocodeResult
		wantGeo           []string
		wantQA            int
		wantForecast      bool
	}{
		{name: "extracted_place", text: "日月潭天氣", place: "日月潭", results: yuchi, wantGeo: []string{"日月潭"}, wantForecast: true},
		{name: "bare_landmark_tianmu", text: "天母", place: "天母", results: yuchi, wantGeo: []string{"天母"}, wantForecast: true},
		{name: "bare_landmark_riyuetan", text: "日月潭", place: "日月潭", results: yuchi, wantGeo: []string{"日月潭"}, wantForecast: true},
		{name: "tai_normalized", text: "臺北天氣", place: "臺北", results: yuchi, wantGeo: []string{"台北"}, wantForecast: true},
		{name: "place_missing", text: "今天天氣如何", noPlaceKey: true, results: yuchi, wantQA: 1},
		{name: "place_not_in_text", text: "日月潭天氣", place: "阿里山", results: yuchi, wantQA: 1},
		{name: "place_too_short", text: "日月潭天氣", place: "潭", results: yuchi, wantQA: 1},
		{name: "place_too_long", text: long + "天氣", place: long, results: yuchi, wantQA: 1},
		{name: "not_found", text: "日月潭天氣", place: "日月潭", results: nil, wantGeo: []string{"日月潭"}, wantQA: 1},
		{name: "low_confidence", text: "日月潭天氣", place: "日月潭", confidence: intent.ConfidenceLow, results: yuchi, wantQA: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]string{}
			if !tc.noPlaceKey {
				args["place"] = tc.place
			}
			conf := tc.confidence
			if conf == "" {
				conf = intent.ConfidenceHigh
			}
			f, geo, c := aiT3dWeatherFixture(t, aiT3dDecisionRef(intent.WeatherQuery, conf, args), tc.results)
			reply := aiT3dWeatherSay(t, f, tc.text)
			if c.calls != 1 {
				t.Errorf("classifier calls = %d, want 1", c.calls)
			}
			if !slices.Equal(geo.calls, tc.wantGeo) {
				t.Errorf("geocoder calls = %v, want %v", geo.calls, tc.wantGeo)
			}
			if got := len(f.qa.asked); got != tc.wantQA {
				t.Errorf("assistant calls = %d, want %d", got, tc.wantQA)
			}
			if tc.wantForecast {
				mustContain(t, reply, "降雨機率")
			}
			if tc.wantQA == 1 {
				mustContain(t, reply, assistantAnswer)
				if strings.Contains(reply, "找不到") {
					t.Errorf("a failed place must go to the assistant, not say not-found: %s", reply)
				}
				if len(f.api.replies) != 1 {
					t.Errorf("replies = %d, want 1", len(f.api.replies))
				}
			}
		})
	}

	// 真 Parse：AI 回的地名不是原文子字串 → 整筆作廢，地名服務收不到它.
	t.Run("parse_rejects_fabricated", func(t *testing.T) {
		f, geo := newGeoFixture(t, answerJSON("weather_query", "阿里山", "high"), yuchi)
		aiT3dWeatherSay(t, f, "日月潭天氣")
		if slices.Contains(geo.calls, "阿里山") {
			t.Errorf("a fabricated place reached the geocoder: %v", geo.calls)
		}
	})

	// 路由層直呼：合法 place → routeHandled、不合 → routeDeclined.
	t.Run("route_level", func(t *testing.T) {
		route := intentRoutes[intent.WeatherQuery].Handle
		for _, tc := range cases {
			if tc.confidence != "" {
				continue
			}
			args := map[string]string{}
			if !tc.noPlaceKey {
				args["place"] = tc.place
			}
			f, geo, _ := aiT3dWeatherFixture(t, aiT3dDecisionRef(intent.WeatherQuery, intent.ConfidenceHigh, args), tc.results)
			d := aiT3dDecision(intent.WeatherQuery, intent.ConfidenceHigh, args)
			m := &textMessage{userID: "U1", text: strings.ReplaceAll(tc.text, "臺", "台"), replyToken: "tok"}
			got := route(f.h, context.Background(), m, &d)
			want := routeDeclined
			if tc.wantForecast {
				want = routeHandled
			}
			if tc.name == "not_found" {
				want = routeDeclined
			}
			if got != want {
				t.Errorf("%s: route = %v, want %v", tc.name, got, want)
			}
			if !slices.Equal(geo.calls, tc.wantGeo) {
				t.Errorf("%s: geocoder calls = %v, want %v", tc.name, geo.calls, tc.wantGeo)
			}
		}
	})
}
