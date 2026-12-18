package monitor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestArchiveRetentionWorksWithoutScheduledArchive(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	m := NewWith(engine.New(pricing.Bundled, time.UTC), nil, nil)
	m.LoadHistory(filepath.Join(t.TempDir(), "history.json"))
	m.Engine.TrackOpenUsage(now)
	m.SetArchiveSchedule(false, "23:55")
	m.Engine.Response(usage.Response{Key: "old", Source: usage.Codex, EndMs: now.AddDate(0, -7, 0).UnixMilli()})
	m.Engine.Response(usage.Response{Key: "boundary", Source: usage.Codex, EndMs: now.AddDate(0, -6, 0).UnixMilli()})
	m.Engine.Response(usage.Response{Key: "today", Source: usage.Codex, EndMs: now.UnixMilli()})
	if err := m.Engine.SaveHistory(m.HistoryPath, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	m.retainArchiveIfDue(t.Context(), now)
	if got := m.Engine.Period(now.UnixMilli(), engine.PeriodAll).Requests; got != 3 {
		t.Fatalf("default retention removed usage: %d requests", got)
	}
	m.SetArchiveRetention(6)
	m.retainArchiveIfDue(t.Context(), now)
	got := m.Engine.Period(now.UnixMilli(), engine.PeriodAll).Requests
	if got != 2 || m.retentionStatus.Backup == "" || m.retentionStatus.Error != "" {
		t.Fatalf("retention result: %d retained requests, %+v", got, m.retentionStatus)
	}
	if _, err := os.Stat(m.retentionStatus.Backup); err != nil {
		t.Fatal(err)
	}
	if m.ArchiveStatus().SavedAtMs != 0 {
		t.Fatal("retention changed the archive timestamp")
	}
}
