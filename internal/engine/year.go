package engine

import (
	"sort"
	"strconv"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// fastestMin is how many timed replies a model needs to be the fastest.
const fastestMin = 30

// Ranked is one agent or model of a year's top three.
type Ranked struct {
	Source usage.Source `json:"source"`
	Label  string       `json:"label"` // the agent's name, or the model
	Color  string       `json:"color,omitempty"`
	Tokens int64        `json:"tokens"`
}

// FastModel is the model with the highest median output speed.
type FastModel struct {
	Source usage.Source `json:"source"`
	Model  string       `json:"model"`
	P50    float64      `json:"p50"`
	N      int64        `json:"n"`
}

// YearSummary is one year in review: never a project, path or title.
type YearSummary struct {
	Year int `json:"year"`
	// Through is the last day counted: the year's end, or today while the
	// year runs
	Through    string     `json:"through"`
	Partial    bool       `json:"partial,omitempty"` // the year is not over
	Tokens     int64      `json:"tokens"`
	Requests   int64      `json:"requests"`
	CostMicro  int64      `json:"costMicro"`
	ActiveDays int        `json:"activeDays"`
	Longest    int        `json:"longest"` // the longest run of active days
	Agents     []Ranked   `json:"agents"`  // the top 3 by tokens
	Models     []Ranked   `json:"models"`
	Fastest    *FastModel `json:"fastest,omitempty"`
	// PeakDay had the highest live speed, BusyDay the most tokens
	PeakDay   string  `json:"peakDay,omitempty"`
	Peak      float64 `json:"peak,omitempty"`
	BusyDay   string  `json:"busyDay,omitempty"`
	BusyTotal int64   `json:"busyTokens,omitempty"`
	// Days are the year's days, January 1st first, through Through
	Days []ActDay `json:"days"`
}

// Years lists the years with any reply, the latest first.
func (e *Engine) Years() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := map[int]bool{}
	for date, d := range e.days {
		if d.total.Requests > 0 && len(date) >= 4 {
			if y, err := strconv.Atoi(date[:4]); err == nil {
				seen[y] = true
			}
		}
	}
	var out []int
	for y := range seen {
		out = append(out, y)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out
}

// Year sums up a year as of nowMs.
func (e *Engine) Year(nowMs int64, year int) YearSummary {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.UnixMilli(nowMs).In(e.loc)
	first := time.Date(year, 1, 1, 0, 0, 0, 0, e.loc)
	last := time.Date(year, 12, 31, 0, 0, 0, 0, e.loc)
	y := YearSummary{Year: year, Agents: []Ranked{}, Models: []Ranked{}, Days: []ActDay{}}
	if today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, e.loc); today.Before(last) {
		last, y.Partial = today, true
	}
	y.Through = last.Format(time.DateOnly)
	agents := map[usage.Source]int64{}
	models := map[modelKey]int64{}
	dists := map[distKey]*Dist{}
	run := 0
	for t := first; !t.After(last); t = t.AddDate(0, 0, 1) {
		date := t.Format(time.DateOnly)
		x := ActDay{Date: date}
		d := e.days[date]
		if d != nil {
			x.Requests, x.Tokens, x.CostMicro = d.total.Requests, d.total.Total(), d.total.CostMicro
		}
		y.Days = append(y.Days, x)
		if d == nil || x.Requests <= 0 {
			run = 0
			continue
		}
		y.ActiveDays++
		y.Tokens += x.Tokens
		y.Requests += x.Requests
		y.CostMicro += x.CostMicro
		run++
		y.Longest = max(y.Longest, run)
		if x.Tokens > y.BusyTotal {
			y.BusyDay, y.BusyTotal = date, x.Tokens
		}
		if d.peak > y.Peak {
			y.PeakDay, y.Peak = date, d.peak
		}
		for src, a := range d.bySource {
			agents[src] += a.Total()
		}
		for k, a := range d.byModel {
			models[k] += a.Total()
		}
		for k, x := range d.dists {
			if dists[k] == nil {
				dists[k] = &Dist{}
			}
			dists[k].add(x)
		}
	}
	for src, n := range agents {
		y.Agents = append(y.Agents, Ranked{Source: src, Label: src.Label(), Color: src.Color(), Tokens: n})
	}
	for k, n := range models {
		y.Models = append(y.Models, Ranked{Source: k.Source, Label: k.Model, Color: k.Source.Color(), Tokens: n})
	}
	y.Agents, y.Models = top3(y.Agents), top3(y.Models)
	y.Fastest = fastest(dists)
	return y
}

// fastest is the model with the highest median of fastestMin replies or
// more; nil when none has that many.
func fastest(dists map[distKey]*Dist) *FastModel {
	var f *FastModel
	for k, d := range dists {
		n, v := quantiles(d.Speed, 1, 0.5)
		if n < fastestMin {
			continue
		}
		if f == nil || v[0] > f.P50 || (v[0] == f.P50 && k.Model < f.Model) {
			f = &FastModel{Source: k.Source, Model: k.Model, P50: v[0], N: n}
		}
	}
	return f
}

func top3(r []Ranked) []Ranked {
	sort.Slice(r, func(i, j int) bool {
		if r[i].Tokens != r[j].Tokens {
			return r[i].Tokens > r[j].Tokens
		}
		return r[i].Label < r[j].Label
	})
	return r[:min(len(r), 3)]
}

// CardData is what a GitHub profile card can show.
type CardData struct {
	Date      string     `json:"date"` // when it was made
	Tokens30  int64      `json:"tokens30"`
	TokensAll int64      `json:"tokensAll"`
	Cost30    int64      `json:"cost30Micro"`
	Current   int        `json:"current"` // the current run of active days
	Top       *Ranked    `json:"top,omitempty"`
	Fastest   *FastModel `json:"fastest,omitempty"`
	Last30    []ActDay   `json:"last30"` // oldest first
}

// Card gathers a profile card's numbers as of nowMs.
func (e *Engine) Card(nowMs int64) CardData {
	act := e.Activity(nowMs)
	e.mu.Lock()
	defer e.mu.Unlock()
	c := CardData{Date: e.dayOf(nowMs), Current: act.Current, Last30: act.Days[len(act.Days)-30:]}
	agents := map[usage.Source]int64{}
	dists := map[distKey]*Dist{}
	for date, d := range e.days {
		c.TokensAll += d.total.Total()
		if date < c.Last30[0].Date || date > c.Date {
			continue
		}
		c.Tokens30 += d.total.Total()
		c.Cost30 += d.total.CostMicro
		for src, a := range d.bySource {
			agents[src] += a.Total()
		}
		for k, x := range d.dists {
			if dists[k] == nil {
				dists[k] = &Dist{}
			}
			dists[k].add(x)
		}
	}
	for src, n := range agents {
		if c.Top == nil || n > c.Top.Tokens || (n == c.Top.Tokens && src.Label() < c.Top.Label) {
			c.Top = &Ranked{Source: src, Label: src.Label(), Color: src.Color(), Tokens: n}
		}
	}
	c.Fastest = fastest(dists)
	return c
}
