package engine

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// msgDay is how many messages the user sent one agent on a day. A day the
// agent was used but has none of these wasn't counted (an older version's
// day whose logs are gone), which is not the same as no message.
type msgDay struct {
	Projects map[string]int64 `json:"p,omitempty"`
	Hours    [24]int64        `json:"h"`
}

func (m *msgDay) count() (n int64) {
	for _, h := range m.Hours {
		n += h
	}
	return n
}

func (m *msgDay) clone() *msgDay { return &msgDay{Projects: maps.Clone(m.Projects), Hours: m.Hours} }

func (d *day) messages(src usage.Source) *msgDay {
	m := d.msgs[src]
	if m == nil {
		m = &msgDay{Projects: map[string]int64{}}
		d.msgs[src] = m
	}
	return m
}

// Message counts a message the user sent, once however many logs hold it.
func (e *Engine) Message(m usage.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	date := e.dayOf(m.AtMs)
	if m.Key == "" || date <= e.closed[m.Source] || e.restored[m.Source][date] || e.wasCleaned(m.Source, date) {
		return
	}
	key := string(m.Source) + ":" + m.Key
	if _, seen := e.msgKeys[key]; seen {
		return
	}
	if e.msgKeys == nil {
		e.msgKeys = map[string]string{}
	}
	e.msgKeys[key] = date
	sent := e.dayFor(date).messages(m.Source)
	sent.Hours[time.UnixMilli(m.AtMs).In(e.loc).Hour()]++
	sent.Projects[cmp.Or(m.Project, "—")]++
}

// forgetMessageKeys drops the keys of days that are sealed: their logs'
// messages are no longer taken. Called with mu held.
func (e *Engine) forgetMessageKeys() {
	open := ""
	for _, src := range e.activeSources() {
		if c := e.closed[src]; src.CountsMessages() && (open == "" || c < open) {
			open = c
		}
	}
	maps.DeleteFunc(e.msgKeys, func(_, date string) bool { return date <= open })
}

// OldDaysMissing is the first sealed day whose messages or cost parts
// weren't counted, until FillOldDays has looked in the logs once; ok is
// false when there is none.
func (e *Engine) OldDaysMissing() (since time.Time, sources map[usage.Source]bool, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	first := ""
	sources = map[usage.Source]bool{}
	for date, d := range e.days {
		for src := range d.bySource {
			if !src.CountsMessages() || !slices.Contains(e.activeSources(), src) {
				continue // the others' records aren't worth a second read
			}
			if !e.msgsRead && e.messagesUnknown(d, src) || !e.splitRead && e.unsplit(d, src) {
				sources[src] = true
				if first == "" || date < first {
					first = date
				}
			}
		}
	}
	if first == "" {
		e.msgsRead, e.splitRead = true, true
		return time.Time{}, nil, false
	}
	since, err := time.ParseInLocation(time.DateOnly, first, e.loc)
	return since, sources, err == nil
}

func (e *Engine) messagesUnknown(d *day, src usage.Source) bool {
	a := d.bySource[src]
	return src.CountsMessages() && a != nil && a.Requests > 0 && d.msgs[src] == nil && d.date <= e.closed[src]
}

// FillOldDays takes the uncounted days' messages and cost parts from a
// replay of the logs, where the logs still hold them: agents delete old
// logs, and with more than one request in twenty gone a day's messages stay
// unknown.
func (e *Engine) FillOldDays(replay *Engine) (days int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for date, d := range e.days {
		from := replay.days[date]
		if from == nil {
			continue
		}
		filled := false
		for src, a := range d.bySource {
			if e.messagesUnknown(d, src) && from.bySource[src] != nil && from.bySource[src].Requests*20 >= a.Requests*19 {
				d.msgs[src] = from.messages(src).clone()
				filled = true
			}
			if e.unsplit(d, src) && d.splitFrom(from, src) {
				filled = true
			}
		}
		if filled {
			days++
		}
	}
	e.msgsRead, e.splitRead = true, true
	return days
}

// NewReplay is an engine to replay logs from the given day into, for
// FillOldDays.
func (e *Engine) NewReplay(since time.Time, sources map[usage.Source]bool) *Engine {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.newReplay(since, sources)
}

// Messages is how many messages the user sent in a period.
type Messages struct {
	Count int64 `json:"count"`
	// Requests are the counted agents' on the same days: what the messages
	// set off
	Requests int64 `json:"requests"`
	Days     int   `json:"days"` // with a message
	// Missing days were used but couldn't be counted; Uncounted agents'
	// logs aren't read for messages
	Missing int `json:"missing,omitempty"`
	// Counting: the logs of the missing days are yet to be looked through
	Counting  bool           `json:"counting,omitempty"`
	Uncounted []usage.Source `json:"uncounted,omitempty"`
	BySource  []MessageRow   `json:"bySource"`
	ByProject []MessageRow   `json:"byProject"`
	Series    []int64        `json:"series"` // as PeriodView.Series
}

// MessageRow is an agent's or a project's part.
type MessageRow struct {
	Name     string       `json:"name"`
	Source   usage.Source `json:"source"`
	Count    int64        `json:"count"`
	Requests int64        `json:"requests"`
}

// messages sums days for a view whose Series is made. Called with mu held.
func (v *PeriodView) messages(days []*day) *Messages {
	out := &Messages{Series: make([]int64, len(v.Series)), BySource: []MessageRow{}, ByProject: []MessageRow{}}
	at := map[string]int{}
	for i, p := range v.Series {
		at[p.Label] = i
	}
	bySource, byProject := map[usage.Source]*MessageRow{}, map[projectKey]*MessageRow{}
	uncounted := map[usage.Source]bool{}
	known := false
	for _, d := range days {
		var sent int64
		missing := false
		for src, a := range d.bySource {
			if a.Requests <= 0 {
				continue
			}
			if !src.CountsMessages() {
				uncounted[src] = true
			} else if d.msgs[src] == nil {
				missing = true
			}
		}
		if missing {
			out.Missing++
		}
		for src, m := range d.msgs {
			known = true
			n := m.count()
			sent += n
			r := bySource[src]
			if r == nil {
				r = &MessageRow{Name: src.Label(), Source: src}
				bySource[src] = r
			}
			r.Count += n
			if a := d.bySource[src]; a != nil {
				r.Requests += a.Requests
				out.Requests += a.Requests
			}
			for p, c := range m.Projects {
				k := projectKey{src, p}
				if byProject[k] == nil {
					byProject[k] = &MessageRow{Name: p, Source: src}
				}
				byProject[k].Count += c
				if a := d.byProject[k]; a != nil {
					byProject[k].Requests += a.Requests
				}
			}
			if v.Period == PeriodDay {
				for h, c := range m.Hours {
					out.Series[h] += c
				}
				continue
			}
			i, ok := at[d.date]
			if !ok {
				i, ok = at[d.date[:7]] // a month's bar
			}
			if ok {
				out.Series[i] += n
			}
		}
		out.Count += sent
		if sent > 0 {
			out.Days++
		}
	}
	if !known {
		return nil
	}
	collect := func(rows []MessageRow) []MessageRow {
		rows = slices.DeleteFunc(rows, func(r MessageRow) bool { return r.Count == 0 })
		slices.SortFunc(rows, func(a, b MessageRow) int {
			return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Source, b.Source))
		})
		return rows
	}
	for _, r := range bySource {
		out.BySource = append(out.BySource, *r)
	}
	for _, r := range byProject {
		out.ByProject = append(out.ByProject, *r)
	}
	out.BySource, out.ByProject = collect(out.BySource), collect(out.ByProject)
	out.Uncounted = slices.Sorted(maps.Keys(uncounted))
	return out
}

// messagesToday is the day's count, nil when no counted agent was used.
func (d *day) messagesToday() *int64 {
	if len(d.msgs) == 0 {
		return nil
	}
	var n int64
	for _, m := range d.msgs {
		n += m.count()
	}
	return &n
}
