package engine

import (
	"slices"
	"sort"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

const (
	baseDays     = 14          // the days before a period its base covers
	baseMin      = 30          // fewer base replies and there is no base
	slowWindowMs = 60 * 60_000 // "now" for the slow check: the last hour
	slowMin      = 10          // fewer replies in the window: no verdict
	slowEveryMs  = 5 * 60_000  // how often a snapshot checks
	slowSpeed    = 0.7         // slow: median speed under 70 % of the base
	slowFirst    = 2.0         // or first content twice the base's
)

// SpeedBase is a model's speed over the days before: the median output
// speed and its replies, the median first-content time (ms) and its.
type SpeedBase struct {
	N       int64   `json:"n"`
	P50     float64 `json:"p50,omitempty"`
	FirstN  int64   `json:"firstN"`
	First50 float64 `json:"first50,omitempty"`
}

// baseline merges each model's spread over the baseDays days before date.
// With e.mu held.
func (e *Engine) baseline(date string) map[distKey]*Dist {
	t, err := time.ParseInLocation(time.DateOnly, date, e.loc)
	if err != nil {
		return nil
	}
	from := t.AddDate(0, 0, -baseDays).Format(time.DateOnly)
	out := map[distKey]*Dist{}
	for d, day := range e.days {
		if d < from || d >= date {
			continue
		}
		for k, x := range day.dists {
			if out[k] == nil {
				out[k] = &Dist{}
			}
			out[k].add(x)
		}
	}
	return out
}

func baseOf(d *Dist) *SpeedBase {
	if d == nil {
		return nil
	}
	b := &SpeedBase{}
	var v []float64
	if b.N, v = quantiles(d.Speed, 1, 0.5); b.N >= baseMin {
		b.P50 = v[0]
	}
	if b.FirstN, v = quantiles(d.TTFT, ttftBase, 0.5); b.FirstN >= baseMin {
		b.First50 = v[0]
	}
	return b
}

// withBase sets each speed row's base (the 14 days before from) and
// whether its last hour is clearly slow. With e.mu held.
func (e *Engine) withBase(rows []SpeedRow, from string, nowMs int64) {
	base := e.baseline(from)
	slow := e.slowKeys(nowMs)
	for i := range rows {
		k := distKey{rows[i].Source, rows[i].Model, rows[i].Fast}
		rows[i].Base = baseOf(base[k])
		rows[i].SlowNow = slow[k]
	}
}

// SlowModel is a model whose replies of the last hour are clearly slower
// than over the 14 days before today.
type SlowModel struct {
	Source  usage.Source `json:"source"`
	Model   string       `json:"model"`
	Fast    bool         `json:"fast,omitempty"`
	N       int64        `json:"n"`               // replies in the last hour
	Speed   float64      `json:"speed"`           // their median tok/s
	First   float64      `json:"first,omitempty"` // their median first content, ms
	Base    SpeedBase    `json:"base"`
	SlowerP float64      `json:"slowerP,omitempty"` // how much slower, 0.35 = 35 %
}

// SlowModels lists the models slow over the last hour, the slowest first.
func (e *Engine) SlowModels(nowMs int64) []SlowModel {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.slowModels(nowMs)
}

func (e *Engine) slowKeys(nowMs int64) map[distKey]bool {
	out := map[distKey]bool{}
	for _, s := range e.slowModels(nowMs) {
		out[distKey{s.Source, s.Model, s.Fast}] = true
	}
	return out
}

func (e *Engine) slowModels(nowMs int64) []SlowModel {
	// the last hour's replies themselves: exact medians, not buckets
	type samples struct{ speed, first []float64 }
	recent := map[distKey]*samples{}
	for _, en := range e.lastHour {
		if en.r.EndMs < nowMs-slowWindowMs || en.r.EndMs > nowMs {
			continue
		}
		model := en.r.Model
		if model == "" {
			model = "unknown"
		}
		k := distKey{en.r.Source, model, en.r.Fast}
		if recent[k] == nil {
			recent[k] = &samples{}
		}
		if v, ok := en.r.Speed(); ok && v > 0 {
			recent[k].speed = append(recent[k].speed, v)
		}
		if ms := ttftOf(en.r); ms > 0 {
			recent[k].first = append(recent[k].first, float64(ms))
		}
	}
	if len(recent) == 0 {
		return nil
	}
	base := e.baseline(e.dayOf(nowMs))
	var out []SlowModel
	for k, x := range recent {
		b := baseOf(base[k])
		if b == nil {
			continue
		}
		s := SlowModel{Source: k.Source, Model: k.Model, Fast: k.Fast, Base: *b, N: int64(len(x.speed))}
		var slow bool
		if len(x.speed) >= slowMin && b.P50 > 0 {
			s.Speed = median(x.speed)
			if s.Speed < b.P50*slowSpeed {
				slow, s.SlowerP = true, 1-s.Speed/b.P50
			}
		}
		if len(x.first) >= slowMin && b.First50 > 0 {
			s.First = median(x.first)
			if s.First > b.First50*slowFirst {
				slow = true
			}
		}
		if slow {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SlowerP != out[j].SlowerP {
			return out[i].SlowerP > out[j].SlowerP
		}
		return out[i].Model < out[j].Model
	})
	return out
}

func median(v []float64) float64 {
	v = slices.Clone(v)
	slices.Sort(v)
	if n := len(v); n%2 == 1 {
		return v[n/2]
	} else {
		return (v[n/2-1] + v[n/2]) / 2
	}
}

// Usual is today's busiest model against its 14 days before.
type Usual struct {
	Source usage.Source `json:"source"`
	Model  string       `json:"model"`
	Fast   bool         `json:"fast,omitempty"`
	N      int64        `json:"n"`    // today's timed replies
	P50    float64      `json:"p50"`  // their median tok/s
	Base   float64      `json:"base"` // the median of the 14 days before
}

// usual finds today's busiest model with a base. With e.mu held.
func (e *Engine) usual(nowMs int64) *Usual {
	date := e.dayOf(nowMs)
	d := e.days[date]
	if d == nil {
		return nil
	}
	base := e.baseline(date)
	var best *Usual
	for k, x := range d.dists {
		b := baseOf(base[k])
		if b == nil || b.P50 == 0 {
			continue
		}
		n, v := quantiles(x.Speed, 1, 0.5)
		if n < minReplies || (best != nil && n <= best.N) {
			continue
		}
		best = &Usual{Source: k.Source, Model: k.Model, Fast: k.Fast, N: n, P50: v[0], Base: b.P50}
	}
	return best
}
