package pricing

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCheckBundledUpdate(t *testing.T) {
	now, err := time.Parse(time.DateOnly, Bundled.Updated)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		delta      int
		edit       func(map[string]any)
		wantChange bool
		wantError  bool
	}{
		{name: "unchanged"},
		{name: "version only", delta: 1},
		{name: "display name only", delta: 1, edit: func(doc map[string]any) {
			doc["models"].([]any)[0].(map[string]any)["name"] = "Updated display label"
		}},
		{name: "new model", delta: 1, wantChange: true, edit: func(doc map[string]any) {
			doc["models"] = append(doc["models"].([]any), map[string]any{
				"id": "fixture-new-price-model", "provider": "openai",
				"prices": map[string]any{"input": 1, "output": 2},
			})
		}},
		{name: "price changed", delta: 1, wantChange: true, edit: changeFixturePrice},
		{name: "changed without a bump", wantError: true, edit: changeFixturePrice},
		{name: "older", delta: -1, wantError: true},
		{name: "incompatible units", delta: 1, wantError: true, edit: func(doc map[string]any) {
			doc["unit"] = "perThousandTokens"
		}},
		{name: "invalid candidate's resolution test", delta: 1, wantError: true, edit: func(doc map[string]any) {
			doc["tests"].([]any)[0].(map[string]any)["expect"] = "fixture-invalid-model"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(bundledJSON, &doc); err != nil {
				t.Fatal(err)
			}
			version := Bundled.Version + tc.delta
			doc["version"] = version
			if tc.edit != nil {
				tc.edit(doc)
			}
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			gotVersion, changed, err := CheckBundledUpdate(data, now)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected validation error")
				}
				return
			}
			if err != nil || changed != tc.wantChange || gotVersion != version {
				t.Fatalf("got v%d, changed=%v, err=%v", gotVersion, changed, err)
			}
		})
	}
}

func changeFixturePrice(doc map[string]any) {
	for _, raw := range doc["models"].([]any) {
		model := raw.(map[string]any)
		if prices, ok := model["prices"].(map[string]any); ok && model["free"] != true {
			input, _ := prices["input"].(float64)
			prices["input"] = input + 1
			return
		}
	}
}
