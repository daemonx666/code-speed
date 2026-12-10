package service

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/daemonx666/code-speed/internal/usage"
)

const maxSessionMessageHits = 80

// SessionMessageHit identifies a visible message in a configured local log.
type SessionMessageHit struct {
	Agent   string       `json:"agent"`
	Source  usage.Source `json:"source"`
	Project string       `json:"project,omitempty"`
	Anchor  string       `json:"anchor"`
	Role    string       `json:"role"`
	Ms      int64        `json:"ms,omitzero"`
	Before  string       `json:"before,omitempty"`
	Match   string       `json:"match,omitempty"`
	After   string       `json:"after,omitempty"`
	line    int
}

type SessionMessageResults struct {
	Hits      []SessionMessageHit `json:"hits"`
	Truncated bool                `json:"truncated,omitzero"`
}

func newerMessageHit(a, b SessionMessageHit) int {
	return cmp.Or(cmp.Compare(b.Ms, a.Ms), cmp.Compare(a.Agent, b.Agent), cmp.Compare(b.line, a.line))
}

// SearchSessionMessages uses the same visible-message parser as the transcript.
func (s *Service) SearchSessionMessages(ctx context.Context, params SessionSearch) (SessionMessageResults, error) {
	result := SessionMessageResults{Hits: []SessionMessageHit{}}
	err := s.walkSessionSearch(ctx, params, true, func(log *sessionLog) {
		session := log.detail.Session
		for i := range log.hits {
			log.hits[i].Agent = session.Agent
			log.hits[i].Source = session.Source
			log.hits[i].Project = session.Project
		}
		result.Hits = append(result.Hits, log.hits...)
		slices.SortFunc(result.Hits, newerMessageHit)
		if len(result.Hits) > maxSessionMessageHits {
			clear(result.Hits[maxSessionMessageHits:])
			result.Hits = result.Hits[:maxSessionMessageHits]
			result.Truncated = true
		}
		result.Truncated = result.Truncated || log.moreHits
	})
	return result, err
}

func (l *sessionLog) collectHit(role, text string, ms int64) {
	// Undated messages are eligible only with both date filters cleared.
	if !l.query.includes(ms) && (ms != 0 || l.query.from != 0 || l.query.until != 0) {
		return
	}
	start := 0
	if l.query.keyword != "" {
		normalized := strings.ToLower(text)
		index := strings.Index(normalized, l.query.keyword)
		if index < 0 {
			return
		}
		start = utf8.RuneCountInString(normalized[:index])
	}
	hit := SessionMessageHit{Role: role, Ms: ms, line: l.lineNumber}
	i, _ := slices.BinarySearchFunc(l.hits, hit, newerMessageHit)
	if i >= maxSessionMessageHits {
		l.moreHits = true
		return
	}
	before, match, after := messageSnippet(text, start, utf8.RuneCountInString(l.query.keyword))
	hit.Anchor = messageAnchor(l.lineNumber, role, text, ms)
	hit.Before, hit.Match, hit.After = before, match, after
	if len(l.hits) == maxSessionMessageHits {
		l.hits = l.hits[:maxSessionMessageHits-1]
		l.moreHits = true
	}
	l.hits = slices.Insert(l.hits, i, hit)
}

// The normalized text can have different byte lengths from the original.
// Rune positions keep the displayed match aligned with the original casing.
func messageSnippet(text string, start, length int) (before, match, after string) {
	if length == 0 {
		text = strings.TrimSpace(text)
	}
	letters := []rune(text)
	if length == 0 {
		if len(letters) <= 120 {
			return text, "", ""
		}
		return string(letters[:120]) + "…", "", ""
	}
	end := start + length
	left, right := max(0, start-42), min(len(letters), end+76)
	before, after = string(letters[left:start]), string(letters[end:right])
	if left > 0 {
		before = "…" + before
	}
	if right < len(letters) {
		after += "…"
	}
	return before, string(letters[start:end]), after
}
