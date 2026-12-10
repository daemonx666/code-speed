package service

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

var (
	ErrNoSessionLog = errors.New("session log unavailable")
	ErrNoTranscript = errors.New("session has no conversation text")
	ErrNoProjectDir = errors.New("session project directory unavailable")
	ErrSessionDates = errors.New("invalid session date range")
)

// SessionSearch filters local logs by a keyword, project, model and local calendar dates.
type SessionSearch struct {
	Keyword, Project, Model string
	From, To                string
}

type sessionQuery struct {
	keyword, project, model string
	from, until             int64
	messages                bool
}

func filterTerm(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (q sessionQuery) includes(ms int64) bool {
	return ms > 0 && (q.from == 0 || ms >= q.from) && (q.until == 0 || ms < q.until)
}

func (s *Service) sessionRoots() []source.Root {
	settings := s.Settings()
	return source.RootsWith(func(src usage.Source) bool {
		return (src == usage.Codex || src == usage.ClaudeCode) && settings.Enabled(src)
	}, extraOf(settings))
}

func absoluteRoot(root source.Root) (source.Root, error) {
	dir, err := filepath.Abs(root.Dir)
	root.Dir = dir
	return root, err
}

// SearchSessions reads matching local logs independently of the live meter and
// archive, so sealed days remain searchable after a restart.
func (s *Service) SearchSessions(ctx context.Context, params SessionSearch) ([]engine.Session, error) {
	out := []engine.Session{}
	err := s.walkSessionSearch(ctx, params, false, func(log *sessionLog) {
		out = append(out, log.detail.Session)
	})
	slices.SortFunc(out, func(a, b engine.Session) int {
		return cmp.Or(cmp.Compare(b.LastMs, a.LastMs), cmp.Compare(a.Agent, b.Agent))
	})
	return out, err
}

func (s *Service) walkSessionSearch(ctx context.Context, params SessionSearch, messages bool, visit func(*sessionLog)) error {
	query := sessionQuery{keyword: filterTerm(params.Keyword), project: filterTerm(params.Project), model: filterTerm(params.Model), messages: messages}
	var start time.Time
	if params.From != "" {
		date, err := time.ParseInLocation(time.DateOnly, params.From, time.Local)
		if err != nil {
			return ErrSessionDates
		}
		start, query.from = date, date.UnixMilli()
	}
	if params.To != "" {
		date, err := time.ParseInLocation(time.DateOnly, params.To, time.Local)
		if err != nil || (!start.IsZero() && date.Before(start)) {
			return ErrSessionDates
		}
		query.until = date.AddDate(0, 0, 1).UnixMilli()
	}
	prices := s.Monitor().Engine.Prices()
	seen := map[string]bool{}
	for _, candidate := range s.sessionRoots() {
		root, err := absoluteRoot(candidate)
		if err != nil {
			continue
		}
		for _, f := range source.DiscoverSessionLogs(ctx, []source.Root{root}, start) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if seen[f.Path] {
				continue
			}
			log, err := readSessionLog(ctx, root, f.Path, query, prices, false)
			if err != nil {
				continue
			}
			seen[f.Path] = true
			if log.matches() {
				visit(log)
			}
		}
	}
	return ctx.Err()
}

func (s *Service) localSession(ctx context.Context, agent string, conversation bool) (*sessionLog, error) {
	if !filepath.IsAbs(agent) {
		return nil, ErrNoSessionLog
	}
	agent = filepath.Clean(agent)
	prices := s.Monitor().Engine.Prices()
	for _, candidate := range s.sessionRoots() {
		root, err := absoluteRoot(candidate)
		if err != nil {
			continue
		}
		spec, ok := source.Lookup(root.Source)
		if !ok || spec.Match == nil || !spec.Match(agent) {
			continue
		}
		log, err := readSessionLog(ctx, root, agent, sessionQuery{}, prices, conversation)
		if err == nil {
			return log, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, ErrNoSessionLog
}

func readSessionLog(ctx context.Context, root source.Root, path string, query sessionQuery, prices *pricing.Table, conversation bool) (*sessionLog, error) {
	c := &collector{resp: map[string]usage.Response{}}
	parser := source.New(root.Source, path, source.NewDedup(), c)
	log := sessionLog{src: root.Source, query: query, conversation: conversation}
	if err := source.ReadSessionLog(ctx, root.Dir, path, func(line []byte) {
		parser.Line(line)
		log.line(line)
	}); err != nil {
		return nil, err
	}
	st := parser.State()
	requests := make([]engine.Request, 0, len(c.order))
	for _, k := range c.order {
		r := c.resp[k]
		log.activity(r.EndMs)
		log.matchModel(r.Model)
		requests = append(requests, engine.RequestOf(r, prices))
	}
	if !log.recognized && len(requests) == 0 {
		return nil, fs.ErrNotExist
	}
	slices.SortStableFunc(requests, func(a, b engine.Request) int { return cmp.Compare(a.EndMs, b.EndMs) })
	if log.cwd != "" {
		st.Project = source.Project(log.cwd)
	}
	session := summarize(path, st, requests)
	if session.FirstMs == 0 || (log.first > 0 && log.first < session.FirstMs) {
		session.FirstMs = log.first
	}
	session.LastMs = max(session.LastMs, log.last)
	log.detail = SessionDetail{Session: session, Requests: requests, From: "log",
		Transcript: log.hasText}
	return &log, nil
}

func localProjectDir(cwd string) bool {
	if !filepath.IsAbs(cwd) || strings.HasPrefix(filepath.VolumeName(cwd), `\\`) {
		return false
	}
	return isDir(cwd)
}

// SessionConversation returns the visible text messages from one local log.
func (s *Service) SessionConversation(ctx context.Context, agent string) ([]SessionMessage, error) {
	log, err := s.localSession(ctx, agent, true)
	if err != nil {
		return nil, err
	}
	if len(log.messages) == 0 {
		return nil, ErrNoTranscript
	}
	return log.messages, nil
}

// ExportSession writes a new private Markdown file for the selected conversation.
func (s *Service) ExportSession(ctx context.Context, agent string) (string, error) {
	messages, err := s.SessionConversation(ctx, agent)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(downloads(), "code-speed-session-*.md")
	if err != nil {
		return "", err
	}
	w := bufio.NewWriter(file)
	fmt.Fprint(w, "# Session\n\n")
	for _, m := range messages {
		role := "User"
		if m.Role == "assistant" {
			role = "Assistant"
		}
		fmt.Fprintf(w, "## %s\n\n%s\n\n", role, m.Text)
	}
	if err := errors.Join(w.Flush(), file.Close()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	s.mu.Lock()
	s.lastExport = file.Name()
	s.mu.Unlock()
	return file.Name(), nil
}

func (s *Service) OpenSessionProject(ctx context.Context, agent string) error {
	log, err := s.localSession(ctx, agent, false)
	if err != nil {
		return err
	}
	if !localProjectDir(log.cwd) {
		return ErrNoProjectDir
	}
	return Reveal(log.cwd)
}
