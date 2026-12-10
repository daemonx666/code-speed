package engine

import (
	"cmp"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// CostMetrics holds the numbers needed to explain one side of a cost change.
// CacheHit is nil when there are no inputs or the archive lacks this breakdown.
type CostMetrics struct {
	CostMicro int64    `json:"costMicro"`
	Requests  int64    `json:"requests"`
	Tokens    int64    `json:"tokens"`
	CacheHit  *float64 `json:"cacheHit"`
}

func costMetrics(a *Agg, cacheKnown bool) CostMetrics {
	v := CostMetrics{CostMicro: a.CostMicro, Requests: a.Requests, Tokens: a.Total()}
	if cacheKnown && a.Input > 0 {
		v.CacheHit = new((float64(a.CachedInput) / float64(a.Input)) * 100)
	}
	return v
}

type CostChange struct {
	Name       string       `json:"name"`
	Source     usage.Source `json:"source"`
	DeltaMicro int64        `json:"deltaMicro"`
	Before     CostMetrics  `json:"before"`
	After      CostMetrics  `json:"after"`
}

// Each dimension independently partitions the same API-equivalent cost change.
type CostAttribution struct {
	BySource  []CostChange `json:"bySource"`
	ByModel   []CostChange `json:"byModel"`
	ByProject []CostChange `json:"byProject"`
	ToolOnly  bool         `json:"toolOnly,omitempty"`
}

// CostDayBaseline is a checked copy of yesterday's detailed breakdown up to
// the same hour. It never contains original log messages or live offsets.
type CostDayBaseline struct {
	date     string
	hour     int
	revision uint64
	dims     *dims
}

func (e *Engine) CostDayReplay(nowMs int64) (*Engine, time.Time, map[usage.Source]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.UnixMilli(nowMs).In(e.loc)
	y := now.AddDate(0, 0, -1)
	since := time.Date(y.Year(), y.Month(), y.Day(), 0, 0, 0, 0, e.loc)
	previous := e.prev(now, PeriodDay)
	d := e.days[previous.From]
	if d == nil || previous.Requests == 0 || sameCostUsage(&previous.Agg, &d.total) {
		return nil, since, nil
	}
	sources := map[usage.Source]bool{}
	for src, row := range d.bySource {
		if row.Requests > 0 {
			sources[src] = true
		}
	}
	return e.newReplay(since, sources), since, sources
}

// BuildCostDayBaseline uses detailed records only if the replay agrees with the
// archived usage and prices for that day, including each tool's hourly totals.
func (e *Engine) BuildCostDayBaseline(nowMs int64, replay *Engine) CostDayBaseline {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.UnixMilli(nowMs).In(e.loc)
	previous := e.prev(now, PeriodDay)
	out := CostDayBaseline{date: previous.From, hour: now.Hour(), revision: e.archiveVersion}
	d := e.days[out.date]
	if d == nil || (previous.Requests == 0 && len(d.hours) != 0) {
		out.dims = newDims()
	} else if sameCostUsage(&previous.Agg, &d.total) {
		out.dims = newDims()
		out.dims.addUsage(d)
	} else if replay != nil {
		out.dims = e.reconciledCostHours(d, replay, now.Hour(), &previous.Agg)
	}
	return out
}

func sameCostUsage(a, b *Agg) bool {
	return a.Requests == b.Requests && a.Total() == b.Total() && a.Output == b.Output && a.CostMicro == b.CostMicro
}

func (e *Engine) reconciledCostHours(d *day, replay *Engine, hour int, previous *Agg) *dims {
	next := replay.days[d.date]
	if next == nil || !sameCostUsage(&d.total, &next.total) {
		return nil
	}
	for src, row := range d.bySource {
		if row.Requests == 0 {
			continue
		}
		if changes, reason := d.sourcePrices(src, next); reason != "" || len(changes) != 0 {
			return nil
		}
	}
	subset := newDay(d.date)
	for _, en := range replay.recent {
		t := time.UnixMilli(en.r.EndMs).In(e.loc)
		if t.Hour() <= hour && t.Format(time.DateOnly) == d.date {
			subset.apply(en, 1, e.loc)
		}
	}
	if !sameCostUsage(&subset.total, previous) {
		return nil
	}
	// Match the comparison independently for each source before exposing cache
	// reads and per-model/project splits.
	for src, hours := range d.hours {
		var want Agg
		for h := 0; h <= hour; h++ {
			a := hourAgg(hours[h])
			want.add(&a)
		}
		got := subset.bySource[src]
		if got == nil {
			got = &Agg{}
		}
		if !sameCostUsage(got, &want) {
			return nil
		}
	}
	m := newDims()
	m.addUsage(subset)
	return m
}

func (e *Engine) costAttribution(now time.Time, v *PeriodView, current *dims, baseline CostDayBaseline) *CostAttribution {
	prev := newDims()
	toolOnly := false
	if v.Period == PeriodDay {
		if baseline.dims != nil && baseline.date == v.Prev.From && baseline.hour == now.Hour() &&
			baseline.revision == e.archiveVersion && sameCostUsage(&baseline.dims.total, &v.Prev.Agg) {
			prev = baseline.dims
		} else {
			toolOnly = true
			if d := e.days[v.Prev.From]; d != nil {
				for src, hours := range d.hours {
					for h := 0; h <= now.Hour(); h++ {
						a := hourAgg(hours[h])
						get(prev.bySource, src).add(&a)
					}
				}
			}
		}
	} else {
		for date, d := range e.days {
			if date >= v.Prev.From && date <= v.Prev.To {
				prev.addUsage(d)
			}
		}
	}
	result := &CostAttribution{ToolOnly: toolOnly}
	result.BySource = costChanges(prev.bySource, current.bySource, !toolOnly,
		func(k usage.Source) (string, usage.Source) { return string(k), k })
	if !toolOnly {
		result.ByModel = costChanges(prev.byModel, current.byModel, true,
			func(k modelKey) (string, usage.Source) { return k.Model, k.Source })
		result.ByProject = costChanges(prev.byProject, current.byProject, true,
			func(k projectKey) (string, usage.Source) { return k.Project, k.Source })
	}
	return result
}

func costChanges[K comparable](prev, current map[K]*Agg, cacheKnown bool, identify func(K) (string, usage.Source)) []CostChange {
	var changes []CostChange
	add := func(key K, before, after *Agg) {
		delta := after.CostMicro - before.CostMicro
		if delta == 0 {
			return
		}
		name, source := identify(key)
		changes = append(changes, CostChange{
			Name: name, Source: source, DeltaMicro: delta,
			Before: costMetrics(before, cacheKnown), After: costMetrics(after, true),
		})
	}
	zero := &Agg{}
	for key, after := range current {
		before := prev[key]
		if before == nil {
			before = zero
		}
		add(key, before, after)
	}
	for key, before := range prev {
		if current[key] == nil {
			add(key, before, zero)
		}
	}
	slices.SortFunc(changes, func(a, b CostChange) int {
		magnitude := func(n int64) int64 { return max(n, -n) }
		return cmp.Or(cmp.Compare(magnitude(b.DeltaMicro), magnitude(a.DeltaMicro)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Source, b.Source))
	})
	return changes
}
