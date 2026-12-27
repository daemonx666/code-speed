package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

type SessionMessage struct {
	Anchor string `json:"anchor"`
	Role   string `json:"role"`
	Text   string `json:"text"`
	Ms     int64  `json:"ms,omitzero"`
}

type sessionLog struct {
	src          usage.Source
	query        sessionQuery
	detail       SessionDetail
	state        usage.AgentState
	cwd          string
	first, last  int64
	recognized   bool
	inRange      bool
	modelMatch   bool
	keywordMatch bool

	conversation bool
	hasText      bool
	messages     []SessionMessage
	lastMessage  SessionMessage
	lastWasEvent bool
	lineNumber   int
	claudeSeen   map[string]map[[sha256.Size]byte]bool
	hits         []SessionMessageHit
	moreHits     bool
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
	if !projectMatch || (l.query.model != "" && !l.modelMatch) {
		return false
	}
	if l.query.messages {
		return len(l.hits) > 0
	}
	keywordMatch := l.keywordMatch || strings.Contains(project, l.query.keyword) || strings.Contains(path, l.query.keyword)
	return l.inRange && keywordMatch
}

func (l *sessionLog) line(b []byte) {
	l.lineNumber++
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
	if !l.query.messages && l.query.keyword != "" && !l.keywordMatch {
		l.keywordMatch = strings.Contains(strings.ToLower(text), l.query.keyword)
	}
	if !l.conversation && !l.query.messages {
		return
	}
	if id != "" && l.src == usage.ClaudeCode {
		if l.claudeSeen == nil {
			l.claudeSeen = map[string]map[[sha256.Size]byte]bool{}
		}
		if l.claudeSeen[id] == nil {
			l.claudeSeen[id] = map[[sha256.Size]byte]bool{}
		}
		digest := sha256.Sum256([]byte(text))
		if l.claudeSeen[id][digest] {
			return
		}
		l.claudeSeen[id][digest] = true
	}
	// Older Codex logs record the same visible message in two forms.
	previous := l.lastMessage
	if event != l.lastWasEvent && previous.Role == role && previous.Text == text {
		return
	}
	m := SessionMessage{Role: role, Text: text, Ms: ms}
	l.lastMessage, l.lastWasEvent = m, event
	if l.conversation {
		m.Anchor = messageAnchor(l.lineNumber, role, text, ms)
		l.messages = append(l.messages, m)
	}
	if l.query.messages {
		l.collectHit(role, text, ms)
	}
}

func messageAnchor(line int, role, text string, ms int64) string {
	digest := sha256.Sum256([]byte(role + "\x00" + strconv.FormatInt(ms, 10) + "\x00" + text))
	return strconv.Itoa(line) + "-" + hex.EncodeToString(digest[:8])
}
