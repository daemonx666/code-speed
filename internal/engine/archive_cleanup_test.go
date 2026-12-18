package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestArchiveCleanupKeepsOtherToolsAndSurvivesReplay(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	path := filepath.Join(t.TempDir(), "history.json")
	e := New(pricing.Bundled, time.UTC)
	old := resp("old", "/old", 0, at(12, 10), 100)
	keep := withProject(resp("keep", "/keep", 0, at(12, 11), 200), usage.ClaudeCode, "keep")
	e.Response(old)
	e.Response(keep)
	e.Response(resp("today", "/today", 0, at(14, 10), 50))
	if err := e.SaveDailyArchive(path, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	info, err := e.ArchiveSummary(path, now)
	if err != nil || info.Days != 2 || len(info.Sources) != 2 || info.Bytes == 0 {
		t.Fatalf("summary %+v %v", info, err)
	}
	plan, err := e.PreviewArchiveCleanup(path, ArchiveCleanupFilter{Through: "2026-11-12", Source: usage.Codex}, now)
	if err != nil {
		t.Fatal(err)
	}
	if s := plan.Summary(); s.Days != 1 || s.Requests != 1 {
		t.Fatalf("preview %+v", s)
	}
	e.Response(resp("later", "/today", 0, at(14, 11), 60))
	result, err := e.ApplyArchiveCleanup(t.Context(), path, plan, now)
	if err != nil || result.Backup == "" {
		t.Fatalf("cleanup %+v %v", result, err)
	}
	if got := e.Period(now.UnixMilli(), PeriodAll); got.Requests != 3 || got.Output != 310 {
		t.Fatalf("other usage lost %+v", got.Agg)
	}
	reloaded := New(pricing.Bundled, time.UTC)
	if err := reloaded.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	reloaded.Forget(usage.Codex)
	reloaded.Response(old)
	if got := reloaded.Period(now.UnixMilli(), PeriodAll); got.Requests != 1 || got.Output != 200 {
		t.Fatalf("deleted usage returned %+v", got.Agg)
	}
	raw, err := os.ReadFile(result.Backup)
	if err != nil {
		t.Fatal(err)
	}
	var bundle struct {
		Format  string
		Version int
		History json.RawMessage
	}
	if err := json.Unmarshal(raw, &bundle); err != nil || bundle.Format != "code-speed-backup" || bundle.Version != 1 {
		t.Fatalf("backup %v", err)
	}
	restore, err := reloaded.PreviewArchiveRestore(bundle.History, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.ApplyArchiveRestore(t.Context(), restore, path, now); err != nil {
		t.Fatal(err)
	}
	reloaded.Forget(usage.Codex)
	reloaded.Response(old)
	if got := reloaded.Period(now.UnixMilli(), PeriodAll); got.Requests != 2 || got.Output != 300 {
		t.Fatalf("explicit restore not preserved %+v", got.Agg)
	}
}

func TestArchiveCleanupFailureAndMonthBoundary(t *testing.T) {
	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	r, err := cleanupRange(ArchiveCleanupFilter{Months: 6}, now, time.UTC)
	if err != nil || r.Through != "2026-02-27" {
		t.Fatalf("calendar boundary %+v %v", r, err)
	}
	for _, filter := range []ArchiveCleanupFilter{{Through: "2026-08-31"}, {Through: "2026-02-30"}, {Months: 5}, {From: "2026-08-01", Through: "2026-07-01"}} {
		if _, err := cleanupRange(filter, now, time.UTC); !errors.Is(err, ErrInvalidArchiveCleanup) {
			t.Fatalf("invalid range accepted %+v", filter)
		}
	}
	e := New(pricing.Bundled, time.UTC)
	e.Response(resp("a", "/a", 0, at(12, 10), 100))
	path := filepath.Join(t.TempDir(), "history.json")
	plan, err := e.PreviewArchiveCleanup(path, ArchiveCleanupFilter{Through: "2026-11-12"}, time.UnixMilli(at(14, 12)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyArchiveCleanup(t.Context(), path, plan, time.UnixMilli(at(14, 12))); err == nil {
		t.Fatal("expected write failure")
	}
	if got := e.Period(at(14, 12), PeriodAll); got.Requests != 1 {
		t.Fatalf("failed cleanup changed memory %+v", got.Agg)
	}
}

func TestArchiveCleanupFiltersPersistAfterHistoryVersionChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	h := historyFile{Version: historyVersion - 1, Cleanup: []archiveCleanupRange{{Through: "2026-11-12"}}}
	if err := writeHistory(path, h); err != nil {
		t.Fatal(err)
	}
	e := New(pricing.Bundled, time.UTC)
	if err := e.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	e.Response(resp("old", "/old", 0, at(12, 10), 100))
	if got := e.Period(at(14, 12), PeriodAll); got.Requests != 0 {
		t.Fatalf("version rebuild reintroduced deleted usage %+v", got.Agg)
	}
}

func TestArchiveCleanupIncludesDisabledHistoricalCheckpoint(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	path := filepath.Join(t.TempDir(), "history.json")
	h := historyFile{Version: historyVersion, Closed: map[usage.Source]string{usage.Codex: "2026-11-10"}, Checkpoint: []checkpointEntry{{Response: resp("hidden", "/hidden", 0, at(12, 10), 100), Priced: true, Micro: 5}}}
	if err := writeHistory(path, h); err != nil {
		t.Fatal(err)
	}
	e := New(pricing.Bundled, time.UTC)
	e.SetSources([]usage.Source{usage.ClaudeCode})
	if err := e.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	plan, err := e.PreviewArchiveCleanup(path, ArchiveCleanupFilter{Through: "2026-11-12", Source: usage.Codex}, now)
	if err != nil || plan.Summary().Requests != 1 {
		t.Fatalf("hidden checkpoint omitted %+v %v", plan, err)
	}
	result, err := e.ApplyArchiveCleanup(t.Context(), path, plan, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(result.Backup)
	if err != nil {
		t.Fatal(err)
	}
	var bundle struct{ History portableHistory }
	if err := json.Unmarshal(raw, &bundle); err != nil || len(bundle.History.Days) != 1 || bundle.History.Days[0].total.Output != 100 {
		t.Fatalf("hidden usage not backed up %v", err)
	}
	e = New(pricing.Bundled, time.UTC)
	if err := e.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	e.Forget(usage.Codex)
	e.Response(resp("hidden", "/hidden", 0, at(12, 10), 100))
	if got := e.Period(now.UnixMilli(), PeriodAll); got.Requests != 0 {
		t.Fatalf("hidden checkpoint returned %+v", got.Agg)
	}
}
