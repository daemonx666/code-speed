package service

import (
	"context"
	"errors"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/monitor"
)

const diagnosisCacheTTL = 5 * time.Minute

type pricingDiagnosisCache struct {
	monitor    *monitor.Monitor
	revision   uint64
	span       engine.DiagnosisRange
	months     int
	computedAt time.Time
	counts     engine.PricingCounts
}

func validDiagnosisDates(span engine.DiagnosisRange, now time.Time) bool {
	_, fromErr := time.Parse(time.DateOnly, span.From)
	_, throughErr := time.Parse(time.DateOnly, span.Through)
	return fromErr == nil && throughErr == nil && span.From <= span.Through && span.Through <= now.Format(time.DateOnly)
}

// PricingDiagnosis counts the visible requests using the same classifications
// as the review. It has no effect on a pending history update.
func (s *Service) PricingDiagnosis(ctx context.Context, months int, span engine.DiagnosisRange) (engine.PricingCounts, error) {
	var counts engine.PricingCounts
	if months < 1 || months > 12 {
		return counts, ErrRepriceMonths
	}
	now := time.Now()
	if !validDiagnosisDates(span, now) {
		return counts, ErrDiagnosisDates
	}
	s.mu.Lock()
	m, ready := s.mon, s.ready.Load()
	s.mu.Unlock()
	if !ready {
		return counts, errors.New("history is still loading")
	}

	today := now.Format(time.DateOnly)
	if span.From < today {
		archived := span
		archived.Through = min(span.Through, now.AddDate(0, 0, -1).Format(time.DateOnly))
		var err error
		counts, err = s.archivedPricingDiagnosis(ctx, m, now, months, archived)
		if err != nil {
			return engine.PricingCounts{}, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mon != m {
		return engine.PricingCounts{}, engine.ErrStaleReprice
	}
	if span.Through == today {
		live := m.Engine.TodayPricingCounts(now)
		counts.Missing += live.Missing
		counts.NoPublicRate += live.NoPublicRate
	}
	return counts, nil
}

func (s *Service) archivedPricingDiagnosis(ctx context.Context, m *monitor.Monitor, now time.Time, months int, span engine.DiagnosisRange) (engine.PricingCounts, error) {
	s.diagnosisMu.Lock()
	defer s.diagnosisMu.Unlock()
	if err := ctx.Err(); err != nil {
		return engine.PricingCounts{}, err
	}
	revision := m.Engine.PricingArchiveRevision()
	cached := s.diagnosis
	if cached.monitor == m && cached.revision == revision && cached.span == span &&
		cached.months == months && time.Since(cached.computedAt) < diagnosisCacheTTL {
		return cached.counts, nil
	}

	replay, since, sources := m.Engine.DiagnosisReplay(now, months, span)
	if len(sources) > 0 {
		if err := m.ReplayHistory(ctx, replay, sources, since, now); err != nil {
			return engine.PricingCounts{}, err
		}
	}
	counts := engine.CountPricingIssues(m.Engine.PreviewReprice(replay, since, now, span).Preview.Unpriced)
	if m.Engine.PricingArchiveRevision() != revision {
		return engine.PricingCounts{}, engine.ErrStaleReprice
	}
	s.diagnosis = pricingDiagnosisCache{
		monitor: m, revision: revision, span: span, months: months,
		computedAt: time.Now(), counts: counts,
	}
	return counts, nil
}
