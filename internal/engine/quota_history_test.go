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

func TestQuotaHistoryKeepsFinishedCyclesWithTheirUse(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	e := New(pricing.Bundled, time.UTC)
	observe := func(at time.Time, reset time.Time, used float64) {
		t.Helper()
		e.Quota(usage.Quota{Source: usage.ClaudeCode, ObservedMs: at.UnixMilli(), Windows: []usage.QuotaWindow{{
			Kind: "fiveHour", WindowMinutes: 300, ResetsAtMs: reset.UnixMilli(), UsedPercent: used}}})
	}
	reply := func(key string, at time.Time, out int64) {
		r := resp(key, "/c", at.Add(-time.Second).UnixMilli(), at.UnixMilli(), out)
		r.Source = usage.ClaudeCode
		e.Response(r)
	}
	// cycle 1: 08:00–13:00, peak 60 %
	observe(day.Add(9*time.Hour), day.Add(13*time.Hour), 20)
	observe(day.Add(12*time.Hour), day.Add(13*time.Hour), 60)
	reply("a", day.Add(9*time.Hour+10*time.Minute), 100)
	reply("b", day.Add(12*time.Hour+30*time.Minute), 200)
	// use between the cycles, with no quota reading: not idle
	reply("gap", day.Add(14*time.Hour+5*time.Minute), 50)
	// cycle 2: 16:30–21:30 (not on the hour), reached 100 %
	observe(day.Add(17*time.Hour), day.Add(21*time.Hour+30*time.Minute), 100)
	reply("c", day.Add(17*time.Hour), 300)
	// cycle 3 starts
	observe(day.Add(22*time.Hour), day.Add(27*time.Hour), 5)

	views := e.QuotaHistory(day.Add(22*time.Hour + time.Minute).UnixMilli())
	if len(views) != 1 || len(views[0].Past) != 2 {
		t.Fatalf("past cycles: %+v", views)
	}
	p1, p2 := views[0].Past[0], views[0].Past[1]
	if p1.StartMs != day.Add(8*time.Hour).UnixMilli() || p1.EndMs != day.Add(13*time.Hour).UnixMilli() ||
		p1.PeakPercent != 60 || p1.Samples != 2 || p1.Approx || p1.Tokens != 2*1000+300 || p1.GapMs != 0 {
		t.Fatalf("cycle 1: %+v", p1)
	}
	if p2.PeakPercent != 100 || !p2.Approx || p2.Tokens != 1300 ||
		p2.GapMs != (3*time.Hour+30*time.Minute).Milliseconds() || p2.GapTokens != 1050 {
		t.Fatalf("cycle 2: %+v", p2)
	}

	// kept on disk, and a past cycle more than 31 days old is dropped
	path := filepath.Join(t.TempDir(), "quota-history.json")
	if err := e.SaveQuotaHistory(path); err != nil {
		t.Fatal(err)
	}
	reopened := New(pricing.Bundled, time.UTC)
	if err := reopened.LoadQuotaHistory(path); err != nil {
		t.Fatal(err)
	}
	if v := reopened.QuotaHistory(day.Add(22*time.Hour + time.Minute).UnixMilli()); len(v) != 1 || len(v[0].Past) != 2 {
		t.Fatalf("after reopen: %+v", v)
	}
	later := day.Add(32 * 24 * time.Hour)
	reopened.Quota(usage.Quota{Source: usage.ClaudeCode, ObservedMs: later.UnixMilli(), Windows: []usage.QuotaWindow{{
		Kind: "fiveHour", WindowMinutes: 300, ResetsAtMs: later.Add(time.Hour).UnixMilli(), UsedPercent: 1}}})
	if v := reopened.QuotaHistory(later.Add(time.Minute).UnixMilli()); len(v) != 1 || len(v[0].Past) != 1 ||
		v[0].Past[0].StartMs != day.Add(22*time.Hour).UnixMilli() {
		t.Fatalf("old cycles kept: %+v", v[0].Past)
	}
}

func TestQuotaHistoryEndsACycleResetEarlyWhereTheNextBegan(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	e := New(pricing.Bundled, time.UTC)
	observe := func(at, reset time.Time, used float64) {
		e.Quota(usage.Quota{Source: usage.Codex, ObservedMs: at.UnixMilli(), Windows: []usage.QuotaWindow{{
			Kind: "sevenDay", WindowMinutes: 10080, ResetsAtMs: reset.UnixMilli(), UsedPercent: used}}})
	}
	// cycle 1 should reset on day 7 but a new one starts on day 3
	observe(day.Add(time.Hour), day.Add(7*24*time.Hour), 30)
	observe(day.Add(2*24*time.Hour), day.Add(7*24*time.Hour), 90)
	early := day.Add(3 * 24 * time.Hour)
	observe(early, early.Add(7*24*time.Hour), 1)
	// and cycle 2 is cut short on day 5
	observe(day.Add(4*24*time.Hour), early.Add(7*24*time.Hour), 20)
	early2 := day.Add(5 * 24 * time.Hour)
	observe(early2, early2.Add(7*24*time.Hour), 2)

	past := e.QuotaHistory(early2.Add(time.Minute).UnixMilli())[0].Past
	if len(past) != 2 {
		t.Fatalf("past: %+v", past)
	}
	if !past[0].EarlyReset || past[0].EndMs != early.UnixMilli() || past[0].PeakPercent != 90 {
		t.Fatalf("cycle 1: %+v", past[0])
	}
	if !past[1].EarlyReset || past[1].StartMs != early.UnixMilli() || past[1].EndMs != early2.UnixMilli() {
		t.Fatalf("cycle 2 should span day 3–5: %+v", past[1])
	}
}
