package engine

import (
	"sort"

	"github.com/daemonx666/code-speed/internal/usage"
)

type sessionIdentity struct {
	source usage.Source
	id     string
}

// SessionGroups resolves explicit parent links within each source. Physical log
// aliases use a deterministic representative while retaining their request keys.
type SessionGroups struct {
	states     map[string]usage.AgentState
	identities map[sessionIdentity]string
	roots      map[string]string
	members    map[string][]string
}

func NewSessionGroups(states []usage.AgentState) *SessionGroups {
	g := &SessionGroups{states: map[string]usage.AgentState{}, identities: map[sessionIdentity]string{}, roots: map[string]string{}, members: map[string][]string{}}
	for _, st := range states {
		if st.Agent == "" {
			continue
		}
		if previous, ok := g.states[st.Agent]; !ok || st.LastLineMs > previous.LastLineMs {
			g.states[st.Agent] = st
		}
	}
	for agent, st := range g.states {
		id := st.SessionID
		if id == "" {
			id = agent
		}
		key := sessionIdentity{st.Source, id}
		if previous := g.identities[key]; previous == "" || agent < previous {
			g.identities[key] = agent
		}
	}
	for agent := range g.states {
		root, ok := g.resolve(agent)
		if ok && root != agent {
			g.members[root] = append(g.members[root], agent)
		}
	}
	for root := range g.members {
		sort.Strings(g.members[root])
	}
	return g
}

func (g *SessionGroups) resolve(agent string) (string, bool) {
	if root, known := g.roots[agent]; known {
		return root, root != ""
	}
	path := []string{}
	seen := map[string]bool{}
	current, root := agent, ""
	for {
		if resolved, ok := g.roots[current]; ok {
			root = resolved
			break
		}
		if seen[current] {
			break
		}
		seen[current] = true
		path = append(path, current)
		st, ok := g.states[current]
		if !ok {
			break
		}
		id := st.SessionID
		if id == "" {
			id = current
		}
		canonical := g.identities[sessionIdentity{st.Source, id}]
		if canonical != current {
			current = canonical
			continue
		}
		if st.ParentSessionID == "" {
			if !st.Subagent {
				root = current
			}
			break
		}
		parent := g.identities[sessionIdentity{st.Source, st.ParentSessionID}]
		if parent == "" {
			break
		}
		current = parent
	}
	for _, item := range path {
		g.roots[item] = root
	}
	return root, root != ""
}

func (g *SessionGroups) Root(agent string) (string, bool) {
	if root, known := g.roots[agent]; known {
		return root, root != ""
	}
	return agent, agent != ""
}

// Members lists descendant physical logs, including aliases of child logs.
func (g *SessionGroups) Members(root string) []string {
	var out []string
	for _, agent := range g.members[root] {
		st := g.states[agent]
		if st.Subagent || st.ParentSessionID != "" {
			out = append(out, agent)
		}
	}
	return out
}

// Aliases lists other physical logs of the main session itself.
func (g *SessionGroups) Aliases(root string) []string {
	var out []string
	for _, agent := range g.members[root] {
		st := g.states[agent]
		if !st.Subagent && st.ParentSessionID == "" {
			out = append(out, agent)
		}
	}
	return out
}

func (e *Engine) sessionStatesLocked() []usage.AgentState {
	out := make([]usage.AgentState, 0, len(e.sessionStates))
	for agent, saved := range e.sessionStates {
		if live, ok := e.agents[agent]; ok {
			saved = live
		} else {
			saved.Phase, saved.InFlightMs = usage.Idle, 0
			saved.Context, saved.ContextWindow = 0, 0
		}
		out = append(out, saved)
	}
	return out
}

func (e *Engine) SessionStates() []usage.AgentState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessionStatesLocked()
}

// Retain a week of links and every ancestor needed by requests still held in
// memory. This keeps resumed children attached after live states expire.
func (e *Engine) pruneSessionStates(nowMs int64) {
	if len(e.sessionStates) == 0 {
		return
	}
	keep := map[string]bool{}
	for agent, st := range e.sessionStates {
		if st.LastLineMs >= nowMs-7*24*3600_000 {
			keep[agent] = true
		}
	}
	for _, en := range e.known {
		keep[en.r.Agent] = true
	}
	identities := map[sessionIdentity][]string{}
	for agent, st := range e.sessionStates {
		id := st.SessionID
		if id == "" {
			id = agent
		}
		key := sessionIdentity{st.Source, id}
		identities[key] = append(identities[key], agent)
	}
	queue := make([]string, 0, len(keep))
	for agent := range keep {
		queue = append(queue, agent)
	}
	for len(queue) > 0 {
		agent := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		st := e.sessionStates[agent]
		if st.ParentSessionID == "" {
			continue
		}
		for _, parent := range identities[sessionIdentity{st.Source, st.ParentSessionID}] {
			if !keep[parent] {
				keep[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	for agent := range e.sessionStates {
		if !keep[agent] {
			delete(e.sessionStates, agent)
		}
	}
}
