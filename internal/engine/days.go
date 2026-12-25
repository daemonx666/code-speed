package engine

import (
	"encoding/json"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

// Agg sums responses.
type Agg struct {
	Requests int64 `json:"requests"`
	usage.Tokens
	CostMicro int64 `json:"costMicro"` // priced responses only
	Unpriced  int64 `json:"unpriced"`  // responses whose model has no price
	// output tokens and milliseconds of the measured responses: the
	// average speed is one over the other
	MeasuredOut int64 `json:"measuredOut,omitempty"`
	MeasuredMs  int64 `json:"measuredMs,omitempty"`
	// Recorded counts the responses whose tool logged its own cost
	Recorded int64 `json:"recorded,omitempty"`
}

// AvgSpeed is output tok/s over the measured responses, 0 when none.
func (a *Agg) AvgSpeed() float64 {
	if a.MeasuredMs == 0 {
		return 0
	}
	return float64(a.MeasuredOut) / (float64(a.MeasuredMs) / 1000)
}

func (a *Agg) apply(e *entry, sign int64) {
	a.Requests += sign
	if sign > 0 {
		a.Tokens = a.Tokens.Add(e.r.Tokens)
	} else {
		a.Tokens = a.Tokens.Sub(e.r.Tokens)
	}
	if e.cost.Known {
		a.CostMicro += sign * e.cost.Micro
	} else {
		a.Unpriced += sign
	}
	if e.r.RecordedMicro > 0 {
		a.Recorded += sign
	}
	if e.r.Measured() {
		s, en, _ := e.r.Interval()
		a.MeasuredOut += sign * e.r.Output
		a.MeasuredMs += sign * (en - s)
	}
}

// sub takes o out of a.
func (a *Agg) sub(o *Agg) {
	a.Requests -= o.Requests
	a.Tokens = a.Tokens.Sub(o.Tokens)
	a.CostMicro -= o.CostMicro
	a.Unpriced -= o.Unpriced
	a.MeasuredOut -= o.MeasuredOut
	a.MeasuredMs -= o.MeasuredMs
	a.Recorded -= o.Recorded
}

// add sums o into a.
func (a *Agg) add(o *Agg) {
	a.Requests += o.Requests
	a.Tokens = a.Tokens.Add(o.Tokens)
	a.CostMicro += o.CostMicro
	a.Unpriced += o.Unpriced
	a.MeasuredOut += o.MeasuredOut
	a.MeasuredMs += o.MeasuredMs
	a.Recorded += o.Recorded
}

// Hour is one hour of a day for one agent.
type Hour struct {
	Requests  int64 `json:"r,omitempty"`
	Tokens    int64 `json:"t,omitempty"`
	Output    int64 `json:"o,omitempty"`
	CostMicro int64 `json:"c,omitempty"`
}

// modelKey and projectKey split a model or project by the agent that used
// it: the same model in Claude Code and in Codex is two rows.
type modelKey struct {
	Source usage.Source
	Model  string
}

// distKey splits a model's speed spread by mode: fast requests (Claude
// Code's and Codex's fast/priority mode) are a row of their own.
type distKey struct {
	Source usage.Source
	Model  string
	Fast   bool
}

func (k distKey) model() modelKey { return modelKey{k.Source, k.Model} }

// effortKey is a reasoning effort as one agent asked for it.
type effortKey struct {
	Source usage.Source
	Effort string
}

type projectKey struct {
	Source  usage.Source
	Project string
}

// day is one local day's usage in every dimension.
type day struct {
	date      string
	total     Agg
	bySource  map[usage.Source]*Agg
	imported  map[usage.Source]*Agg // only the restored part of a mixed local day
	byModel   map[modelKey]*Agg
	byProject map[projectKey]*Agg
	byEffort  map[effortKey]*Agg
	hours     map[usage.Source]*[24]Hour
	dists     map[distKey]*Dist // speed and first-content spread
	peak      float64           // highest live rate seen while running
	// fast is the fast-mode share of byModel; the rest is standard.
	// modeTracked: the day was counted by a version that keeps fast (days
	// from older history files have no split, and count as standard)
	fast        map[modelKey]*Agg
	modeTracked bool
	// busy is, per agent, how many requests were generating in each
	// minute of the day; untimed counts the requests without a timed span
	busy    map[usage.Source]*[1440]uint16
	untimed map[usage.Source]int64
	msgs    map[usage.Source]*msgDay // the messages the user sent
	split   map[splitKey]pricing.Parts
}

func newDay(date string) *day {
	return &day{date: date, bySource: map[usage.Source]*Agg{}, byModel: map[modelKey]*Agg{},
		byProject: map[projectKey]*Agg{}, byEffort: map[effortKey]*Agg{}, hours: map[usage.Source]*[24]Hour{},
		dists: map[distKey]*Dist{}, fast: map[modelKey]*Agg{}, modeTracked: true,
		busy: map[usage.Source]*[1440]uint16{}, untimed: map[usage.Source]int64{}, msgs: map[usage.Source]*msgDay{}, split: map[splitKey]pricing.Parts{}}
}

func get[K comparable](m map[K]*Agg, k K) *Agg {
	a := m[k]
	if a == nil {
		a = &Agg{}
		m[k] = a
	}
	return a
}

func (d *day) apply(e *entry, sign int64, loc *time.Location) {
	d.total.apply(e, sign)
	get(d.bySource, e.r.Source).apply(e, sign)
	if e.r.Source.CountsMessages() {
		d.messages(e.r.Source) // counted from here on, if none is sent
	}
	if e.imported {
		if d.imported == nil {
			d.imported = map[usage.Source]*Agg{}
		}
		get(d.imported, e.r.Source).apply(e, sign)
	}
	model := e.r.Model
	if model == "" {
		model = "unknown"
	}
	mk := modelKey{e.r.Source, model}
	get(d.byModel, mk).apply(e, sign)
	d.applySplit(splitKey{e.r.Source, false, model}, e.cost.Parts, sign)
	if e.r.Fast {
		get(d.fast, mk).apply(e, sign)
	}
	dk := distKey{e.r.Source, model, e.r.Fast}
	dist := d.dists[dk]
	if dist == nil {
		dist = &Dist{}
	}
	if dist.apply(e.r, sign) {
		d.dists[dk] = dist
	}
	if len(dist.Speed) == 0 && len(dist.TTFT) == 0 {
		delete(d.dists, dk)
	}
	d.applyBusy(e.r, sign, loc)
	proj := e.r.Project
	if proj == "" {
		proj = "—"
	}
	get(d.byProject, projectKey{e.r.Source, proj}).apply(e, sign)
	d.applySplit(splitKey{e.r.Source, true, proj}, e.cost.Parts, sign)
	effort := e.r.Effort
	if effort == "" {
		effort = "—"
	}
	get(d.byEffort, effortKey{e.r.Source, effort}).apply(e, sign)
	hs := d.hours[e.r.Source]
	if hs == nil {
		hs = &[24]Hour{}
		d.hours[e.r.Source] = hs
	}
	h := &hs[time.UnixMilli(e.r.EndMs).In(loc).Hour()]
	h.Requests += sign
	h.Tokens += sign * e.r.Total()
	h.Output += sign * e.r.Output
	if e.cost.Known {
		h.CostMicro += sign * e.cost.Micro
	}
}

// the history file's form of a day: maps keyed by strings, lists for the
// two-part keys
type dayJSON struct {
	Date     string                     `json:"date"`
	Total    Agg                        `json:"total"`
	Sources  map[usage.Source]*Agg      `json:"sources"`
	Imported map[usage.Source]*Agg      `json:"imported,omitempty"`
	Models   []keyedAgg                 `json:"models"`
	Projects []keyedAgg                 `json:"projects"`
	Efforts  []keyedAgg                 `json:"efforts,omitempty"`
	Hours    map[usage.Source]*[24]Hour `json:"hours,omitempty"`
	Dists    []keyedDist                `json:"dists,omitempty"`
	Peak     float64                    `json:"peak,omitempty"`
	// appended later; versions before them ignore these fields. Fast
	// spreads are kept apart from Dists so an older version reading the
	// file doesn't take a fast spread for the model's standard one.
	ModeTracked bool                  `json:"modeTracked,omitempty"`
	Fast        []keyedAgg            `json:"fast,omitempty"`
	FastDists   []keyedDist           `json:"fastDists,omitempty"`
	Busy        map[usage.Source]busy `json:"busy,omitempty"`
	// Messages the user sent; an agent used but not here wasn't counted
	Messages map[usage.Source]*msgDay `json:"messages,omitempty"`
	Split    []splitJSON              `json:"split,omitempty"`
}

type keyedDist struct {
	Source usage.Source `json:"source"`
	Name   string       `json:"name"`
	Dist
}

type keyedAgg struct {
	Source usage.Source `json:"source"`
	Name   string       `json:"name"`
	Agg
}

func (d *day) MarshalJSON() ([]byte, error) {
	j := dayJSON{Date: d.date, Total: d.total, Sources: d.bySource, Imported: d.imported, Hours: d.hours, Peak: d.peak, Messages: d.msgs}
	for k, a := range d.byModel {
		j.Models = append(j.Models, keyedAgg{k.Source, k.Model, *a})
	}
	for k, a := range d.byProject {
		j.Projects = append(j.Projects, keyedAgg{k.Source, k.Project, *a})
	}
	for k, a := range d.byEffort {
		j.Efforts = append(j.Efforts, keyedAgg{k.Source, k.Effort, *a})
	}
	for k, x := range d.dists {
		if k.Fast {
			j.FastDists = append(j.FastDists, keyedDist{k.Source, k.Model, *x})
		} else {
			j.Dists = append(j.Dists, keyedDist{k.Source, k.Model, *x})
		}
	}
	for k, p := range d.split {
		j.Split = append(j.Split, splitJSON{k.Source, k.Project, k.Name, p})
	}
	j.ModeTracked = d.modeTracked
	for k, a := range d.fast {
		if a.Requests != 0 {
			j.Fast = append(j.Fast, keyedAgg{k.Source, k.Model, *a})
		}
	}
	for src, m := range d.busy {
		if b := packBusy(m, d.untimed[src]); b.Runs != nil || b.Untimed != 0 {
			if j.Busy == nil {
				j.Busy = map[usage.Source]busy{}
			}
			j.Busy[src] = b
		}
	}
	for src, n := range d.untimed {
		if _, ok := j.Busy[src]; !ok && n != 0 {
			if j.Busy == nil {
				j.Busy = map[usage.Source]busy{}
			}
			j.Busy[src] = busy{Untimed: n}
		}
	}
	return json.Marshal(j)
}

func (d *day) UnmarshalJSON(b []byte) error {
	var j dayJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*d = *newDay(j.Date)
	d.total, d.peak = j.Total, j.Peak
	d.imported = j.Imported
	for k, a := range j.Sources {
		if a != nil {
			d.bySource[k] = a
		}
	}
	for _, m := range j.Models {
		a := m.Agg
		d.byModel[modelKey{m.Source, m.Name}] = &a
	}
	for _, p := range j.Projects {
		a := p.Agg
		d.byProject[projectKey{p.Source, p.Name}] = &a
	}
	for _, x := range j.Efforts {
		a := x.Agg
		d.byEffort[effortKey{x.Source, x.Name}] = &a
	}
	for _, x := range j.Dists {
		dist := x.Dist
		d.dists[distKey{x.Source, x.Name, false}] = &dist
	}
	for _, x := range j.FastDists {
		dist := x.Dist
		d.dists[distKey{x.Source, x.Name, true}] = &dist
	}
	d.modeTracked = j.ModeTracked
	for _, x := range j.Fast {
		a := x.Agg
		d.fast[modelKey{x.Source, x.Name}] = &a
	}
	for src, b := range j.Busy {
		if m, ok := b.unpack(); ok {
			d.busy[src] = m
		}
		if b.Untimed != 0 {
			d.untimed[src] = b.Untimed
		}
	}
	for _, x := range j.Split {
		d.split[splitKey{x.Source, x.Project, x.Name}] = x.Parts
	}
	for src, m := range j.Messages {
		if m != nil {
			if m.Projects == nil {
				m.Projects = map[string]int64{}
			}
			d.msgs[src] = m
		}
	}
	for k, h := range j.Hours {
		if h != nil {
			d.hours[k] = h
		}
	}
	return nil
}
