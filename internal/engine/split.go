package engine

import (
	"maps"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

// splitKey is a model's or a project's cost parts on a day.
type splitKey struct {
	Source  usage.Source
	Project bool
	Name    string
}

type splitJSON struct {
	Source  usage.Source `json:"source"`
	Project bool         `json:"project,omitempty"`
	Name    string       `json:"name"`
	pricing.Parts
}

func (d *day) applySplit(k splitKey, p pricing.Parts, sign int64) {
	if p == (pricing.Parts{}) {
		return
	}
	if p = d.split[k].Add(p, sign); p == (pricing.Parts{}) {
		delete(d.split, k)
	} else {
		d.split[k] = p
	}
}

// splitUpdate is the parts a repricing puts in place of a day's.
type splitUpdate struct {
	day  *day
	src  usage.Source
	next map[splitKey]pricing.Parts
}

func (d *day) splitOf(src usage.Source) map[splitKey]pricing.Parts {
	out := map[splitKey]pricing.Parts{}
	for k, p := range d.split {
		if k.Source == src {
			out[k] = p
		}
	}
	return out
}

func (d *day) dropSplit(src usage.Source) {
	maps.DeleteFunc(d.split, func(k splitKey, _ pricing.Parts) bool { return k.Source == src })
}

func (u *splitUpdate) swap() {
	before := u.day.splitOf(u.src)
	u.day.dropSplit(u.src)
	maps.Copy(u.day.split, u.next)
	u.next = before
}

// Split is what a row's cost was paid for.
type Split struct {
	pricing.Parts
	// EstMicro is how much of it is divided by the model's base prices:
	// the requests were counted before the parts were, and what each paid
	// for a long context isn't known
	EstMicro int64 `json:"estMicro,omitempty"`
}

func (s *Split) add(p pricing.Parts, est int64) {
	s.Parts = s.Parts.Add(p, 1)
	s.EstMicro += est
}

type splits struct {
	total    Split
	bySource map[usage.Source]*Split
	rows     map[splitKey]*Split
}

func addSplit[K comparable](m map[K]*Split, k K, p pricing.Parts, est int64) {
	s := m[k]
	if s == nil {
		s = &Split{}
		m[k] = s
	}
	s.add(p, est)
}

// splitsOf adds up the parts of days, estimating where a day has none.
// Called with mu held.
func (e *Engine) splitsOf(days []*day) splits {
	out := splits{bySource: map[usage.Source]*Split{}, rows: map[splitKey]*Split{}}
	for _, d := range days {
		// what each agent paid for the four kinds that day, to divide its
		// projects' costs by where they weren't counted
		paid := map[usage.Source]*Split{}
		for k, a := range d.byModel {
			p, est := e.modelSplit(d, k, a)
			if p == (pricing.Parts{}) {
				continue
			}
			out.total.add(p, est)
			addSplit(out.bySource, k.Source, p, est)
			addSplit(out.rows, splitKey{k.Source, false, k.Model}, p, est)
			addSplit(paid, k.Source, p, est)
		}
		for k, a := range d.byProject {
			key := splitKey{k.Source, true, k.Project}
			p := d.split[key]
			rest := a.CostMicro - p.Sum()
			if rest > 0 && paid[k.Source] != nil {
				p = p.Add(paid[k.Source].share(d.bySource[k.Source], a, rest), 1)
			} else {
				rest = 0
			}
			if p != (pricing.Parts{}) {
				addSplit(out.rows, key, p, rest)
			}
		}
	}
	return out
}

func (e *Engine) modelSplit(d *day, k modelKey, a *Agg) (pricing.Parts, int64) {
	p := d.split[splitKey{k.Source, false, k.Model}]
	rest := a.CostMicro - p.Sum()
	if rest <= 0 {
		return p, 0
	}
	standard, fast := a.Tokens, usage.Tokens{}
	if f := d.fast[k]; f != nil {
		standard, fast = standard.Sub(f.Tokens), f.Tokens
	}
	more, exact, ok := e.prices.EstimateParts(k.Source, k.Model, standard, fast, rest)
	if !ok {
		return p, 0
	}
	if exact && p == (pricing.Parts{}) {
		return more, 0
	}
	return p.Add(more, 1), rest
}

// share divides rest, a project's cost, at the rates its agent paid that
// day over all its projects.
func (s *Split) share(all, project *Agg, rest int64) pricing.Parts {
	if all == nil {
		return pricing.Parts{}
	}
	part := func(cost, tokens, of int64) float64 {
		if of <= 0 {
			return 0
		}
		return float64(cost) * float64(tokens) / float64(of)
	}
	plain := func(t usage.Tokens) int64 { return max(t.Input-t.CachedInput-t.CacheWrite, 0) }
	n := [4]float64{part(s.Input, plain(project.Tokens), plain(all.Tokens)), part(s.Read, project.CachedInput, all.CachedInput),
		part(s.Write, project.CacheWrite, all.CacheWrite), part(s.Output, project.Output, all.Output)}
	return pricing.ScaleParts(n, part(s.Full-s.Output, project.Input, all.Input)+n[3], rest)
}

// attach puts the parts beside the rows they are of.
func (s splits) attach(v *PeriodView) {
	for i := range v.BySource {
		v.BySource[i].Split = s.bySource[v.BySource[i].Source]
	}
	for i, r := range v.ByModel {
		v.ByModel[i].Split = s.rows[splitKey{r.Source, false, r.Name}]
	}
	for i, r := range v.ByProject {
		v.ByProject[i].Split = s.rows[splitKey{r.Source, true, r.Name}]
	}
}

// unsplit reports a sealed day of src whose cost has no parts yet.
func (e *Engine) unsplit(d *day, src usage.Source) bool {
	if d.date > e.closed[src] {
		return false
	}
	for k, a := range d.byModel {
		if k.Source == src && a.CostMicro > d.split[splitKey{src, false, k.Model}].Sum() {
			return true
		}
	}
	return false
}

// splitFrom takes src's parts from a replay of the day, model by model and
// project by project, where the replay found the same usage at the same
// cost.
func (d *day) splitFrom(next *day, src usage.Source) (took bool) {
	take := func(k splitKey, a, b *Agg) {
		if b == nil || !sameUsage(a, b) || a.CostMicro != b.CostMicro || a.CostMicro == d.split[k].Sum() {
			return
		}
		if p, ok := next.split[k]; ok {
			d.split[k] = p
			took = true
		}
	}
	for k, a := range d.byModel {
		if k.Source == src {
			take(splitKey{src, false, k.Model}, a, next.byModel[k])
		}
	}
	for k, a := range d.byProject {
		if k.Source == src {
			take(splitKey{src, true, k.Project}, a, next.byProject[k])
		}
	}
	return took
}
