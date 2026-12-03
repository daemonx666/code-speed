package service

import (
	"strings"

	"github.com/tidwall/gjson"

	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

type SessionMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
	Ms   int64  `json:"ms,omitzero"`
}

type sessionLog struct {
	src          usage.Source
	query        sessionQuery
	detail       SessionDetail
	cwd          string
	first, last  int64
	recognized   bool
	inRange      bool
	modelMatch   bool
	keywordMatch bool

	conversation bool
	hasText      bool
	messages     []SessionMessage
	lastWasEvent bool
	claudeSeen   map[string]map[string]bool
}

func (l *sessionLog) activity(ms int64) {
	if ms <= 0 {
		return
	}
	if l.first == 0 || ms < l.first {
		l.first = ms
	}
	l.last = max(l.last, ms)
	l.inRange = l.inRange || l.query.includes(ms)
}

func (l *sessionLog) matchModel(model string) {
	if model == "" {
		return
	}
	model = filterTerm(model)
	l.modelMatch = l.modelMatch || strings.Contains(model, l.query.model)
	l.keywordMatch = l.keywordMatch || strings.Contains(model, l.query.keyword)
}

func (l *sessionLog) matches() bool {
	session := l.detail.Session
	project := filterTerm(session.Project)
	path := filterTerm(l.cwd)
	projectMatch := strings.Contains(project, l.query.project) || strings.Contains(path, l.query.project)
	keywordMatch := l.keywordMatch || strings.Contains(project, l.query.keyword) || strings.Contains(path, l.query.keyword)
	return l.inRange && projectMatch && (l.query.model == "" || l.modelMatch) && keywordMatch
}

func (l *sessionLog) line(b []byte) {
	kind := gjson.GetBytes(b, "type").Str
	if l.src == usage.Codex {
		switch kind {
		case "session_meta", "turn_context":
		case "event_msg":
			switch gjson.GetBytes(b, "payload.type").Str {
			case "user_message", "agent_message":
			default:
				return
			}
		case "response_item":
			if gjson.GetBytes(b, "payload.type").Str != "message" {
				return
			}
		default:
			return
		}
		row := gjson.ParseBytes(b)
		ms, _ := source.ParseTime(row.Get("timestamp").Str)
		p := row.Get("payload")
		switch kind {
		case "session_meta", "turn_context":
			l.recognized = l.recognized || p.Get("id").Str != "" || p.Get("cwd").Str != ""
			if cwd := p.Get("cwd").Str; cwd != "" {
				l.cwd = cwd
			}
			l.activity(ms)
			l.matchModel(p.Get("model").Str)
		case "event_msg":
			switch p.Get("type").Str {
			case "user_message":
				l.message("user", p.Get("message").Str, ms, "", true)
			case "agent_message":
				l.message("assistant", p.Get("message").Str, ms, "", true)
			}
		case "response_item":
			switch p.Get("role").Str {
			case "user":
				kinds := p.Get("internal_chat_message_metadata_passthrough.content_item_kinds").Array()
				l.message("user", conversationText(p.Get("content"), "input_text", kinds), ms, "", false)
			case "assistant":
				l.message("assistant", conversationText(p.Get("content"), "output_text", nil), ms, "", false)
			}
		}
		return
	}
	switch kind {
	case "user", "assistant":
		row := gjson.ParseBytes(b)
		ms, _ := source.ParseTime(row.Get("timestamp").Str)
		if row.Get("isMeta").Bool() {
			return
		}
		m := row.Get("message")
		if m.Get("model").Str == "<synthetic>" {
			return
		}
		if cwd := row.Get("cwd").Str; cwd != "" {
			l.cwd, l.recognized = cwd, true
		}
		l.matchModel(m.Get("model").Str)
		l.message(kind, conversationText(m.Get("content"), "text", nil), ms, m.Get("id").Str, false)
	}
}

func conversationText(content gjson.Result, kind string, kinds []gjson.Result) string {
	if content.Type == gjson.String {
		return content.Str
	}
	var parts []string
	for i, item := range content.Array() {
		if item.Get("type").Str != kind || (i < len(kinds) && kinds[i].Str != "user.text") {
			continue
		}
		text := item.Get("text").Str
		if kind == "input_text" {
			prefix := strings.TrimSpace(text)
			if strings.HasPrefix(prefix, "# AGENTS.md instructions") || strings.HasPrefix(prefix, "<environment_context>") {
				continue
			}
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n\n")
}

func (l *sessionLog) message(role, text string, ms int64, id string, event bool) {
	if strings.TrimSpace(text) == "" {
		return
	}
	l.recognized, l.hasText = true, true
	l.activity(ms)
	if l.query.keyword != "" && !l.keywordMatch {
		l.keywordMatch = strings.Contains(filterTerm(text), l.query.keyword)
	}
	if !l.conversation {
		return
	}
	if id != "" && l.src == usage.ClaudeCode {
		if l.claudeSeen == nil {
			l.claudeSeen = map[string]map[string]bool{}
		}
		if l.claudeSeen[id] == nil {
			l.claudeSeen[id] = map[string]bool{}
		}
		if l.claudeSeen[id][text] {
			return
		}
		l.claudeSeen[id][text] = true
	}
	m := SessionMessage{Role: role, Text: text, Ms: ms}
	if len(l.messages) > 0 && event != l.lastWasEvent {
		previous := l.messages[len(l.messages)-1]
		// Older Codex logs record the same visible message in two forms.
		if previous.Role == role && previous.Text == text {
			return
		}
	}
	l.lastWasEvent = event
	l.messages = append(l.messages, m)
}
