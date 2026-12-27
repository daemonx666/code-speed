package source

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexExplicitSessionParent(t *testing.T) {
	for _, test := range []struct {
		name, metadata, parent string
		subagent               bool
	}{
		{"spawn", `"source":{"subagent":{"thread_spawn":{"parent_thread_id":"root"}}}`, "root", true},
		{"direct", `"thread_source":"subagent","parent_thread_id":"root","source":"cli"`, "root", true},
		{"ordinary fork", `"source":"cli","forked_from_id":"root"`, "", false},
		{"unresolved subagent", `"source":{"subagent":"review"}`, "", true},
		{"self", `"source":{"subagent":{"thread_spawn":{"parent_thread_id":"child"}}}`, "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := newCodex("/child.jsonl", NewDedup(), newSink())
			feed(p, `{"type":"session_meta","timestamp":"2026-11-14T09:00:00Z","payload":{"id":"child",`+test.metadata+`}}`)
			st := p.State()
			if st.SessionID != "child" || st.ParentSessionID != test.parent || st.Subagent != test.subagent || st.Agent != "/child.jsonl" {
				t.Fatalf("session metadata: %+v", st)
			}
			// Copied ancestor metadata must not replace a child's identity.
			feed(p, `{"type":"session_meta","timestamp":"2026-11-14T08:00:00Z","payload":{"id":"root","source":"cli"}}`)
			if after := p.State(); after.SessionID != st.SessionID || after.ParentSessionID != st.ParentSessionID {
				t.Fatalf("copied history replaced parent metadata: %+v", after)
			}
			data, err := json.Marshal(st)
			if err != nil || strings.Contains(string(data), "SessionID") || strings.Contains(string(data), "root") {
				t.Fatalf("internal session metadata serialized: %s, %v", data, err)
			}
		})
	}
}

func TestClaudeSessionParentUsesSessionDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "projects", "example")
	main := filepath.Join(root, "main.jsonl")
	child := filepath.Join(root, "main", "subagents", "agent-review.jsonl")
	ordinary := filepath.Join(root, "another.jsonl")
	for _, test := range []struct {
		path, parent string
		subagent     bool
	}{
		{main, "", false},
		{child, main, true},
		{ordinary, "", false},
		{"relative/subagents/agent.jsonl", "", true},
	} {
		p := newClaude(test.path, NewDedup(), newSink())
		st := p.State()
		if st.Agent != test.path || st.ParentSessionID != test.parent || st.Subagent != test.subagent {
			t.Fatalf("session metadata: %+v", st)
		}
		if filepath.IsAbs(test.path) && st.SessionID != test.path {
			t.Fatalf("unstable session identity: %+v", st)
		}
	}
	p := newClaude(ordinary, NewDedup(), newSink())
	feed(p, `{"type":"user","timestamp":"2026-11-14T09:00:00Z","isSidechain":true,"parentUuid":"message-only","sessionId":"main","message":{"content":"delegated"}}`)
	if st := p.State(); !st.Subagent || st.ParentSessionID != "" {
		t.Fatalf("message ancestry became a session parent: %+v", st)
	}
}
