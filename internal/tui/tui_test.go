package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

type fake struct{ periods []string }

func (f *fake) Snapshot(now int64) engine.Snapshot {
	var s engine.Snapshot
	s.NowMs = now
	s.Live = 86
	s.LiveBySource = map[usage.Source]float64{usage.Codex: 86}
	s.Today.Requests, s.Today.CostMicro, s.Today.Output = 12, 18_700_000, 40_000
	s.Agents = []engine.Agent{{Source: usage.Codex, Label: "fix the login bug in the signup form", Project: "acme-web", Phase: usage.Generating, Speed: 86}}
	s.Quotas = []usage.Quota{{Source: usage.Codex, Windows: []usage.QuotaWindow{{Kind: "fiveHour", UsedPercent: 23, WindowMinutes: 300, ResetsAtMs: now + 3_600_000}}}}
	return s
}

func (f *fake) Period(now int64, p string) engine.PeriodView {
	f.periods = append(f.periods, p)
	v := engine.PeriodView{Period: p, From: "2026-12-05", To: "2026-12-11"}
	v.Requests, v.CostMicro = 40, 52_000_000
	v.BySource = []engine.Row{{Name: "codex", Label: "Codex", Source: usage.Codex, Agg: engine.Agg{Requests: 40, CostMicro: 52_000_000}}}
	v.ByProject = []engine.Row{{Name: "secret-app", Label: "secret-app", Source: usage.Codex, Agg: engine.Agg{Requests: 40}}}
	v.Series = []engine.Point{{Label: "12-11", Requests: 40, Tokens: 1_000_000}}
	return v
}

func (f *fake) Sessions(int64) []engine.Session {
	return []engine.Session{{Agent: "/a.jsonl", Source: usage.Codex, Label: "fix the login bug", Project: "acme-web", LastMs: time.Now().UnixMilli()}}
}
func (f *fake) Session(string) (service.SessionDetail, bool) { return service.SessionDetail{}, false }
func (f *fake) Settings() settings.Settings                  { return settings.Default() }

func press(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if k == "tab" {
			msg = tea.KeyMsg{Type: tea.KeyTab}
		}
		m, _ = m.Update(msg)
	}
	return m
}

func TestPagesSwitchByKey(t *testing.T) {
	f := &fake{}
	var m tea.Model = New(f)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if v := m.View(); !strings.Contains(v, "86.0 tok/s") || !strings.Contains(v, "$18.70") {
		t.Fatalf("overview:\n%s", v)
	}
	m = press(m, "2", "w")
	if v := m.View(); !strings.Contains(v, "Last 7 days") || !strings.Contains(v, "$52.00") {
		t.Fatalf("stats, week:\n%s", v)
	}
	if f.periods[len(f.periods)-1] != engine.PeriodWeek {
		t.Errorf("period asked %v", f.periods)
	}
	m = press(m, "tab", "tab")
	if v := m.View(); !strings.Contains(v, "secret-app") {
		t.Fatalf("by project:\n%s", v)
	}
	// privacy hides amounts, projects and titles
	m = press(m, "p")
	if v := m.View(); strings.Contains(v, "secret-app") || strings.Contains(v, "52.00") || !strings.Contains(v, "Project 1") {
		t.Fatalf("private stats:\n%s", v)
	}
	m = press(m, "1")
	if v := m.View(); strings.Contains(v, "login bug") || strings.Contains(v, "18.70") {
		t.Fatalf("private overview:\n%s", v)
	}
}

func TestNarrowTerminalDoesNotWrap(t *testing.T) {
	var m tea.Model = New(&fake{})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	for _, page := range []string{"1", "2", "3", "4", "5"} {
		m = press(m, page)
		for _, line := range strings.Split(m.View(), "\n") {
			if w := lipgloss.Width(line); w > 60 {
				t.Errorf("page %s: %d columns: %q", page, w, line)
			}
		}
	}
	if v := press(m, "1").View(); strings.Contains(v, "Project") {
		t.Errorf("the project column should give way at 60 columns:\n%s", v)
	}
}

func TestRunNeedsATerminal(t *testing.T) {
	// go test's stdout is not a terminal
	if err := Run(func() *service.Service { t.Fatal("started without a terminal"); return nil }); err == nil {
		t.Fatal("ran without a terminal")
	}
}
