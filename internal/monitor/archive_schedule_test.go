package monitor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/pricing"
)

func TestArchiveNowIsRepeatableAndKeepsEveningSchedule(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)
	path := filepath.Join(t.TempDir(), "history.json")
	m := NewWith(engine.New(pricing.Bundled, time.Local), nil, nil)
	m.LoadHistory(path)
	m.SetArchiveSchedule(false, "23:55")
	for _, when := range []time.Time{now, now.Add(time.Minute)} {
		if err := m.ArchiveNow(when); err != nil || m.ArchiveStatus().SavedAtMs != when.UnixMilli() {
			t.Fatalf("manual archive at %v: %+v %v", when, m.ArchiveStatus(), err)
		}
	}
	reopened := NewWith(engine.New(pricing.Bundled, time.Local), nil, nil)
	reopened.LoadHistory(path)
	reopened.SetArchiveSchedule(true, "23:55")
	evening := now.Add(11*time.Hour + 55*time.Minute)
	reopened.saveArchiveIfDue(evening)
	if reopened.ArchiveStatus().SavedAtMs != evening.UnixMilli() {
		t.Fatalf("manual save suppressed scheduled archive: %+v", reopened.ArchiveStatus())
	}
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := reopened.ArchiveNow(evening.Add(time.Minute)); err == nil || reopened.ArchiveStatus().SavedAtMs != evening.UnixMilli() {
		t.Fatal("failed write advanced the last archive time")
	}
}

func TestDailyArchiveRunsOnceAtConfiguredLocalTime(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 12, 4, 9, 30, 0, 0, loc)
	m := NewWith(engine.New(pricing.Bundled, loc), nil, nil)
	m.LoadHistory(filepath.Join(t.TempDir(), "history.json"))
	m.SetArchiveSchedule(true, "09:30")

	m.saveArchiveIfDue(now.Add(-time.Second))
	if m.ArchiveStatus().SavedAtMs != 0 {
		t.Fatal("archive ran before its scheduled local time")
	}
	m.saveArchiveIfDue(now)
	m.saveArchiveIfDue(now.Add(time.Hour))
	if got := m.ArchiveStatus().SavedAtMs; got != now.UnixMilli() {
		t.Fatalf("expected one scheduled save, got %d", got)
	}

	m.SetArchiveSchedule(false, "09:30")
	tomorrow := now.AddDate(0, 0, 1)
	m.saveArchiveIfDue(tomorrow)
	if got := m.ArchiveStatus().SavedAtMs; got != now.UnixMilli() {
		t.Fatalf("disabling archive changed the prior checkpoint: %d", got)
	}

	m.SetArchiveSchedule(true, "00:00")
	late := tomorrow.Add(time.Hour)
	m.saveArchiveIfDue(late)
	if got := m.ArchiveStatus().SavedAtMs; got != late.UnixMilli() {
		t.Fatalf("missed same-day schedule was not saved when monitoring resumed: %d", got)
	}

	reopened := NewWith(engine.New(pricing.Bundled, loc), nil, nil)
	reopened.LoadHistory(m.HistoryPath)
	reopened.SetArchiveSchedule(true, "00:00")
	reopened.saveArchiveIfDue(late.Add(time.Hour))
	if got := reopened.ArchiveStatus().SavedAtMs; got != late.UnixMilli() {
		t.Fatalf("restart repeated successful daily write: %d", got)
	}
}
