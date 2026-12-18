package monitor

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
)

type ArchiveRetentionStatus struct {
	Error  string `json:"error,omitempty"`
	Backup string `json:"backup,omitempty"`
	AtMs   int64  `json:"atMs,omitempty"`
}

func (m *Monitor) SetArchiveRetention(months int) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if months != m.retentionMonths {
		m.retentionMonths = months
		m.retentionDay = ""
		m.retentionRetry = time.Time{}
		m.retentionStatus = ArchiveRetentionStatus{}
	}
}

func (m *Monitor) ArchiveSummary(now time.Time) (engine.ArchiveSummary, ArchiveRetentionStatus, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	summary, err := m.Engine.ArchiveSummary(m.HistoryPath, now)
	return summary, m.retentionStatus, err
}

func (m *Monitor) PreviewArchiveCleanup(filter engine.ArchiveCleanupFilter, now time.Time) (*engine.ArchiveCleanupPlan, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	return m.Engine.PreviewArchiveCleanup(m.HistoryPath, filter, now)
}

func (m *Monitor) ApplyArchiveCleanup(ctx context.Context, plan *engine.ArchiveCleanupPlan, now time.Time) (engine.ArchiveCleanupResult, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if m.retired {
		return engine.ArchiveCleanupResult{}, engine.ErrStaleArchive
	}
	return m.Engine.ApplyArchiveCleanup(ctx, m.HistoryPath, plan, now)
}

func (m *Monitor) ApplyArchiveRestore(ctx context.Context, plan *engine.ArchiveRestorePlan, now time.Time) (string, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if m.retired {
		return "", engine.ErrStaleArchive
	}
	return m.Engine.ApplyArchiveRestore(ctx, plan, m.HistoryPath, now)
}

func (m *Monitor) retainArchiveIfDue(ctx context.Context, now time.Time) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	day := now.Format(time.DateOnly)
	if ctx.Err() != nil || m.retired || m.HistoryPath == "" || m.retentionMonths == 0 ||
		m.retentionDay == day || now.Before(m.retentionRetry) {
		return
	}
	plan, err := m.Engine.PreviewArchiveCleanup(m.HistoryPath, engine.ArchiveCleanupFilter{Months: m.retentionMonths}, now)
	var result engine.ArchiveCleanupResult
	if err == nil && plan.Summary().Days > 0 {
		result, err = m.Engine.ApplyArchiveCleanup(ctx, m.HistoryPath, plan, now)
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		m.retentionStatus.Error = err.Error()
		m.retentionRetry = now.Add(time.Minute)
		log.Printf("archive retention: %v", err)
		return
	}
	m.retentionDay = day
	m.retentionRetry = time.Time{}
	m.retentionStatus.Error = ""
	if result.Backup != "" {
		m.retentionStatus = ArchiveRetentionStatus{Backup: result.Backup, AtMs: now.UnixMilli()}
		log.Printf("archive retention: pruned %d days through %s, backup: %s", result.Days, result.Through, result.Backup)
	}
}
