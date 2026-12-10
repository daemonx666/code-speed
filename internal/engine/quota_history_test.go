package engine

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestQuotaHistoryKeepsCurrentCycleAndUsesPace(t *testing.T) {
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	reset := start.Add(5 * time.Hour)
	e := New(pricing.Bundled, time.UTC)
	observe := func(src usage.Source, at, end time.Time, used float64) {
		t.Helper()
		e.Quota(usage.Quota{Source: src, ObservedMs: at.UnixMilli(), Windows: []usage.QuotaWindow{{
			Kind: "fiveHour", WindowMinutes: 300, ResetsAtMs: end.UnixMilli(), UsedPercent: used,
		}}})
	}

	observed := start.Add(time.Hour)
	observe(usage.Codex, observed, reset, 45)
	latest := observed.Add(time.Minute)
	observe(usage.Codex, latest, reset.Add(time.Second), 50)
	observe(usage.Codex, observed, reset, 45) // older reading in the same bucket
	earlier := start.Add(30 * time.Minute)
	observe(usage.Codex, earlier, reset, 15) // a parallel log replay
	observe(usage.Codex, latest, reset.Add(time.Second), 50)
	observe(usage.ClaudeCode, observed, reset, 10)
	observe(usage.Source("other"), observed, reset, 90)

	now := latest.Add(time.Minute).UnixMilli()
	windows := e.QuotaHistory(now)
	if len(windows) != 2 || windows[0].Source != usage.ClaudeCode || !windows[0].LastsToReset || windows[1].Source != usage.Codex {
		t.Fatalf("unexpected provider windows: %+v", windows)
	}
	codex := windows[1]
	if len(codex.Samples) != 2 || codex.Samples[0].AtMs != earlier.UnixMilli() ||
		codex.Samples[1].AtMs != latest.UnixMilli() || codex.Samples[1].UsedPercent != 50 {
		t.Fatalf("unexpected Codex samples: %+v", codex.Samples)
	}
	expected := PaceOf(usage.QuotaWindow{UsedPercent: 50, WindowMinutes: 300, ResetsAtMs: reset.Add(time.Second).UnixMilli()}, now)
	if codex.Stale || codex.RunsOutAtMs != now+expected.RunsOutInMs || codex.LastsToReset {
		t.Fatalf("unexpected Codex forecast: %+v, want %+v", codex, expected)
	}

	expired := e.QuotaHistory(reset.Add(time.Minute).UnixMilli())
	if len(expired[1].Samples) != 0 || !expired[1].Stale || expired[1].RunsOutAtMs != 0 || expired[1].LastsToReset {
		t.Fatalf("expired cycle is still displayed: %+v", expired[1])
	}
	observe(usage.Codex, reset.Add(time.Minute), reset.Add(5*time.Hour), 5)
	observe(usage.Codex, reset.Add(-time.Minute), reset, 95) // delayed prior cycle
	next := e.QuotaHistory(reset.Add(2 * time.Minute).UnixMilli())[1]
	if len(next.Samples) != 1 || next.Samples[0].UsedPercent != 5 || next.Stale {
		t.Fatalf("previous cycle leaked: %+v", next)
	}
}

func TestQuotaHistoryPersistsSamplesAndWithholdsStaleForecast(t *testing.T) {
	now := time.Date(2026, 12, 10, 19, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "quota-history.json")
	e := New(pricing.Bundled, time.UTC)
	weekly := usage.QuotaWindow{Kind: "sevenDay", WindowMinutes: 10080, UsedPercent: 60, ResetsAtMs: now.Add(3 * 24 * time.Hour).UnixMilli()}
	invalid := weekly
	invalid.UsedPercent = math.NaN()
	e.Quota(usage.Quota{Source: usage.ClaudeCode, ObservedMs: now.Add(-7 * time.Hour).UnixMilli(), Windows: []usage.QuotaWindow{weekly, invalid}})
	if err := e.SaveQuotaHistory(path); err != nil {
		t.Fatal(err)
	}

	reopened := New(pricing.Bundled, time.UTC)
	if err := reopened.LoadQuotaHistory(path); err != nil {
		t.Fatal(err)
	}
	windows := reopened.QuotaHistory(now.UnixMilli())
	if len(windows) != 1 || len(windows[0].Samples) != 1 || !windows[0].Stale ||
		windows[0].RunsOutAtMs != 0 || windows[0].LastsToReset {
		t.Fatalf("expected one stale actual sample and no forecast after reopen: %+v", windows)
	}
	reopened.SetSources([]usage.Source{usage.Codex})
	if windows := reopened.QuotaHistory(now.UnixMilli()); len(windows) != 0 {
		t.Fatalf("disabled source is still visible: %+v", windows)
	}
}
