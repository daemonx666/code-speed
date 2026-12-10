package service

import (
	"context"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/monitor"
)

type costDayCache struct {
	monitor  *monitor.Monitor
	date     string
	hour     int
	revision uint64
	readAt   time.Time
	baseline engine.CostDayBaseline
}

// AttributionPeriod keeps the attribution and headline on the same snapshot.
func (s *Service) AttributionPeriod(ctx context.Context, period, focus string) engine.PeriodView {
	now := time.Now()
	m := s.Monitor()
	var baseline engine.CostDayBaseline
	if period == engine.PeriodDay {
		baseline = s.costDayBaseline(ctx, m, now)
		if active := s.Monitor(); m != active {
			m, baseline = active, engine.CostDayBaseline{}
		}
	}
	return m.Engine.PeriodWithAttribution(now.UnixMilli(), period, baseline, focus)
}

func (s *Service) costDayBaseline(ctx context.Context, m *monitor.Monitor, now time.Time) engine.CostDayBaseline {
	s.costDayMu.Lock()
	defer s.costDayMu.Unlock()
	if ctx.Err() != nil {
		return engine.CostDayBaseline{}
	}
	revision := m.Engine.PricingArchiveRevision()
	date := now.Format(time.DateOnly)
	cached := s.costDay
	if cached.monitor == m && cached.date == date && cached.hour == now.Hour() &&
		cached.revision == revision && time.Since(cached.readAt) < 5*time.Minute {
		return cached.baseline
	}

	replay, since, sources := m.Engine.CostDayReplay(now.UnixMilli())
	if len(sources) != 0 {
		if err := m.ReplayHistory(ctx, replay, sources, since, now); err != nil {
			return engine.CostDayBaseline{}
		}
	}
	baseline := m.Engine.BuildCostDayBaseline(now.UnixMilli(), replay)
	s.costDay = costDayCache{monitor: m, date: date, hour: now.Hour(), revision: revision, readAt: time.Now(), baseline: baseline}
	return baseline
}
