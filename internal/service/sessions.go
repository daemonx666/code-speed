package service

import (
	"context"
	"os"
	"slices"
	"sort"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

// SessionDetail is one session's replies, request by request.
type SessionDetail struct {
	Session    engine.Session   `json:"session"`
	Requests   []engine.Request `json:"requests"`
	Children   []SessionChild   `json:"children,omitempty"`
	Transcript bool             `json:"transcript,omitzero"`
	ProjectDir bool             `json:"projectDir,omitzero"`
	// From says where the requests came from: "log" (the session's log
	// read again, its whole history) or "memory" (what code-speed read
	// since it started, for agents kept in databases)
	From string `json:"from"`
}

// SessionChild keeps the child's own request details separate from the
// parent's rows. Its totals are already included in the parent's summary.
type SessionChild struct {
	Session  engine.Session   `json:"session"`
	Requests []engine.Request `json:"requests"`
}

// collector keeps the responses a parser reports.
type collector struct {
	order []string
	resp  map[string]usage.Response
}

func (c *collector) Response(r usage.Response) {
	if _, ok := c.resp[r.Key]; !ok {
		c.order = append(c.order, r.Key)
	}
	c.resp[r.Key] = r
}
func (c *collector) Quota(usage.Quota)      {}
func (c *collector) Agent(usage.AgentState) {}

// Session reads the selected session and folds resolved descendants into a
// root's totals. Direct message links can still open a resolved child.
func (s *Service) Session(ctx context.Context, agent string) (SessionDetail, bool) {
	m := s.Monitor()
	e := m.Engine
	states := sessionStatesByAgent(s.sessionStates(m))
	rq := e.SessionRequests(agent)
	main, state, ok := s.readSessionDetail(ctx, e, agent, states[agent], rq)
	if !ok {
		return SessionDetail{}, false
	}
	agent = main.Session.Agent
	if state.Agent != "" {
		states[agent] = state
	}
	groups := engine.NewSessionGroups(sessionStateList(states))
	root, resolved := groups.Root(agent)
	if !resolved {
		return SessionDetail{}, false
	}
	if root != agent {
		return main, true
	}
	children := slices.Concat(groups.Aliases(root), groups.Members(root))
	if len(children) == 0 {
		return main, true
	}
	fallback := e.SessionRequestsFor(children)
	details := make([]SessionDetail, 0, len(children))
	for _, id := range children {
		if ctx.Err() != nil {
			return SessionDetail{}, false
		}
		d, _, ok := s.readSessionDetail(ctx, e, id, states[id], fallback[id])
		if ok {
			details = append(details, d)
		}
	}
	return rollupSession(main, details), true
}

func (s *Service) readSessionDetail(ctx context.Context, e *engine.Engine, agent string, st usage.AgentState, mem []engine.Request) (SessionDetail, usage.AgentState, bool) {
	if log, err := s.localSession(ctx, agent, false); err == nil {
		log.detail.ProjectDir = localProjectDir(log.cwd)
		return log.detail, log.state, true
	}
	if st.Agent == "" && len(mem) == 0 {
		return SessionDetail{}, usage.AgentState{}, false
	}
	d := SessionDetail{From: "memory", Requests: mem}
	src := st.Source
	if spec, ok := source.Lookup(src); ok && spec.New != nil && spec.Match != nil && spec.Match(agent) {
		if fi, err := os.Stat(agent); err == nil && fi.Mode().IsRegular() {
			c := &collector{resp: map[string]usage.Response{}}
			dedup := source.NewDedup()
			t := source.NewTail(source.Found{Source: src, Path: agent}, dedup, c)
			if t.Read(dedup, c) == nil && len(c.order) > 0 {
				d.From, d.Requests = "log", nil
				for _, k := range c.order {
					d.Requests = append(d.Requests, engine.RequestOf(c.resp[k], e.Prices()))
				}
			}
		}
	}
	sort.Slice(d.Requests, func(i, j int) bool { return d.Requests[i].EndMs < d.Requests[j].EndMs })
	d.Session = summarize(agent, st, d.Requests)
	return d, st, true
}

// summarize totals a session's requests.
func summarize(agent string, st usage.AgentState, rq []engine.Request) engine.Session {
	s := engine.Session{Agent: agent, Source: st.Source, Label: st.Source.Label(), Project: st.Project, Model: st.Model,
		Subagent: st.Subagent, Phase: st.Phase, LastMs: st.LastLineMs, Context: st.Context, ContextWindow: st.ContextWindow}
	if s.Phase == "" {
		s.Phase = usage.Idle
	}
	for _, q := range rq {
		s.Requests++
		s.Tokens = s.Tokens.Add(q.Tokens)
		if q.Priced {
			s.CostMicro += q.CostMicro
		} else {
			s.Unpriced++
		}
		if q.Speed > 0 {
			s.MeasuredOut += q.Output
			s.MeasuredMs += int64(float64(q.Output) / q.Speed * 1000)
		}
		first := q.EndMs
		if q.StartMs > 0 {
			first = q.StartMs
		}
		if s.FirstMs == 0 || first < s.FirstMs {
			s.FirstMs = first
		}
		s.LastMs = max(s.LastMs, q.EndMs)
		if q.Model != "" {
			s.Model = q.Model
		}
	}
	s.AvgSpeed = s.Agg.AvgSpeed()
	return s
}
