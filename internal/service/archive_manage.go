package service

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/monitor"
)

type ArchiveManagement struct {
	engine.ArchiveSummary
	RetentionStatus monitor.ArchiveRetentionStatus `json:"retentionStatus"`
}

type ArchiveCleanupReview struct {
	engine.ArchiveCleanupSummary
	ID string `json:"id,omitempty"`
}

type pendingArchiveCleanup struct {
	monitor *monitor.Monitor
	plan    *engine.ArchiveCleanupPlan
	id      string
	expires time.Time
}

func (s *Service) ArchiveManagement() (ArchiveManagement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready.Load() {
		return ArchiveManagement{}, ErrArchiveLoading
	}
	summary, retention, err := s.mon.ArchiveSummary(time.Now())
	return ArchiveManagement{ArchiveSummary: summary, RetentionStatus: retention}, err
}

func (s *Service) PreviewArchiveCleanup(filter engine.ArchiveCleanupFilter) (ArchiveCleanupReview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.archiveCleanup = nil
	if !s.ready.Load() {
		return ArchiveCleanupReview{}, ErrArchiveLoading
	}
	now := time.Now()
	plan, err := s.mon.PreviewArchiveCleanup(filter, now)
	if err != nil {
		return ArchiveCleanupReview{}, err
	}
	review := ArchiveCleanupReview{ArchiveCleanupSummary: plan.Summary()}
	if review.Days != 0 {
		review.ID = rand.Text()
		s.archiveCleanup = &pendingArchiveCleanup{s.mon, plan, review.ID, now.Add(15 * time.Minute)}
	}
	return review, nil
}

func (s *Service) ConfirmArchiveCleanup(ctx context.Context, id string) (engine.ArchiveCleanupResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, now := s.archiveCleanup, time.Now()
	if r == nil || id != r.id || r.monitor != s.mon || !now.Before(r.expires) {
		return engine.ArchiveCleanupResult{}, engine.ErrStaleArchive
	}
	result, err := s.mon.ApplyArchiveCleanup(ctx, r.plan, now)
	if err == nil {
		s.archiveCleanup = nil
		s.signalICloud()
	}
	return result, err
}
