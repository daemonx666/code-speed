package tui

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/cli"
	"github.com/daemonx666/code-speed/internal/engine"
)

func periodName(p string) string {
	return map[string]string{engine.PeriodDay: "Today", engine.PeriodWeek: "Last 7 days", engine.PeriodMonth: "Last 30 days",
		engine.PeriodYear: "Last 12 months", engine.PeriodAll: "All time"}[p]
}

func (m Model) overview() string {
	s := m.snap
	var b strings.Builder
	live := cli.Speed(s.Live)
	if s.Live < 0.5 {
		live = "idle"
	}
	fmt.Fprintf(&b, "%s  %s\n", bold.Render("Live"), accent.Render(live))
	srcs := slices.Sorted(maps.Keys(s.LiveBySource))
	for _, src := range srcs {
		if v := s.LiveBySource[src]; v >= 0.5 {
			fmt.Fprintf(&b, "  %-14s %s\n", src.Label(), cli.Speed(v))
		}
	}
	t := s.Today
	fmt.Fprintf(&b, "\n%s  %s tokens · %s · %d requests · avg %s\n", bold.Render("Today"), cli.Tokens(t.Total()),
		m.money(t.CostMicro), t.Requests, cli.Speed(t.AvgSpeed))
	if len(s.Quotas) > 0 {
		b.WriteString("\n" + bold.Render("Quotas") + "\n")
		for _, q := range s.Quotas {
			for _, w := range q.Windows {
				fmt.Fprintf(&b, "  %-14s %-4s %3.0f%% left  resets in %s\n", q.Source.Label(),
					cli.WindowName(w.Kind, w.WindowMinutes), 100-min(w.UsedPercent, 100), cli.Until(s.NowMs, w.ResetsAtMs))
			}
		}
	}
	if len(s.Agents) > 0 {
		b.WriteString("\n" + bold.Render("Active sessions") + "\n")
		rows := [][]string{}
		for _, a := range s.Agents {
			rows = append(rows, []string{a.Source.Label(), m.title(a.Label), m.project(a.Project), string(a.Phase), cli.Speed(a.Speed)})
		}
		b.WriteString(table([]col{{head: "Agent", width: 12}, {head: "Session", width: 20, grow: true},
			{head: "Project", width: 14, minor: true}, {head: "Phase", width: 10}, {head: "Speed", width: 11, right: true}},
			rows, m.width, -1))
		b.WriteByte('\n')
	}
	return b.String()
}

func (m Model) statRows() []engine.Row {
	v := m.view
	rows := v.BySource
	switch dims[m.dim] {
	case "model":
		rows = v.ByModel
	case "project":
		rows = v.ByProject
	case "effort":
		rows = v.ByEffort
	case "mode":
		rows = v.ByMode
	}
	var out []engine.Row
	for _, r := range rows {
		if m.matches(r.Label, r.Name, r.Source.Label()) {
			out = append(out, r)
		}
	}
	return out
}

func (m Model) stats() string {
	v := m.view
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s – %s  %s tokens · %s · %d requests\n\n", bold.Render(periodName(v.Period)), v.From, v.To,
		cli.Tokens(v.Total()), m.money(v.CostMicro), v.Requests)
	var top int64
	for _, p := range v.Series {
		top = max(top, p.Tokens)
	}
	barW := max(min(m.width-30, 40), 8)
	shown := 0
	for _, p := range v.Series {
		if p.Requests == 0 && v.Period != engine.PeriodDay {
			continue
		}
		if p.Tokens == 0 && v.Period == engine.PeriodDay {
			continue
		}
		fmt.Fprintf(&b, "  %-10s %8s %s\n", fit(p.Label, 10, false), cli.Tokens(p.Tokens), accent.Render(bar(float64(p.Tokens), float64(top), barW)))
		shown++
	}
	if shown == 0 {
		b.WriteString(dim.Render("  No usage in this period.") + "\n")
	}
	fmt.Fprintf(&b, "\n%s %s\n", bold.Render("By"), accent.Render(dims[m.dim]))
	rows := [][]string{}
	for _, r := range m.statRows() {
		name := r.Label
		if dims[m.dim] == "project" {
			name = m.project(r.Label)
		}
		if dims[m.dim] != "agent" {
			name = r.Source.Label() + " · " + name
		}
		rows = append(rows, []string{name, fmt.Sprint(r.Requests), cli.Tokens(r.Total()), cli.Tokens(r.Output),
			m.money(r.CostMicro), cli.Speed(r.AvgSpeed)})
	}
	b.WriteString(table([]col{{head: "Name", width: 18, grow: true}, {head: "Requests", width: 8, right: true},
		{head: "Tokens", width: 8, right: true}, {head: "Output", width: 8, right: true, minor: true},
		{head: "Cost", width: 9, right: true}, {head: "Avg", width: 11, right: true, minor: true}}, rows, m.width, m.cursor))
	if dims[m.dim] == "mode" && m.view.ModeSince > m.view.From {
		b.WriteString("\n" + dim.Render("  Days before "+m.view.ModeSince+" count as standard."))
	}
	if c := v.Concurrency; c.BusyMin > 0 {
		fmt.Fprintf(&b, "\n\n  Generating %dm, %dm in parallel · at most %d at once", c.BusyMin, c.ParallelMin, c.Max)
	}
	return b.String() + "\n"
}

func (m Model) speedRows() []engine.SpeedRow {
	var out []engine.SpeedRow
	for _, r := range m.view.Speeds {
		if m.matches(r.Model, r.Label) {
			out = append(out, r)
		}
	}
	return out
}

func secs(ms float64) string {
	if ms <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1fs", ms/1000)
}

func (m Model) speeds() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  output tok/s of the timed replies\n\n", bold.Render(periodName(m.view.Period)))
	rows := [][]string{}
	for _, r := range m.speedRows() {
		model := r.Model
		if r.Fast {
			model += " (fast)"
		}
		usual := "—"
		if r.Base != nil && r.Base.P50 > 0 && r.P50 > 0 {
			usual = cli.Versus(r.P50, r.Base.P50, false)
		}
		if r.SlowNow {
			usual = warn.Render("slow now")
		}
		p := func(v float64) string {
			if r.Timed < 5 {
				return "—"
			}
			return fmt.Sprintf("%.0f", v)
		}
		rows = append(rows, []string{r.Label + " · " + model, fmt.Sprint(r.Requests), p(r.P10), p(r.P50), p(r.P90),
			secs(r.First50), usual})
	}
	b.WriteString(table([]col{{head: "Model", width: 20, grow: true}, {head: "Replies", width: 7, right: true, minor: true},
		{head: "P10", width: 5, right: true, minor: true}, {head: "P50", width: 5, right: true}, {head: "P90", width: 5, right: true, minor: true},
		{head: "First", width: 6, right: true}, {head: "Vs usual", width: 11, right: true}}, rows, m.width, m.cursor))
	return b.String() + "\n"
}

func (m Model) quotas() string {
	s := m.snap
	if len(s.Quotas) == 0 {
		return dim.Render("No quota seen yet. Codex reports its limits with every reply.") + "\n"
	}
	rows := [][]string{}
	for _, q := range s.Quotas {
		for _, w := range q.Windows {
			rows = append(rows, []string{q.Source.Label(), cli.WindowName(w.Kind, w.WindowMinutes),
				fmt.Sprintf("%.0f%%", w.UsedPercent), bar(w.UsedPercent, 100, 10), cli.Until(s.NowMs, w.ResetsAtMs), cli.PaceText(w.Pace)})
		}
	}
	return table([]col{{head: "Agent", width: 12}, {head: "Window", width: 6}, {head: "Used", width: 5, right: true},
		{head: "", width: 10, minor: true}, {head: "Resets in", width: 9}, {head: "Pace", width: 20, grow: true, minor: true}},
		rows, m.width, -1) + "\n"
}

func (m Model) sessionRows() []engine.Session {
	var out []engine.Session
	for _, s := range m.sessions {
		if m.private && m.filter != "" {
			if !m.matches(s.Source.Label(), s.Model) {
				continue
			}
		} else if !m.matches(s.Label, s.Project, s.Source.Label(), s.Model) {
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastMs > out[j].LastMs })
	return out
}

func (m Model) sessionsPage() string {
	if d := m.detail; d != nil {
		var b strings.Builder
		fmt.Fprintf(&b, "%s  %s · %s · %s\n\n", bold.Render(m.title(d.Session.Label)), d.Session.Source.Label(),
			m.project(d.Session.Project), d.Session.Model)
		rows := [][]string{}
		for _, r := range d.Requests {
			rows = append(rows, []string{time.UnixMilli(r.EndMs).Format("15:04:05"), r.Model, cli.Tokens(r.Input),
				cli.Tokens(r.Output), cli.Speed(r.Speed), secs(float64(r.TTFTMs)), m.money(r.CostMicro)})
		}
		b.WriteString(table([]col{{head: "Ended", width: 8}, {head: "Model", width: 14, grow: true, minor: true},
			{head: "Input", width: 7, right: true}, {head: "Output", width: 7, right: true}, {head: "Speed", width: 11, right: true},
			{head: "First", width: 6, right: true, minor: true}, {head: "Cost", width: 8, right: true}}, rows, m.width, m.cursor))
		return b.String() + "\n\n" + dim.Render("  esc back")
	}
	var b strings.Builder
	when := "Today"
	if m.period != engine.PeriodDay {
		when = "Last 7 days"
	}
	fmt.Fprintf(&b, "%s  (d today, w 7 days; enter opens one)\n\n", bold.Render(when))
	rows := [][]string{}
	for _, s := range m.sessionRows() {
		rows = append(rows, []string{time.UnixMilli(s.LastMs).Format("01-02 15:04"), s.Source.Label(), m.title(s.Label),
			m.project(s.Project), fmt.Sprint(s.Requests), cli.Tokens(s.Total()), m.money(s.CostMicro)})
	}
	if len(rows) == 0 {
		return b.String() + dim.Render("  No sessions.") + "\n"
	}
	b.WriteString(table([]col{{head: "Last", width: 11, minor: true}, {head: "Agent", width: 10}, {head: "Session", width: 16, grow: true},
		{head: "Project", width: 12, minor: true}, {head: "Req", width: 4, right: true}, {head: "Tokens", width: 7, right: true},
		{head: "Cost", width: 8, right: true}}, rows, m.width, m.cursor))
	return b.String() + "\n"
}
