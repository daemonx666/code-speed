package engine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestArchiveRestorePreservesConflictsAndDeduplicatesAfterRestart(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	donor := New(pricing.Bundled, time.UTC)
	newDay := withProject(resp("new", "/new", 0, at(12, 9), 120), usage.Codex, "new-project")
	duplicate := withProject(resp("same", "/same", 0, at(11, 9), 240), usage.Codex, "same-project")
	conflict := withProject(resp("remote", "/remote", 0, at(10, 9), 360), usage.ClaudeCode, "remote-project")
	for _, r := range []usage.Response{newDay, duplicate, conflict, resp("today", "/today", 0, at(14, 10), 180)} {
		donor.Response(r)
	}
	bundle, err := donor.ExportArchive(now)
	if err != nil {
		t.Fatal(err)
	}

	e := New(pricing.Bundled, time.UTC)
	e.SetSources([]usage.Source{})
	local := withProject(resp("local", "/local", 0, at(10, 9), 900), usage.ClaudeCode, "local-project")
	e.Response(local)
	e.Response(duplicate)
	path := filepath.Join(t.TempDir(), "history.json")
	if err := e.SaveHistory(path, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	previousArchive, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.PreviewArchiveRestore(bundle, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []ArchiveRestoreEntry{
		{"2026-11-10", usage.ClaudeCode, 1, "conflict"},
		{"2026-11-11", usage.Codex, 1, "duplicate"},
		{"2026-11-12", usage.Codex, 1, "add"},
	}
	if got := plan.Entries(); !slices.Equal(got, want) {
		t.Fatalf("restore preview got %+v want %+v", got, want)
	}
	if got := e.Period(now.UnixMilli(), PeriodAll).Requests; got != 2 {
		t.Fatalf("preview changed history: %d requests", got)
	}
	backup, err := e.ApplyArchiveRestore(t.Context(), plan, path, now)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(backup); err != nil || !slices.Equal(got, previousArchive) {
		t.Fatalf("original history not backed up: %v", err)
	}
	if _, err := e.ApplyArchiveRestore(t.Context(), plan, path, now); !errors.Is(err, ErrStaleArchive) {
		t.Fatalf("reuse of preview: %v", err)
	}

	fresh := New(pricing.Bundled, time.UTC)
	if err := fresh.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	fresh.Response(newDay) // this data also exists in the configured logs
	fresh.Response(resp("gap", "/gap", 0, at(9, 9), 30))
	v := fresh.Period(now.UnixMilli(), PeriodAll)
	if v.Requests != 4 || v.Output != 120+240+900+30 {
		t.Fatalf("incorrect reloaded history: %+v", v.Agg)
	}
	fresh.Forget(usage.Codex)
	if v := fresh.Period(now.UnixMilli(), PeriodAll); v.Requests != 2 || v.Output != 120+900 {
		t.Fatalf("changing paths discarded restored usage: %+v", v.Agg)
	}
}

func TestArchiveRestoreDoesNotApplyAfterSaveFailure(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	donor := New(pricing.Bundled, time.UTC)
	donor.Response(resp("stored", "/stored", 0, at(12, 9), 120))
	data, err := donor.ExportArchive(now)
	if err != nil {
		t.Fatal(err)
	}
	e := New(pricing.Bundled, time.UTC)
	plan, err := e.PreviewArchiveRestore(data, now)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "history.json")
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyArchiveRestore(t.Context(), plan, path, now); err == nil {
		t.Fatal("expected the archive write to fail")
	}
	if got := e.Period(now.UnixMilli(), PeriodAll).Requests; got != 0 {
		t.Fatalf("failed write changed live history: %d requests", got)
	}
}
