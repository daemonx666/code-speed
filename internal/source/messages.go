package source

import (
	"regexp"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/daemonx666/code-speed/internal/usage"
)

// ReportMessage tells a sink that counts them of a message the user sent.
func ReportMessage(sink Sink, m usage.Message) {
	if s, ok := sink.(interface{ Message(usage.Message) }); ok {
		s.Message(m)
	}
}

var systemReminder = regexp.MustCompile(`(?s)<system-reminder.*?</system-reminder[^>]*>`)

// what Claude Code writes as the user's without the user having said it to
// the model: commands and their output, notices, other sessions' messages
var claudeNotTyped = []string{"<command-", "<local-command-", "<bash-", "<task-notification", "[Request interrupted",
	"<ci-monitor-event", "<side-sessions-event", "[SYSTEM NOTIFICATION", "Another Claude session", "This session is being continued"}

// claudeTyped reports whether a "user" line of a transcript is a message
// the user sent: tool results, notices, summaries and scripted runs are
// user lines too.
func claudeTyped(l *claudeLine) bool {
	if l.NotTyped || l.IsSidechain || l.Origin != "" && l.Origin != "human" ||
		strings.HasPrefix(l.Entrypoint, "sdk") { // claude -p and the SDK: a program's prompts
		return false
	}
	content := l.userSays
	typed := func(text string) bool {
		text = strings.TrimSpace(systemReminder.ReplaceAllString(text, ""))
		return text != "" && !hasAnyPrefixStr(text, claudeNotTyped...)
	}
	if !content.IsArray() {
		return typed(content.Str)
	}
	result, image := false, false
	var text strings.Builder
	content.ForEach(func(_, block gjson.Result) bool {
		switch block.Get("type").Str {
		case "tool_result":
			result = true // an answer to a call, whatever else it holds
			return false
		case "image", "document":
			image = true
		case "text":
			text.WriteString(block.Get("text").Str)
			text.WriteByte(' ')
		}
		return true
	})
	if result {
		return false
	}
	return typed(text.String()) || image && strings.TrimSpace(text.String()) == ""
}

// what Codex puts in the user's role besides the user's messages
var codexNotTyped = []string{"# AGENTS.md instructions", "<environment_context", "<user_instructions", "<INSTRUCTIONS",
	"<turn_aborted", "<subagent_notification", "<user_shell_command", "<skill>"}

// codexTyped reports whether a response_item payload in the user's role is
// a message the user sent.
func codexTyped(payload gjson.Result) bool {
	var text strings.Builder
	image := false
	payload.Get("content").ForEach(func(_, block gjson.Result) bool {
		if strings.Contains(block.Get("type").Str, "image") {
			image = true
		}
		text.WriteString(block.Get("text").Str)
		return true
	})
	t := strings.TrimSpace(text.String())
	return (t != "" || image) && !hasAnyPrefixStr(t, codexNotTyped...)
}
