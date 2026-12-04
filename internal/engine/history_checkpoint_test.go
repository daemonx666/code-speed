package engine

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestDailyArchiveRestoresMissingLogsAndDeduplicatesSurvivingLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	now := time.Date(2026, 11, 14, 23, 55, 0, 0, time.UTC)
	harness := usage.Source("test-harness")
	codex := resp("a", "/codex", at(14, 12)-2_000, at(14, 12), 101)
	codex.Source, codex.Model = usage.Codex, "gpt-6.2-astra"
	other := resp("b", "/harness", at(14, 13)-2_000, at(14, 13), 202)
	other.Source, other.Model = harness, "gpt-6.2-astra"
	sources := []usage.Source{usage.Codex, harness}

	e := New(pricing.Bundled, time.UTC)
	e.SetSources(sources)
	e.TrackOpenUsage(now)
	e.Response(codex)
	e.Response(other)
	want := e.Period(now.UnixMilli(), PeriodDay)
	if want.Requests != 2 || want.CostMicro <= 0 {
		t.Fatalf("bad input: %d requests at %d micro-USD", want.Requests, want.CostMicro)
	}
	if err := e.SaveDailyArchive(path, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// A normal save later that day keeps the last scheduled snapshot.
	e.Response(resp("not saved", "/codex", at(14, 23), now.Add(time.Minute).UnixMilli(), 55))
	if err := e.SaveHistory(path, now.Add(2*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// Turning a source off leaves its saved records on disk. Other
	// sources can still restore and update their records normally.
	off := New(pricing.Bundled, time.UTC)
	off.SetSources(sources[:1])
	if err := off.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	if got := off.Period(now.UnixMilli(), PeriodDay); got.Requests != 1 {
		t.Fatalf("disabled source restored into live totals: %d requests", got.Requests)
	}
	if err := off.SaveHistory(path, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	reopened := New(pricing.Bundled, time.UTC)
	reopened.SetSources(sources)
	if err := reopened.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	if got := reopened.CheckpointTime(); got != now.UnixMilli() {
		t.Fatalf("checkpoint timestamp changed: %d", got)
	}
	reopened.Response(codex) // the harness log was removed and cannot be read again
	assertUsage := func(e *Engine, when time.Time, period string) {
		t.Helper()
		got := e.Period(when.UnixMilli(), period)
		if got.Requests != want.Requests || got.Tokens != want.Tokens || got.CostMicro != want.CostMicro {
			t.Fatalf("restored usage = %d requests, %+v, %d micro-USD", got.Requests, got.Tokens, got.CostMicro)
		}
	}
	assertUsage(reopened, now, PeriodDay)
	tomorrow := now.AddDate(0, 0, 1)
	if err := reopened.SaveHistory(path, tomorrow.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	sealed := New(pricing.Bundled, time.UTC)
	sealed.SetSources(sources)
	if err := sealed.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	sealed.Response(codex)
	assertUsage(sealed, tomorrow, PeriodWeek)
}
