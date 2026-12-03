package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

	local := now.In(e.loc)
	month := time.Date(local.Year(), local.Month()-time.Month(months), 1, 0, 0, 0, 0, e.loc)
	since := month.AddDate(0, 0, min(local.Day(), month.AddDate(0, 1, -1).Day())-1)
	from, today := since.Format(time.DateOnly), local.Format(time.DateOnly)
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
	replay := New(e.prices, e.loc)
	before := since.AddDate(0, 0, -1).Format(time.DateOnly)
	for src := range sources {
		replay.closed[src] = before
	}
	return replay, since, sources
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
func (d *day) sourcePrices(src usage.Source, next *day) ([]priceUpdate, bool) {
	current := d.bySource[src]
	if next == nil || next.bySource[src] == nil || !sameUsage(current, next.bySource[src]) {
		return nil, false
	}
	replayed := next.bySource[src]
	updates := updateCost(nil, current, replayed.CostMicro, replayed.Unpriced)
	updates, ok := matchPrices(updates, d.byModel, next.byModel, func(k modelKey) bool { return k.Source == src })
	if !ok {
		return nil, false
	}
	updates, ok = matchPrices(updates, d.byProject, next.byProject, func(k projectKey) bool { return k.Source == src })
	if !ok {
		return nil, false
	}
	updates, ok = matchPrices(updates, d.byEffort, next.byEffort, func(k effortKey) bool { return k.Source == src })
	if !ok {
		return nil, false
	}
	oldHours, newHours := d.hours[src], next.hours[src]
	if oldHours == nil || newHours == nil {
		return nil, false
	}
	for i, old := range oldHours {
		hour := newHours[i]
		if old.Requests != hour.Requests || old.Tokens != hour.Tokens || old.Output != hour.Output {
			return nil, false
		}
		if old.CostMicro != hour.CostMicro {
			updates = append(updates, priceUpdate{cost: &oldHours[i].CostMicro, nextCost: hour.CostMicro})
		}
	}
	return updates, true
}

// RepriceHistory saves replayed costs for matching archive summaries.
// The replay engine must be finished. Counts, timings and unmatched
// summaries remain in place, and a failed save leaves the old prices live.
func (e *Engine) RepriceHistory(ctx context.Context, replay *Engine, path string, since, now time.Time) (RepriceResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	var result RepriceResult
	var updates []priceUpdate
	last := ""
	for _, date := range e.closed {
		last = max(last, date)
	}
	h := e.history(last)
	from, today := e.dayOf(since.UnixMilli()), e.dayOf(now.UnixMilli())
	for _, day := range h.Days {
		if day.date < from || day.date >= today {
			continue
		}
		cost, unpriced := day.total.CostMicro, day.total.Unpriced
		next := replay.days[day.date]
		for src, row := range day.bySource {
			if row.Requests == 0 || day.date > e.closed[src] {
				continue
			}
			changes, ok := day.sourcePrices(src, next)
			if !ok {
				result.Skipped++
				continue
			}
			result.Checked++
			if len(changes) > 0 {
				result.Changed++
				updates = append(updates, changes...)
				cost += next.bySource[src].CostMicro - row.CostMicro
				unpriced += next.bySource[src].Unpriced - row.Unpriced
			}
		}
		updates = updateCost(updates, &day.total, cost, unpriced)
	}
	if err := ctx.Err(); err != nil {
		return RepriceResult{}, err
	}
	if len(updates) == 0 {
		return result, nil
	}

	backup, err := backupHistory(path)
	if err != nil {
		return RepriceResult{}, err
	}
	for i := range updates {
		updates[i].swap()
	}
	if err := writeHistory(path, h); err != nil {
		for i := range updates {
			updates[i].swap()
		}
		return RepriceResult{}, err
	}
	result.Backup = backup
	return result, nil
}

func backupHistory(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".reprice-*")
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	return file.Name(), errors.Join(writeErr, file.Sync(), file.Close())
}
