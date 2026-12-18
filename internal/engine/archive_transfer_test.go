package engine

import (
	"bytes"
	"encoding/json"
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
		{"2026-11-14", usage.Codex, 1, "add"},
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
	if v.Requests != 5 || v.Output != 120+240+900+30+180 {
		t.Fatalf("incorrect reloaded history: %+v", v.Agg)
	}
	fresh.Forget(usage.Codex)
	if v := fresh.Period(now.UnixMilli(), PeriodAll); v.Requests != 2 || v.Output != 120+900 {
		t.Fatalf("changing paths discarded restored usage: %+v", v.Agg)
	}
}

func TestBackupMergesTodayByRequestWithoutSealingIt(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 11, 14, 1, 0, 0, 0, loc)
	end := now.Add(-time.Minute).UnixMilli()
	missing := resp("private/log:id", "/private/log", end-1000, end, 120)
	same := resp("same", "/same", 0, end, 200)
	updated := resp("updated", "/updated", 0, end, 300)
	donor := New(pricing.Bundled, loc)
	donor.TrackOpenUsage(now)
	donor.Response(same)
	donor.Response(updated)
	if err := donor.SaveDailyArchive(filepath.Join(t.TempDir(), "history.json"), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	donor.Response(missing) // read after the last scheduled save
	data, err := donor.ExportArchive(now)
	if err != nil || bytes.Contains(data, []byte("private/log")) {
		t.Fatalf("backup failed or leaked a log path: %v", err)
	}

	e := New(pricing.Bundled, loc)
	e.TrackOpenUsage(now)
	e.Response(same)
	updated.Output = 400
	e.Response(updated)
	plan, err := e.PreviewArchiveRestore(data, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []ArchiveRestoreEntry{
		{"2026-11-14", usage.Codex, 1, "add"},
		{"2026-11-14", usage.Codex, 1, "conflict"},
		{"2026-11-14", usage.Codex, 1, "duplicate"},
	}
	if !slices.Equal(plan.Entries(), want) {
		t.Fatalf("partial restore preview: %+v", plan.Entries())
	}
	path := filepath.Join(t.TempDir(), "history.json")
	if _, err := e.ApplyArchiveRestore(t.Context(), plan, path, now); err != nil {
		t.Fatal(err)
	}
	if got := e.Period(now.UnixMilli(), PeriodDay); got.Requests != 3 || got.Output != 720 || got.CostMicro <= 0 {
		t.Fatalf("merge changed local usage: %+v", got.Agg)
	}
	reopened := New(pricing.Bundled, loc)
	reopened.TrackOpenUsage(now)
	if err := reopened.LoadHistory(path); err != nil {
		t.Fatal(err)
	}
	if got := reopened.Period(now.UnixMilli(), PeriodDay); got.Agg != e.Period(now.UnixMilli(), PeriodDay).Agg {
		t.Fatalf("restarted without logs: %+v", got.Agg)
	}
	if days := reopened.DeviceUsage(now); len(days) != 1 || days[0].Output != 600 {
		t.Fatalf("import counted as device usage: %+v", days)
	}
	again, err := reopened.ExportArchive(now)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := reopened.PreviewArchiveRestore(again, now)
	if err != nil || !slices.Equal(repeat.Entries(), []ArchiveRestoreEntry{{"2026-11-14", usage.Codex, 3, "duplicate"}}) {
		t.Fatalf("re-export must keep stable request keys: %+v, %v", repeat, err)
	}
	reopened.Response(missing)
	reopened.Response(resp("later", "/later", 0, now.UnixMilli(), 80))
	if got := reopened.Period(now.UnixMilli(), PeriodDay); got.Requests != 4 || got.Output != 800 {
		t.Fatalf("log replay or new usage counted incorrectly: %+v", got.Agg)
	}
	if days := reopened.DeviceUsage(now); len(days) != 1 || days[0].Output != 800 {
		t.Fatalf("local request did not replace the imported one: %+v", days)
	}
}

func TestBackupCheckpointAcrossMidnightAndInvalidInput(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	tomorrow := now.AddDate(0, 0, 1)
	donor := New(pricing.Bundled, time.UTC)
	r := resp("day", "/log", 0, at(14, 10), 120)
	donor.Response(r)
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
	if _, err := e.ApplyArchiveRestore(t.Context(), plan, path, tomorrow); !errors.Is(err, ErrStaleArchive) {
		t.Fatalf("midnight must expire preview: %v", err)
	}
	plan, err = e.PreviewArchiveRestore(data, tomorrow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyArchiveRestore(t.Context(), plan, path, tomorrow); err != nil {
		t.Fatal(err)
	}
	e.Response(r)
	if got := e.Period(tomorrow.UnixMilli(), PeriodWeek); got.Requests != 1 || got.Output != 120 {
		t.Fatalf("previous day's usage counted incorrectly: %+v", got.Agg)
	}
	legacy, err := donor.ExportArchive(tomorrow)
	if err != nil || bytes.Contains(legacy, []byte("checkpoint")) {
		t.Fatalf("expected a completed-day-only backup: %v", err)
	}
	if plan, err := e.PreviewArchiveRestore(legacy, tomorrow); err != nil || plan.Entries()[0].Status != "duplicate" {
		t.Fatalf("old backup did not match: %+v, %v", plan, err)
	}
	var h portableHistory
	if err := json.Unmarshal(data, &h); err != nil || len(h.Checkpoint) != 1 {
		t.Fatalf("missing open request: %v", err)
	}
	h.Checkpoint[0].Response.Output = -1
	bad, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PreviewArchiveRestore(bad, now); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("accepted invalid checkpoint: %v", err)
	}
}

func TestArchiveRestoreDoesNotApplyAfterSaveFailure(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	donor := New(pricing.Bundled, time.UTC)
	donor.Response(resp("stored", "/stored", 0, at(12, 9), 120))
	donor.Response(resp("open", "/open", 0, at(14, 9), 75))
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
