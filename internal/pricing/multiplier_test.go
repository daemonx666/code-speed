package pricing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

func loadCustom(t *testing.T, doc string) (*Custom, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "custom-prices.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadCustom(path)
}

func TestMultiplierSpansApplyByReplyTime(t *testing.T) {
	c, err := loadCustom(t, `{"multipliers": {
		"sources": {"claude-code": [{"value": 0.5, "from": "2026-12-01"}, {"value": 1}], "codex": 0.3},
		"providers": {"Relay": [{"value": 2, "to": "2026-11-01"}]}}}`)
	if err != nil {
		t.Fatal(err)
	}
	tab, err := Bundled.With(c)
	if err != nil {
		t.Fatal(err)
	}
	day := func(s string) int64 {
		d, _ := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		return d.UnixMilli()
	}
	for _, x := range []struct {
		src      usage.Source
		provider string
		at       int64
		want     float64
		ok       bool
	}{
		{usage.ClaudeCode, "", day("2026-11-30 23:59"), 1, true},
		{usage.ClaudeCode, "", day("2026-12-01 00:00"), 0.5, true},
		{usage.Codex, "", day("2020-01-01 00:00"), 0.3, true},
		{"pi", "relay", day("2026-10-31 12:00"), 2, true},
		{"pi", "relay", day("2026-11-01 00:00"), 1, false},
	} {
		got, ok := tab.multiplier(usage.Response{Source: x.src, Provider: x.provider, EndMs: x.at})
		if got != x.want || ok != x.ok {
			t.Errorf("%s/%s at %d: %v %v, want %v %v", x.src, x.provider, x.at, got, ok, x.want, x.ok)
		}
	}
}

func TestMultiplierSpansAreChecked(t *testing.T) {
	for doc, want := range map[string]string{
		`{"multipliers": {"sources": {"codex": [{"value": 0.5, "from": "2026-12-01", "to": "2026-12-20"}, {"value": 0.6, "from": "2026-12-10"}]}}}`: "overlaps",
		`{"multipliers": {"sources": {"codex": [{"value": 1}, {"value": 2}]}}}`:                                                                     "more than one",
		`{"multipliers": {"sources": {"codex": [{"value": 1, "from": "2026-12-10", "to": "2026-12-01"}]}}}`:                                         "not before",
		`{"multipliers": {"sources": {"codex": [{"value": 1, "from": "Dec 1"}]}}}`:                                                                  "bad date",
		`{"multipliers": {"sources": {"codex": 101}}}`:                                                                                              "0…100",
		`{"multipliers": {"sources": {"codex": "cheap"}}}`:                                                                                          "number or a list",
	} {
		if _, err := loadCustom(t, doc); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", doc, err, want)
		}
	}
	// adjacent spans don't overlap
	if _, err := loadCustom(t, `{"multipliers": {"sources": {"codex": [{"value": 1, "to": "2026-12-01"}, {"value": 0.5, "from": "2026-12-01"}]}}}`); err != nil {
		t.Errorf("adjacent spans: %v", err)
	}
}

func TestMultiplierKeepsTheOldPlainNumberForm(t *testing.T) {
	b, _ := json.Marshal(map[string]Multiplier{"a": {{Value: 0.3}}, "b": {{Value: 0.5, From: "2026-12-01"}}})
	if got := string(b); got != `{"a":0.3,"b":[{"value":0.5,"from":"2026-12-01"}]}` {
		t.Fatalf("marshal = %s", got)
	}
}
