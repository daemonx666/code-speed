// Package tui is code-speed's terminal interface: read-only pages of the
// same numbers the panel shows, driven from the keyboard.
package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/daemonx666/code-speed/internal/cli"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/privacy"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
)

// Data is what the pages read.
type Data interface {
	Snapshot(nowMs int64) engine.Snapshot
	Period(nowMs int64, period string) engine.PeriodView
	Sessions(sinceMs int64) []engine.Session
	Session(id string) (service.SessionDetail, bool)
	Settings() settings.Settings
}

// svcData reads a running service.
type svcData struct{ s *service.Service }

func (d svcData) Snapshot(now int64) engine.Snapshot { return d.s.Monitor().Engine.Snapshot(now) }
func (d svcData) Period(now int64, p string) engine.PeriodView {
	return d.s.Monitor().Engine.Period(now, p)
}
func (d svcData) Sessions(since int64) []engine.Session { return d.s.Monitor().Engine.Sessions(since) }
func (d svcData) Session(id string) (service.SessionDetail, bool) {
	return d.s.Session(context.Background(), id)
}
func (d svcData) Settings() settings.Settings { return d.s.Settings() }

func init() { cli.TUI = Run }

// Terminal says whether stdout is a terminal the pages can draw on.
func Terminal() bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// Run shows the pages until the user quits, over the service start
// gives (cli.Start); cli.ErrNoTerminal when stdout is no terminal.
func Run(start func() *service.Service) error {
	if !Terminal() {
		return cli.ErrNoTerminal
	}
	s := start()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Monitor().Run(ctx)
	_, err := tea.NewProgram(New(svcData{s}), tea.WithAltScreen()).Run()
	return err
}

const (
	pageOverview = iota + 1
	pageStats
	pageSpeeds
	pageQuotas
	pageSessions
)

var pageNames = []string{"", "Overview", "Stats", "Speeds", "Quotas", "Sessions"}

var periods = map[string]string{"d": engine.PeriodDay, "w": engine.PeriodWeek, "m": engine.PeriodMonth,
	"y": engine.PeriodYear, "a": engine.PeriodAll}

var dims = []string{"agent", "model", "project", "effort", "mode"}

// Model is the pages' state.
type Model struct {
	data     Data
	now      func() time.Time
	width    int
	height   int
	page     int
	period   string
	dim      int
	cursor   int
	filter   string
	typing   bool
	help     bool
	private  bool
	masker   *privacy.Masker
	snap     engine.Snapshot
	view     engine.PeriodView
	sessions []engine.Session
	detail   *service.SessionDetail
	loadedAt time.Time
}

// New makes the pages over data.
func New(data Data) Model {
	m := Model{data: data, now: time.Now, width: 100, height: 30, page: pageOverview, period: engine.PeriodDay,
		masker: privacy.New(), private: data.Settings().Privacy}
	return m.refresh(true)
}

type tick time.Time

func every() tea.Cmd { return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tick(t) }) }

// Init starts the clock.
func (m Model) Init() tea.Cmd { return every() }

// refresh reads the live numbers, and the rest every 10 seconds or when
// all is true.
func (m Model) refresh(all bool) Model {
	now := m.now()
	m.snap = m.data.Snapshot(now.UnixMilli())
	if all || now.Sub(m.loadedAt) >= 10*time.Second {
		m.view = m.data.Period(now.UnixMilli(), m.period)
		since := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		if m.period != engine.PeriodDay {
			since = since.AddDate(0, 0, -6)
		}
		m.sessions = m.data.Sessions(since.UnixMilli())
		m.loadedAt = now
	}
	return m
}

// Update handles keys, the clock and the terminal's size.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tick:
		return m.refresh(false), every()
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	if m.typing {
		switch k.Type {
		case tea.KeyEnter, tea.KeyEsc:
			m.typing = false
			if k.Type == tea.KeyEsc {
				m.filter = ""
			}
		case tea.KeyBackspace:
			if r := []rune(m.filter); len(r) > 0 {
				m.filter = string(r[:len(r)-1])
			}
		case tea.KeyRunes, tea.KeySpace:
			m.filter += string(k.Runes)
		}
		m.cursor = 0
		return m, nil
	}
	if m.help {
		m.help = false
		return m, nil
	}
	switch s {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "?":
		m.help = true
	case "1", "2", "3", "4", "5":
		m.page, m.cursor, m.detail, m.filter = int(s[0]-'0'), 0, nil, ""
	case "d", "w", "m", "y", "a":
		m.period, m.cursor = periods[s], 0
		return m.refresh(true), nil
	case "tab":
		m.dim, m.cursor = (m.dim+1)%len(dims), 0
	case "shift+tab":
		m.dim, m.cursor = (m.dim+len(dims)-1)%len(dims), 0
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, max(m.rowCount()-1, 0))
	case "enter":
		if m.page == pageSessions && m.detail == nil {
			if list := m.sessionRows(); m.cursor < len(list) {
				if d, ok := m.data.Session(list[m.cursor].Agent); ok {
					m.detail = &d
				}
			}
		}
	case "esc":
		if m.detail != nil {
			m.detail = nil
		} else {
			m.filter = ""
		}
	case "/":
		m.typing, m.filter = true, ""
	case "p":
		m.private = !m.private
	}
	return m, nil
}

func (m Model) rowCount() int {
	switch m.page {
	case pageStats:
		return len(m.statRows())
	case pageSpeeds:
		return len(m.speedRows())
	case pageSessions:
		if m.detail != nil {
			return len(m.detail.Requests)
		}
		return len(m.sessionRows())
	}
	return 0
}

// money, project and title are how the pages show what privacy hides.
func (m Model) money(micro int64) string {
	st := m.data.Settings()
	if m.private {
		return st.Currency.Masked()
	}
	return st.Currency.Format(micro)
}

func (m Model) project(p string) string {
	if m.private {
		return m.masker.Project(p, privacy.Opts{Name: "Project %d"})
	}
	return p
}

func (m Model) title(s string) string {
	if m.private {
		return "—"
	}
	return s
}

func (m Model) matches(fields ...string) bool {
	if m.filter == "" {
		return true
	}
	f := strings.ToLower(m.filter)
	for _, s := range fields {
		if strings.Contains(strings.ToLower(s), f) {
			return true
		}
	}
	return false
}

// View draws the page.
func (m Model) View() string {
	var b strings.Builder
	b.WriteString(m.header())
	b.WriteString("\n\n")
	if m.help {
		b.WriteString(helpText)
	} else {
		switch m.page {
		case pageOverview:
			b.WriteString(m.overview())
		case pageStats:
			b.WriteString(m.stats())
		case pageSpeeds:
			b.WriteString(m.speeds())
		case pageQuotas:
			b.WriteString(m.quotas())
		case pageSessions:
			b.WriteString(m.sessionsPage())
		}
	}
	lines := strings.Split(b.String(), "\n")
	if room := m.height - 2; room > 0 && len(lines) > room {
		lines = lines[:room]
	}
	for i, l := range lines { // never wrap: a wrapped line breaks the page
		lines[i] = ansi.Truncate(l, m.width, "…")
	}
	return strings.Join(lines, "\n") + "\n" + m.footer()
}

func (m Model) header() string {
	var tabs []string
	for i := 1; i < len(pageNames); i++ {
		name := fmt.Sprintf("%d %s", i, pageNames[i])
		if m.width < narrow {
			name = fmt.Sprintf("%d %s", i, pageNames[i][:4])
		}
		if i == m.page {
			tabs = append(tabs, accent.Render(name))
		} else {
			tabs = append(tabs, dim.Render(name))
		}
	}
	h := bold.Render("code-speed") + "  " + strings.Join(tabs, "  ")
	if m.private {
		h += "  " + warn.Render("privacy")
	}
	return h
}

func (m Model) footer() string {
	if m.typing {
		return "/" + m.filter + "▏"
	}
	keys := "1-5 page · d/w/m/y/a period · tab dimension · / filter · p privacy · ? help · q quit"
	if m.width < narrow {
		keys = "1-5 · d w m y a · tab · / · p · ? · q"
	}
	if m.filter != "" {
		keys = "filter: " + m.filter + " (esc clears) · " + keys
	}
	return dim.Render(fit(keys, m.width, false))
}

const helpText = `Keys
  1 … 5        Overview, Stats, Speeds, Quotas, Sessions
  d w m y a    today, 7 days, 30 days, 12 months, all time
  tab          the next dimension (agent, model, project, effort, mode)
  ↑ ↓          move; enter opens a session, esc goes back
  /            filter the rows (enter keeps it, esc clears it)
  p            privacy: hide amounts, projects and titles
  q            quit

Any key closes this help.`
