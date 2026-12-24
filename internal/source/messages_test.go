package source

import (
	"fmt"
	"testing"

	"github.com/daemonx666/code-speed/internal/usage"
)

type sent struct {
	Sink
	got []usage.Message
}

func (s *sent) Response(usage.Response) {}
func (s *sent) Quota(usage.Quota)       {}
func (s *sent) Message(m usage.Message) { s.got = append(s.got, m) }
func (s *sent) keys() (out []string) {
	for _, m := range s.got {
		out = append(out, m.Key)
	}
	return out
}

func TestClaudeCountsWhatTheUserSent(t *testing.T) {
	line := func(id, extra, content string) string {
		return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":"2026-12-24T01:00:00Z","cwd":"/w/acme"%s,"message":{"role":"user","content":%s}}`, id, extra, content)
	}
	human := `,"origin":{"kind":"human"}`
	s := &sent{}
	p := newClaude("/logs/a.jsonl", NewDedup(), s)
	for _, l := range []string{
		line("yes1", human, `"fix the bug"`),
		line("yes2", "", `[{"type":"text","text":"and this"}]`), // older logs say no origin
		line("yes3", human, `[{"type":"image","source":{}}]`),
		line("yes4", human, `[{"type":"text","text":"<system-reminder id=1>x</system-reminder id=1>\nplease"}]`),
		line("yes5", human, `"<div> is not closed"`),
		line("no1", "", `[{"type":"tool_result","content":"ok"},{"type":"text","text":"more"}]`),
		line("no2", `,"isMeta":true`, `"caveat"`),
		line("no3", `,"isCompactSummary":true`, `"This session is being continued"`),
		line("no4", `,"isSidechain":true`, `"do a part"`),
		line("no5", `,"origin":{"kind":"task-notification"}`, `"<task-notification>done"`),
		line("no6", "", `"[Request interrupted by user]"`),
		line("no7", "", `"<command-name>/clear</command-name>"`),
		line("no8", human, `"<bash-input>ls</bash-input>"`),
		line("no9", "", `"<system-reminder>only this</system-reminder>"`),
		line("no10", `,"entrypoint":"sdk-cli"`, `"a script's prompt"`),
	} {
		p.Line([]byte(l))
	}
	if got := fmt.Sprint(s.keys()); got != "[yes1 yes2 yes3 yes4 yes5]" {
		t.Fatalf("counted %s", got)
	}
	if m := s.got[0]; m.Source != usage.ClaudeCode || m.Project != "acme" || m.AtMs == 0 {
		t.Fatalf("%+v", m)
	}
	sub := &sent{}
	newClaude("/logs/x/subagents/agent-1.jsonl", NewDedup(), sub).Line([]byte(line("a", "", `"do a part"`)))
	if len(sub.got) != 0 {
		t.Fatal("counted a sub-agent's task")
	}
}

func TestCodexCountsWhatTheUserSent(t *testing.T) {
	run := func(meta string, says ...string) []string {
		s := &sent{}
		p := newCodex("/logs/r.jsonl", NewDedup(), s)
		p.Line([]byte(`{"timestamp":"2026-12-24T01:00:00Z","type":"session_meta","payload":{"id":"t1","cwd":"/w/acme",` + meta + `}}`))
		for i, text := range says {
			p.Line([]byte(fmt.Sprintf(`{"timestamp":"2026-12-24T01:0%d:00Z","type":"response_item","payload":{"type":"message","role":"user","id":"m%d","content":[{"type":"input_text","text":%q}]}}`, i+1, i, text)))
			p.Line([]byte(fmt.Sprintf(`{"timestamp":"2026-12-24T01:0%d:00Z","type":"event_msg","payload":{"type":"user_message","message":%q}}`, i+1, text)))
		}
		return s.keys()
	}
	says := []string{"# AGENTS.md instructions for /w", "<environment_context>x", "fix it", "<send_user_message_question_reply>yes", "<turn_aborted>", "# Plan\ndo this"}
	if got := fmt.Sprint(run(`"source":"vscode"`, says...)); got != "[m2 m3 m5]" {
		t.Fatalf("counted %s", got)
	}
	if got := run(`"source":{"subagent":"review"}`, says...); len(got) != 0 {
		t.Fatalf("a sub-agent's: %v", got)
	}
	if got := run(`"source":"exec"`, says...); len(got) != 0 {
		t.Fatalf("codex exec: %v", got)
	}
}
