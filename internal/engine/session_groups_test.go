package engine

import (
	"reflect"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestSessionGroupsResolveParentsAliasesAndInvalidLinks(t *testing.T) {
	states := []usage.AgentState{
		{Agent: "/root", Source: usage.Codex, SessionID: "root"},
		{Agent: "/root-copy", Source: usage.Codex, SessionID: "root"},
		{Agent: "/child", Source: usage.Codex, SessionID: "child", ParentSessionID: "root", Subagent: true},
		{Agent: "/grandchild", Source: usage.Codex, ParentSessionID: "child", Subagent: true},
		{Agent: "/orphan", Source: usage.Codex, ParentSessionID: "missing", Subagent: true},
		{Agent: "/unlinked", Source: usage.Codex, Subagent: true},
		{Agent: "/a", Source: usage.Codex, SessionID: "a", ParentSessionID: "b", Subagent: true},
		{Agent: "/b", Source: usage.Codex, SessionID: "b", ParentSessionID: "a", Subagent: true},
		{Agent: "/wrong-source", Source: usage.ClaudeCode, ParentSessionID: "root", Subagent: true},
	}
	g := NewSessionGroups(states)
	for _, id := range []string{"/root", "/root-copy", "/child", "/grandchild"} {
		if root, ok := g.Root(id); !ok || root != "/root" {
			t.Fatalf("root of %s = %q, %v", id, root, ok)
		}
	}
	for _, id := range []string{"/orphan", "/unlinked", "/a", "/b", "/wrong-source"} {
		if root, ok := g.Root(id); ok {
			t.Fatalf("invalid parent of %s resolved to %q", id, root)
		}
	}
	if root, ok := g.Root("/legacy"); !ok || root != "/legacy" {
		t.Fatal("legacy session lost")
	}
	if got := g.Members("/root"); !reflect.DeepEqual(got, []string{"/child", "/grandchild"}) {
		t.Fatalf("children: %v", got)
	}
	if got := g.Aliases("/root"); !reflect.DeepEqual(got, []string{"/root-copy"}) {
		t.Fatalf("aliases: %v", got)
	}
}

func TestSessionsRollupRetainsParentAfterLiveStateExpires(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	now := at(14, 12)
	states := []usage.AgentState{
		{Agent: "/parent", Source: usage.Codex, SessionID: "parent", Project: "main", Model: "parent-model", Phase: usage.Generating, Context: 42, LastLineMs: at(1, 12)},
		{Agent: "/child", Source: usage.Codex, SessionID: "child", ParentSessionID: "parent", Subagent: true, LastLineMs: now},
		{Agent: "/grandchild", Source: usage.Codex, ParentSessionID: "child", Subagent: true, LastLineMs: now},
		{Agent: "/orphan", Source: usage.Codex, ParentSessionID: "missing", Subagent: true, LastLineMs: now},
		{Agent: "/unused", Source: usage.Codex, LastLineMs: at(1, 12)},
	}
	for _, st := range states {
		e.Agent(st)
	}
	child := resp("request", "/child", now-2000, now, 100)
	e.Response(child)
	e.Response(child)
	e.Response(resp("grand", "/grandchild", now-1000, now+1, 200))
	e.Response(resp("unresolved", "/orphan", now-1000, now+2, 999))
	e.mu.Lock()
	e.prune(now)
	e.mu.Unlock()
	ss := e.Sessions(at(14, 0))
	if len(ss) != 1 {
		t.Fatalf("sessions: %+v", ss)
	}
	s := ss[0]
	if s.Agent != "/parent" || s.Requests != 2 || s.Output != 300 || s.Model != "parent-model" || s.Project != "main" || s.Context != 0 || s.Phase != usage.Idle {
		t.Fatalf("root aggregate: %+v", s)
	}
	if s.FirstMs != now-2000 || s.LastMs != now+1 {
		t.Fatalf("child times lost: %+v", s)
	}
	if s.CostMicro != e.prices.ResponseCost(child).Micro+e.prices.ResponseCost(resp("grand", "/grandchild", now-1000, now+1, 200)).Micro {
		t.Fatal("cost was duplicated or omitted")
	}
	if _, ok := e.sessionStates["/unused"]; ok {
		t.Fatal("unused old metadata retained")
	}
	requests := e.SessionRequestsFor([]string{"/child", "/grandchild"})
	if len(requests["/child"]) != 1 || len(requests["/grandchild"]) != 1 {
		t.Fatalf("physical request detail changed: %+v", requests)
	}
	if v := e.Period(now, PeriodAll); v.Requests != 3 || v.Output != 1299 {
		t.Fatalf("session grouping modified total usage: %+v", v)
	}
}
