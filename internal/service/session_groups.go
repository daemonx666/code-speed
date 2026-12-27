package service

import (
	"cmp"
	"slices"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/monitor"
	"github.com/daemonx666/code-speed/internal/usage"
)

type sessionSearchIndex struct {
	monitor *monitor.Monitor
	states  []usage.AgentState
}

func (s *Service) sessionStates(m *monitor.Monitor) []usage.AgentState {
	s.mu.Lock()
	cached := s.sessionSearchIndex
	s.mu.Unlock()
	if cached != nil && cached.monitor == m {
		return append(slices.Clone(cached.states), m.Engine.SessionStates()...)
	}
	return m.Engine.SessionStates()
}

func sessionStatesByAgent(list []usage.AgentState) map[string]usage.AgentState {
	out := make(map[string]usage.AgentState, len(list))
	for _, state := range list {
		out[state.Agent] = state
	}
	return out
}

func sessionStateList(byAgent map[string]usage.AgentState) []usage.AgentState {
	out := make([]usage.AgentState, 0, len(byAgent))
	for _, state := range byAgent {
		out = append(out, state)
	}
	return out
}

func requestsOnce(rows []engine.Request, seen map[string]bool) []engine.Request {
	out := make([]engine.Request, 0, len(rows))
	for _, r := range rows {
		if r.Key != "" {
			if seen[r.Key] {
				continue
			}
			seen[r.Key] = true
		}
		out = append(out, r)
	}
	return out
}

// summarizeWithIdentity keeps the chosen session's display metadata while
// recomputing its numerical totals for a set of unique requests.
func summarizeWithIdentity(session engine.Session, rq []engine.Request) engine.Session {
	st := usage.AgentState{Agent: session.Agent, Source: session.Source, Project: session.Project,
		Model: session.Model, Phase: session.Phase, Subagent: session.Subagent,
		LastLineMs: session.LastMs, Context: session.Context, ContextWindow: session.ContextWindow}
	out := summarize(session.Agent, st, rq)
	out.Model = session.Model
	if session.FirstMs > 0 && (out.FirstMs == 0 || session.FirstMs < out.FirstMs) {
		out.FirstMs = session.FirstMs
	}
	return out
}

// rollupSession takes one copy of a request per family. The parent's own
// request wins if it appears in a child log too.
func rollupSession(main SessionDetail, children []SessionDetail) SessionDetail {
	if len(children) == 0 {
		return main
	}
	slices.SortFunc(children, func(a, b SessionDetail) int {
		return cmp.Or(cmp.Compare(b.Session.LastMs, a.Session.LastMs), cmp.Compare(a.Session.Agent, b.Session.Agent))
	})
	seen := map[string]bool{}
	main.Requests = requestsOnce(main.Requests, seen)
	for _, member := range children {
		if !member.Session.Subagent {
			main.Requests = append(main.Requests, requestsOnce(member.Requests, seen)...)
			main.Session.LastMs = max(main.Session.LastMs, member.Session.LastMs)
			if member.Session.FirstMs > 0 && (main.Session.FirstMs == 0 || member.Session.FirstMs < main.Session.FirstMs) {
				main.Session.FirstMs = member.Session.FirstMs
			}
		}
	}
	slices.SortStableFunc(main.Requests, func(a, b engine.Request) int {
		return cmp.Or(cmp.Compare(a.EndMs, b.EndMs), cmp.Compare(a.Key, b.Key))
	})
	all := slices.Clone(main.Requests)
	meta := main.Session
	for _, child := range children {
		if !child.Session.Subagent {
			continue // another physical log of the main session
		}
		rows := requestsOnce(child.Requests, seen)
		if len(rows) == 0 {
			continue
		}
		main.Children = append(main.Children, SessionChild{Session: summarizeWithIdentity(child.Session, rows), Requests: rows})
		all = append(all, rows...)
		meta.LastMs = max(meta.LastMs, child.Session.LastMs)
		if child.Session.FirstMs > 0 && (meta.FirstMs == 0 || child.Session.FirstMs < meta.FirstMs) {
			meta.FirstMs = child.Session.FirstMs
		}
	}
	main.Session = summarizeWithIdentity(meta, all)
	return main
}
