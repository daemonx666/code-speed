package engine

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// RepriceResult counts daily summaries per source.
type RepriceResult struct {
	Checked int    `json:"checked"`
	Changed int    `json:"changed"`
	Skipped int    `json:"skipped"`
	Backup  string `json:"backup,omitempty"`
}

// HistoryReplay returns a replay engine and the sources with archived usage
// in the selected calendar-month window. Clamp month-end dates to the last
// day of the earlier month to avoid skipping days in shorter months.
func (e *Engine) HistoryReplay(now time.Time, months int) (*Engine, time.Time, map[usage.Source]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	since := e.repriceStart(now, months)
	from, today := since.Format(time.DateOnly), e.dayOf(now.UnixMilli())
	sources := map[usage.Source]bool{}
	for date, d := range e.days {
		if date < from || date >= today {
			continue
		}
		for src, row := range d.bySource {
			if row.Requests > 0 && date <= e.closed[src] {
				sources[src] = true
			}
		}
	}
	return e.newReplay(since, sources), since, sources
}

func (e *Engine) repriceStart(now time.Time, months int) time.Time {
	local := now.In(e.loc)
	month := time.Date(local.Year(), local.Month()-time.Month(months), 1, 0, 0, 0, 0, e.loc)
	return month.AddDate(0, 0, min(local.Day(), month.AddDate(0, 1, -1).Day())-1)
}

func (e *Engine) newReplay(since time.Time, sources map[usage.Source]bool) *Engine {
	replay := New(e.prices, e.loc)
	before := since.AddDate(0, 0, -1).Format(time.DateOnly)
	for src := range sources {
		replay.closed[src] = before
	}
	return replay
}

type priceUpdate struct {
	cost, unpriced         *int64
	nextCost, nextUnpriced int64
}

func (p *priceUpdate) swap() {
	*p.cost, p.nextCost = p.nextCost, *p.cost
	if p.unpriced != nil {
		*p.unpriced, p.nextUnpriced = p.nextUnpriced, *p.unpriced
	}
}

func updateCost(updates []priceUpdate, current *Agg, cost, unpriced int64) []priceUpdate {
	if cost == current.CostMicro && unpriced == current.Unpriced {
		return updates
	}
	return append(updates, priceUpdate{&current.CostMicro, &current.Unpriced, cost, unpriced})
}

func sameUsage(a, b *Agg) bool { return a.Requests == b.Requests && a.Tokens == b.Tokens }

func matchPrices[K comparable](updates []priceUpdate, current, replayed map[K]*Agg, belongs func(K) bool) ([]priceUpdate, bool) {
	for key, row := range current {
		if !belongs(key) || row.Requests == 0 {
			continue
		}
		next := replayed[key]
		if next == nil || !sameUsage(row, next) {
			return nil, false
		}
		updates = updateCost(updates, row, next.CostMicro, next.Unpriced)
	}
	for key, row := range replayed {
		if belongs(key) && row.Requests != 0 && (current[key] == nil || current[key].Requests == 0) {
			return nil, false
		}
	}
	return updates, true
}

// sourcePrices verifies the replay independently in every persisted cost
// dimension before producing any updates for this source and date.
func (d *day) sourcePrices(src usage.Source, next *day) ([]priceUpdate, string) {
	current := d.bySource[src]
	if next == nil || next.bySource[src] == nil || next.bySource[src].Requests == 0 {
		return nil, "logs_unavailable"
	}
	if current.Requests != next.bySource[src].Requests {
		return nil, "requests_differ"
	}
	if current.Tokens != next.bySource[src].Tokens {
		return nil, "tokens_differ"
	}
	replayed := next.bySource[src]
	updates := updateCost(nil, current, replayed.CostMicro, replayed.Unpriced)
	updates, ok := matchPrices(updates, d.byModel, next.byModel, func(k modelKey) bool { return k.Source == src })
	if !ok {
		return nil, "models_differ"
	}
	updates, ok = matchPrices(updates, d.byProject, next.byProject, func(k projectKey) bool { return k.Source == src })
	if !ok {
		return nil, "projects_differ"
	}
	updates, ok = matchPrices(updates, d.byEffort, next.byEffort, func(k effortKey) bool { return k.Source == src })
	if !ok {
		return nil, "efforts_differ"
	}
	if d.modeTracked { // older days have no fast split to reprice
		updates, ok = matchPrices(updates, d.fast, next.fast, func(k modelKey) bool { return k.Source == src })
		if !ok {
			return nil, "modes_differ"
		}
	}
	oldHours, newHours := d.hours[src], next.hours[src]
	if oldHours == nil || newHours == nil {
		return nil, "hours_unavailable"
	}
	for i, old := range oldHours {
		hour := newHours[i]
		if old.Requests != hour.Requests || old.Tokens != hour.Tokens || old.Output != hour.Output {
			return nil, "hours_differ"
		}
		if old.CostMicro != hour.CostMicro {
			updates = append(updates, priceUpdate{cost: &oldHours[i].CostMicro, nextCost: hour.CostMicro})
		}
	}
	return updates, ""
}

// RepriceSkip explains why one archive summary could not be reconciled.
type RepriceSkip struct {
	Date             string       `json:"date"`
	Source           usage.Source `json:"source"`
	Reason           string       `json:"reason"`
	ArchivedRequests int64        `json:"archivedRequests"`
	ReplayedRequests int64        `json:"replayedRequests"`
}

// RepricePreview describes the impact of a history update before saving it.
type RepricePreview struct {
	RepriceResult
	From            string          `json:"from"`
	Through         string          `json:"through"`
	BeforeCostMicro int64           `json:"beforeCostMicro"`
	AfterCostMicro  int64           `json:"afterCostMicro"`
	Diagnosis       DiagnosisRange  `json:"diagnosis"`
	Unpriced        []UnpricedIssue `json:"unpriced"`
	Skips           []RepriceSkip   `json:"skips"`
}

type daySource struct {
	date string
	src  usage.Source
}

// RepricePlan is a read-only review and the exact price updates it approves.
type RepricePlan struct {
	Preview RepricePreview
	owner   *Engine
	version uint64
	through string
	updates []priceUpdate
	splits  []splitUpdate
}

// swap puts the approved values in place, or takes them back.
func (p *RepricePlan) swap() {
	for i := range p.updates {
		p.updates[i].swap()
	}
	for i := range p.splits {
		p.splits[i].swap()
	}
}

// PreviewReprice compares a finished replay with archived usage and explains
// any currently unpriced entries in the selected period.
func (e *Engine) PreviewReprice(replay *Engine, since, now time.Time, diagnosis ...DiagnosisRange) *RepricePlan {
	e.mu.Lock()
	defer e.mu.Unlock()

	from, today := e.dayOf(since.UnixMilli()), e.dayOf(now.UnixMilli())
	plan := &RepricePlan{owner: e, version: e.archiveVersion}
	for _, date := range e.closed {
		plan.through = max(plan.through, date)
	}
	review := &plan.Preview
	review.From = from
	review.Through = now.In(e.loc).AddDate(0, 0, -1).Format(time.DateOnly)
	matched := map[daySource]bool{}
	for _, day := range e.history(plan.through).Days {
		if day.date < from || day.date >= today {
			continue
		}
		cost, unpriced := day.total.CostMicro, day.total.Unpriced
		next := replay.days[day.date]
		for src, row := range day.bySource {
			if row.Requests == 0 || day.date > e.closed[src] {
				continue
			}
			review.BeforeCostMicro += row.CostMicro
			changes, reason := day.sourcePrices(src, next)
			if reason != "" {
				review.Skipped++
				review.AfterCostMicro += row.CostMicro
				skip := RepriceSkip{Date: day.date, Source: src, Reason: reason, ArchivedRequests: row.Requests}
				if next != nil && next.bySource[src] != nil {
					skip.ReplayedRequests = next.bySource[src].Requests
				}
				review.Skips = append(review.Skips, skip)
				continue
			}
			matched[daySource{day.date, src}] = true
			plan.splits = append(plan.splits, splitUpdate{day, src, next.splitOf(src)})
			review.Checked++
			review.AfterCostMicro += next.bySource[src].CostMicro
			if len(changes) > 0 {
				review.Changed++
				plan.updates = append(plan.updates, changes...)
				cost += next.bySource[src].CostMicro - row.CostMicro
				unpriced += next.bySource[src].Unpriced - row.Unpriced
			}
		}
		plan.updates = updateCost(plan.updates, &day.total, cost, unpriced)
	}
	slices.SortFunc(review.Skips, func(a, b RepriceSkip) int {
		return cmp.Or(cmp.Compare(b.Date, a.Date), cmp.Compare(a.Source, b.Source))
	})
	review.Diagnosis = DiagnosisRange{From: from, Through: today}
	if len(diagnosis) != 0 && diagnosis[0].From != "" {
		review.Diagnosis = diagnosis[0]
	}
	review.Unpriced = e.diagnoseUnpriced(replay, review.Diagnosis, from, today, matched)
	return plan
}

// ErrStaleReprice means that the confirmed review no longer describes the archive.
var ErrStaleReprice = errors.New("history changed since the preview; preview again")

// ApplyReprice saves the approved values. A failed save restores the prior
// in-memory prices and leaves the on-disk archive available.
func (e *Engine) ApplyReprice(ctx context.Context, plan *RepricePlan, path string) (RepriceResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if plan == nil || plan.owner != e || plan.version != e.archiveVersion {
		return RepriceResult{}, ErrStaleReprice
	}
	if err := ctx.Err(); err != nil {
		return RepriceResult{}, err
	}
	result := plan.Preview.RepriceResult
	if len(plan.updates) == 0 {
		return result, nil
	}

	backup, err := backupHistory(path, "reprice")
	if err != nil {
		return RepriceResult{}, err
	}
	plan.swap()
	if err := e.writeArchive(path, e.history(plan.through)); err != nil {
		plan.swap()
		return RepriceResult{}, err
	}
	e.archiveVersion++
	result.Backup = backup
	return result, nil
}

func backupHistory(path, purpose string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"."+purpose+"-*")
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	return file.Name(), errors.Join(writeErr, file.Sync(), file.Close())
}
