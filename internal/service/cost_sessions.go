package service

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

var ErrCostSessionQuery = errors.New("invalid cost session query")

type CostSessionQuery struct {
	Period    string       `json:"period"`
	Dimension string       `json:"dimension"`
	Name      string       `json:"name"`
	Source    usage.Source `json:"source"`
	Before    bool         `json:"before"`
}

// CostSessions ranks session costs for requests in the selected attribution
// bucket. It returns request detail so opening a result keeps those filters.
func (s *Service) CostSessions(ctx context.Context, q CostSessionQuery) ([]SessionDetail, error) {
	if _, ok := source.Lookup(q.Source); !ok ||
		(q.Dimension != "source" && q.Dimension != "model" && q.Dimension != "project") ||
		(q.Period != engine.PeriodDay && q.Period != engine.PeriodWeek &&
			q.Period != engine.PeriodMonth && q.Period != engine.PeriodYear) {
		return nil, ErrCostSessionQuery
	}
	now := time.Now()
	m := s.Monitor()
	current := m.Engine.Period(now.UnixMilli(), q.Period)
	from, to := current.From, current.To
	filter := engine.CostSessionFilter{Source: q.Source, Dimension: q.Dimension, Name: q.Name}
	if q.Before {
		from, to = current.Prev.From, current.Prev.To
		if q.Period == engine.PeriodDay {
			filter.ThroughHour = new(now.Hour())
		}
	}
	filter.From, _ = time.ParseInLocation(time.DateOnly, from, now.Location())
	last, _ := time.ParseInLocation(time.DateOnly, to, now.Location())
	filter.Until = last.AddDate(0, 0, 1)

	sources := map[usage.Source]bool{q.Source: true}
	replay := engine.New(m.Engine.Prices(), now.Location())
	until := now
	if filter.Until.Before(until) {
		until = filter.Until
	}
	if err := m.ReplaySessionHistory(ctx, replay, sources, filter.From, until); err != nil {
		return nil, err
	}

	responses := replay.CostSessionResponses(filter)
	maps.Copy(responses, m.Engine.CostSessionResponses(filter))
	grouped := map[string][]engine.Request{}
	states := map[string]usage.AgentState{}
	for _, r := range responses {
		grouped[r.Agent] = append(grouped[r.Agent], engine.RequestOf(r, replay.Prices()))
		if st := states[r.Agent]; r.EndMs >= st.LastLineMs {
			states[r.Agent] = usage.AgentState{Source: r.Source, Project: r.Project, Model: r.Model, LastLineMs: r.EndMs}
		}
	}
	out := make([]SessionDetail, 0, len(grouped))
	for id, requests := range grouped {
		slices.SortFunc(requests, func(a, b engine.Request) int {
			return cmp.Or(cmp.Compare(a.EndMs, b.EndMs), cmp.Compare(a.Key, b.Key))
		})
		session := summarize(id, states[id], requests)
		if session.CostMicro > 0 {
			out = append(out, SessionDetail{Session: session, Requests: requests, From: "attribution"})
		}
	}
	slices.SortFunc(out, func(a, b SessionDetail) int {
		return cmp.Or(cmp.Compare(b.Session.CostMicro, a.Session.CostMicro),
			cmp.Compare(b.Session.LastMs, a.Session.LastMs), cmp.Compare(a.Session.Agent, b.Session.Agent))
	})
	return out[:min(8, len(out))], ctx.Err()
}
