package webhook

import (
	"chatbot-go/internal/intent"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// [F1207-01] 天氣地名帶身體數值（「體重70公斤」「65公斤」）不送第三方地名服務、不回天氣；正常地名（陽明山）照常送 1 次.
func TestWeatherPlaceWithBodyDataNotGeocoded(t *testing.T) {
	for _, tc := range []struct {
		name, text, place string
		wantCalls         int
	}{
		{"weight with unit", "體重70公斤天氣", "體重70公斤", 0},
		{"kilograms question", "65公斤嗎 天氣", "65公斤", 0},
		{"square kg glyph", "70㎏天氣", "70㎏", 0},
		{"control: normal place", "陽明山天氣", "陽明山", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			geo := bareGeo()
			f := newBareFixture(t, geo, answerJSON("weather_query", tc.place, "high"), true)
			reply := f.say(t, tc.text)
			if len(geo.calls) != tc.wantCalls {
				t.Errorf("geocoder calls = %v, want %d call(s)", geo.calls, tc.wantCalls)
			}
			if tc.wantCalls == 0 && strings.Contains(reply, "降雨機率") {
				t.Errorf("a place carrying body numbers must not produce a forecast: %s", reply)
			}
		})
	}
}

// [F1207-03] 分類快取鍵與命中重驗用同一份原文：大小寫不同的兩句不共用一格，所以不會輪流覆寫；
// 逐字相同的第 3 句命中第 1 句的那格 → 分類器共 2 次.
func TestClassifyCacheCaseVariants(t *testing.T) {
	setPlace := func(c *aiT2Classifier, place string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.res = intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": place}}
	}
	f, c, _ := aiT2CacheFixture(t, &intent.Decision{})
	setPlace(c, "Starbucks")
	f.send(t, "Starbucks 天氣")
	setPlace(c, "starbucks")
	f.send(t, "starbucks 天氣")
	setPlace(c, "Starbucks")
	f.send(t, "Starbucks 天氣")
	if want := []string{"Starbucks 天氣", "starbucks 天氣"}; !slices.Equal(c.texts, want) {
		t.Errorf("classifier saw %q, want %q: the third (identical to the first) must hit its own cache entry", c.texts, want)
	}
}

// [F1207-04] 快取值的形狀：頂層鍵恰為契約五欄、args 只有那個地名、不含整句原文與 userID.
func TestClassifyCacheValueShape(t *testing.T) {
	const text = "陽明山明天天氣如何"
	f, c, mr := aiT2CacheFixture(t, &intent.Decision{
		Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": "陽明山"},
	})
	f.send(t, text)
	if c.count() != 1 {
		t.Fatalf("classifier calls = %d, want 1", c.count())
	}
	var vals []string
	for _, k := range mr.Keys() {
		if strings.HasPrefix(k, intentCachePrefix) {
			v, err := mr.Get(k)
			if err != nil {
				t.Fatal(err)
			}
			vals = append(vals, v)
		}
	}
	if len(vals) != 1 {
		t.Fatalf("cache values = %v, want exactly one", vals)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(vals[0]), &top); err != nil {
		t.Fatalf("cache value is not JSON: %v", err)
	}
	keys := make([]string, 0, len(top))
	for k := range top {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"also_ask", "alt", "args", "confidence", "intent"}; !slices.Equal(keys, want) {
		t.Errorf("cache value top-level keys = %v, want %v", keys, want)
	}
	var args map[string]string
	if err := json.Unmarshal(top["args"], &args); err != nil {
		t.Fatalf("args is not a string map: %v", err)
	}
	if want := map[string]string{"place": "陽明山"}; !reflect.DeepEqual(args, want) {
		t.Errorf("args = %v, want %v", args, want)
	}
	for _, secret := range []string{text, fromUser["userId"]} {
		if strings.Contains(vals[0], secret) {
			t.Errorf("cache value leaks %q: %s", secret, vals[0])
		}
	}
}

// [F1207-07] 分類結果的 args 任一值含身體數值 → 不入分類快取、命中舊值也拒；正常地名照常快取.
func TestClassifyCacheSkipsBodyData(t *testing.T) {
	weather := func(place string) *intent.Decision {
		return &intent.Decision{Intent: intent.WeatherQuery, Confidence: intent.ConfidenceHigh, Args: map[string]string{"place": place}}
	}
	cacheKeys := func(keys []string) int {
		n := 0
		for _, k := range keys {
			if strings.HasPrefix(k, intentCachePrefix) {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		name, text, place   string
		wantCalls, wantKeys int
	}{
		{"weight with unit not cached", "體重70公斤天氣", "體重70公斤", 2, 0},
		{"kilograms question not cached", "65公斤嗎 天氣", "65公斤", 2, 0},
		{"square kg glyph not cached", "70㎏天氣", "70㎏", 2, 0},
		{"control: normal place cached", "陽明山天氣", "陽明山", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c, mr := aiT2CacheFixture(t, weather(tc.place))
			f.send(t, tc.text)
			f.send(t, tc.text)
			if c.count() != tc.wantCalls {
				t.Errorf("classifier calls = %d, want %d", c.count(), tc.wantCalls)
			}
			if got := cacheKeys(mr.Keys()); got != tc.wantKeys {
				t.Errorf("intentcls keys = %d, want %d", got, tc.wantKeys)
			}
		})
	}

	t.Run("stale value carrying body data is rejected on read", func(t *testing.T) {
		const text = "體重70公斤天氣"
		f, c, mr := aiT2CacheFixture(t, weather("體重70公斤"))
		val, err := encodeIntentCache(weather("體重70公斤"))
		if err != nil {
			t.Fatal(err)
		}
		if err := mr.Set(intentCacheKey(text), string(val)); err != nil {
			t.Fatal(err)
		}
		f.send(t, text)
		if c.count() != 1 {
			t.Errorf("classifier calls = %d, want 1 (the stale cached value must be rejected and re-classified)", c.count())
		}
	})

	t.Run("body data in a non-place arg is refused", func(t *testing.T) {
		if cachableIntent(&intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "65公斤"}}) {
			t.Error("cachableIntent = true for food=65公斤, want false")
		}
	})

	t.Run("control: ordinary food arg is cacheable", func(t *testing.T) {
		if !cachableIntent(&intent.Decision{Intent: intent.AddToMeal, Confidence: intent.ConfidenceHigh, Args: map[string]string{"food": "牛肉麵"}}) {
			t.Error("cachableIntent = false for food=牛肉麵, want true")
		}
	})
}
