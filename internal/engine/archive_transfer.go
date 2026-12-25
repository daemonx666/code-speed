package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

var (
	ErrInvalidArchive = errors.New("invalid or unsupported Code Speed archive")
	ErrStaleArchive   = errors.New("archive has changed since preview")
)

type portableHistory struct {
	Version    int               `json:"version"`
	Days       []*day            `json:"days"`
	Checkpoint []checkpointEntry `json:"checkpoint,omitempty"`
}

// ExportArchive includes today's live usage independently of the last local
// archive. Keep it separate so restoring a backup never seals a partial day.
func (e *Engine) ExportArchive(now time.Time) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.historyForSave(now, true)
	rows := e.archiveRequests(h.Checkpoint, now.In(e.loc).Format(time.DateOnly))
	return json.Marshal(portableHistory{Version: h.Version, Days: h.Days, Checkpoint: rows})
}

type ArchiveRestoreEntry struct {
	Date     string       `json:"date"`
	Source   usage.Source `json:"source"`
	Requests int64        `json:"requests"`
	Status   string       `json:"status"`
}

type ArchiveRestorePlan struct {
	owner   *Engine
	history portableHistory
	today   string
	entries []ArchiveRestoreEntry
	pending []checkpointEntry
}

func (p *ArchiveRestorePlan) Entries() []ArchiveRestoreEntry { return slices.Clone(p.entries) }

func archiveRowOK(a *Agg) bool {
	return a.Requests >= 0 && a.CostMicro >= 0 && a.Unpriced >= 0 && a.Unpriced <= a.Requests &&
		a.Input >= 0 && a.Output >= 0 && a.CachedInput >= 0 && a.CacheWrite >= 0 &&
		a.CacheWrite1h >= 0 && a.Reasoning >= 0 && a.MeasuredMs >= 0 && a.MeasuredOut >= 0 &&
		a.Recorded >= 0 && a.Recorded <= a.Requests
}

func archiveSplitOK[K comparable](all map[usage.Source]*Agg, rows map[K]*Agg, sourceOf func(K) usage.Source) bool {
	sums := map[usage.Source]*Agg{}
	for k, row := range rows {
		src := sourceOf(k)
		if !archiveRowOK(row) || (all[src] == nil && *row != (Agg{})) {
			return false
		}
		get(sums, src).add(row)
	}
	for src, total := range all {
		if *get(sums, src) != *total {
			return false
		}
	}
	return true
}

func validArchiveDay(d *day) bool {
	if d == nil {
		return false
	}
	if parsed, err := time.Parse(time.DateOnly, d.date); err != nil || parsed.Format(time.DateOnly) != d.date {
		return false
	}
	var total Agg
	for src, row := range d.bySource {
		if src == "" || !archiveRowOK(row) || (row.Requests == 0 && *row != (Agg{})) {
			return false
		}
		total.add(row)
	}
	return total == d.total && archiveRowOK(&total) &&
		archiveSplitOK(d.bySource, d.byModel, func(k modelKey) usage.Source { return k.Source }) &&
		archiveSplitOK(d.bySource, d.byProject, func(k projectKey) usage.Source { return k.Source }) &&
		(len(d.byEffort) == 0 || archiveSplitOK(d.bySource, d.byEffort, func(k effortKey) usage.Source { return k.Source }))
}

// PreviewArchiveRestore compares portable history by date and tool.
func (e *Engine) PreviewArchiveRestore(data []byte, now time.Time) (*ArchiveRestorePlan, error) {
	var h portableHistory
	if err := json.Unmarshal(data, &h); err != nil || h.Version != historyVersion {
		return nil, ErrInvalidArchive
	}
	seen := map[string]bool{}
	for _, d := range h.Days {
		if !validArchiveDay(d) || seen[d.date] {
			return nil, ErrInvalidArchive
		}
		seen[d.date] = true
	}
	today := now.In(e.loc).Format(time.DateOnly)
	if !e.prepareArchiveRequests(&h, today) {
		return nil, ErrInvalidArchive
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	entries, pending := e.archiveRestoreEntries(h, today)
	return &ArchiveRestorePlan{owner: e, history: h, today: today, entries: entries, pending: pending}, nil
}

func (e *Engine) archiveRestoreEntries(h portableHistory, today string) ([]ArchiveRestoreEntry, []checkpointEntry) {
	rows, pending := e.compareArchiveRequests(h.Checkpoint, today)
	for _, incoming := range h.Days {
		current := e.days[incoming.date]
		for src, totals := range incoming.bySource {
			if totals.Requests <= 0 {
				continue
			}
			status := "add"
			switch {
			case incoming.date >= today:
				status = "open"
			case current != nil && current.bySource[src] != nil && current.bySource[src].Requests > 0:
				status = "conflict"
				if *current.bySource[src] == *totals {
					local, backup := newDay(incoming.date), newDay(incoming.date)
					local.addArchiveSource(current, src)
					backup.addArchiveSource(incoming, src)
					local.msgs, backup.msgs, local.split, backup.split = nil, nil, nil, nil // older backups have none
					if reflect.DeepEqual(local, backup) {
						status = "duplicate"
					}
				}
			}
			rows = append(rows, ArchiveRestoreEntry{incoming.date, src, totals.Requests, status})
		}
	}
	slices.SortFunc(rows, func(a, b ArchiveRestoreEntry) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Status, b.Status))
	})
	return rows, pending
}

// ApplyArchiveRestore copies only the rows the preview showed as additions.
// The candidate archive is saved before replacing any in-memory usage.
func (e *Engine) ApplyArchiveRestore(ctx context.Context, plan *ArchiveRestorePlan, path string, now time.Time) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if plan == nil || plan.owner != e || plan.today != now.In(e.loc).Format(time.DateOnly) {
		return "", ErrStaleArchive
	}
	entries, pending := e.archiveRestoreEntries(plan.history, plan.today)
	if !slices.Equal(plan.entries, entries) || !slices.Equal(plan.pending, pending) {
		return "", ErrStaleArchive
	}
	// A partial merge persists the latest local requests too. Keep the
	// archive timestamp unchanged so the scheduled save still runs.
	candidate := e.historyForSave(now, len(pending) != 0)
	candidate.Restored = maps.Clone(e.restored)
	if candidate.Restored == nil {
		candidate.Restored = map[usage.Source]map[string]bool{}
	}
	touched := map[string]*day{}
	for _, d := range plan.history.Days {
		touched[d.date] = d
	}
	merged := map[string]*day{}
	for _, row := range plan.entries {
		if row.Status != "add" || row.Date == plan.today {
			continue
		}
		d := merged[row.Date]
		if d == nil {
			d = copyArchiveDay(row.Date, e.days[row.Date])
			merged[row.Date] = d
		}
		d.addArchiveSource(touched[row.Date], row.Source)
		dates := maps.Clone(candidate.Restored[row.Source])
		if dates == nil {
			dates = map[string]bool{}
		}
		dates[row.Date] = true
		candidate.Restored[row.Source] = dates
	}
	if len(merged) == 0 && len(pending) == 0 {
		return "", nil
	}
	candidate.Checkpoint = append(candidate.Checkpoint, pending...)
	candidate.Days = slices.DeleteFunc(candidate.Days, func(d *day) bool { return merged[d.date] != nil })
	candidate.Days = append(candidate.Days, slices.Collect(maps.Values(merged))...)
	slices.SortFunc(candidate.Days, func(a, b *day) int { return cmp.Compare(a.date, b.date) })
	if err := ctx.Err(); err != nil {
		return "", err
	}
	backup, err := backupHistory(path, "restore")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := e.writeArchive(path, candidate); err != nil {
		return "", err
	}
	e.restored = candidate.Restored
	maps.Copy(e.days, merged)
	e.closed = candidate.Closed
	e.finishCheckpoint(candidate, now)
	e.addCheckpoint(pending)
	e.archiveVersion++
	return backup, nil
}

func copyArchiveDay(date string, current *day) *day {
	if current == nil {
		return newDay(date)
	}
	d := *current
	d.bySource, d.byProject, d.byModel = maps.Clone(d.bySource), maps.Clone(d.byProject), maps.Clone(d.byModel)
	d.byEffort, d.dists, d.hours = maps.Clone(d.byEffort), maps.Clone(d.dists), maps.Clone(d.hours)
	d.fast, d.busy, d.untimed = maps.Clone(d.fast), maps.Clone(d.busy), maps.Clone(d.untimed)
	d.imported, d.msgs, d.split = maps.Clone(d.imported), maps.Clone(d.msgs), maps.Clone(d.split)
	return &d
}

func (d *day) addArchiveSource(incoming *day, src usage.Source) {
	d.bySource[src] = incoming.bySource[src]
	if imported := incoming.imported[src]; imported != nil {
		if d.imported == nil {
			d.imported = map[usage.Source]*Agg{}
		}
		d.imported[src] = imported
	}
	d.total.add(d.bySource[src])
	for k, a := range incoming.byModel {
		if k.Source == src {
			d.byModel[k] = a
		}
	}
	for k, a := range incoming.byProject {
		if k.Source == src {
			d.byProject[k] = a
		}
	}
	for k, a := range incoming.byEffort {
		if k.Source == src {
			d.byEffort[k] = a
		}
	}
	for k, a := range incoming.dists {
		if k.Source == src {
			d.dists[k] = a
		}
	}
	if h := incoming.hours[src]; h != nil {
		d.hours[src] = h
	}
	for k, a := range incoming.fast {
		if k.Source == src {
			d.fast[k] = a
		}
	}
	if m := incoming.busy[src]; m != nil {
		d.busy[src] = m
	}
	if n := incoming.untimed[src]; n != 0 {
		d.untimed[src] = n
	}
	if m := incoming.msgs[src]; m != nil {
		d.msgs[src] = m
	}
	d.dropSplit(src)
	maps.Copy(d.split, incoming.splitOf(src))
	d.modeTracked = d.modeTracked && incoming.modeTracked
}
