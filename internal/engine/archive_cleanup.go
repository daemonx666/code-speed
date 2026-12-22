package engine

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

var ErrInvalidArchiveCleanup = errors.New("invalid archive cleanup range or source")

type archiveCleanupRange struct {
	Source  usage.Source `json:"source,omitempty"`
	From    string       `json:"from,omitempty"`
	Through string       `json:"through"`
}

type ArchiveCleanupFilter struct {
	Months  int          `json:"months,omitempty"`
	From    string       `json:"from,omitempty"`
	Through string       `json:"through,omitempty"`
	Source  usage.Source `json:"source,omitempty"`
}

type ArchiveCleanupSummary struct {
	Days     int    `json:"days"`
	Requests int64  `json:"requests"`
	Bytes    int64  `json:"bytes"`
	From     string `json:"from"`
	Through  string `json:"through"`
}

type ArchiveCleanupResult struct {
	ArchiveCleanupSummary
	Backup string `json:"backup"`
}

type ArchiveCleanupPlan struct {
	owner    *Engine
	filter   archiveCleanupRange
	selected map[string]*day
	summary  ArchiveCleanupSummary
}

func (p *ArchiveCleanupPlan) Summary() ArchiveCleanupSummary { return p.summary }

func (r archiveCleanupRange) matches(src usage.Source, date string) bool {
	return (r.Source == "" || r.Source == src) && date >= r.From && date <= r.Through
}

func (e *Engine) wasCleaned(src usage.Source, date string) bool {
	for _, r := range e.cleanup {
		if r.matches(src, date) {
			return true
		}
	}
	return false
}

func cleanupRange(f ArchiveCleanupFilter, now time.Time, loc *time.Location) (archiveCleanupRange, error) {
	if len(f.Source) > 128 || strings.ContainsAny(string(f.Source), " /\\\t\r\n") {
		return archiveCleanupRange{}, ErrInvalidArchiveCleanup
	}
	today := now.In(loc)
	if f.Months != 0 {
		if (f.Months != 3 && f.Months != 6 && f.Months != 12) || f.From != "" || f.Through != "" {
			return archiveCleanupRange{}, ErrInvalidArchiveCleanup
		}
		first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, -f.Months, 0)
		last := first.AddDate(0, 1, -1).Day()
		boundary := first.AddDate(0, 0, min(today.Day(), last)-1)
		f.Through = boundary.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	validDate := func(s string) bool {
		d, err := time.Parse(time.DateOnly, s)
		return err == nil && d.Format(time.DateOnly) == s
	}
	if !validDate(f.Through) || (f.From != "" && !validDate(f.From)) || f.From > f.Through || f.Through >= today.Format(time.DateOnly) {
		return archiveCleanupRange{}, ErrInvalidArchiveCleanup
	}
	return archiveCleanupRange{Source: f.Source, From: f.From, Through: f.Through}, nil
}

// sourceDay builds independent map containers without changing the original day.
func sourceDay(d *day, keep func(usage.Source) bool) *day {
	out := newDay(d.date)
	out.peak = d.peak
	for src := range d.bySource {
		if keep(src) {
			out.addArchiveSource(d, src)
		}
	}
	return out
}

func cleanupSelected(h historyFile, r archiveCleanupRange) map[string]*day {
	selected := map[string]*day{}
	for _, d := range h.Days {
		cut := sourceDay(d, func(src usage.Source) bool { return r.matches(src, d.date) })
		if cut.total.Requests > 0 {
			selected[d.date] = cut
		}
	}
	return selected
}

// round-tripping snapshots breaks all pointer aliases held by the live engine.
func cloneHistory(h historyFile) (historyFile, error) {
	b, err := json.Marshal(h)
	if err != nil {
		return historyFile{}, err
	}
	var copy historyFile
	err = json.Unmarshal(b, &copy)
	return copy, err
}

// Disabled tools keep checkpoints on disk without loading their contributions
// into live totals. Include those historical requests in cleanup previews.
func (e *Engine) cleanupSnapshot(now time.Time, selected archiveCleanupRange) (historyFile, error) {
	h, err := cloneHistory(e.historyForSave(now, true))
	if err != nil {
		return h, err
	}
	days := make(map[string]*day, len(h.Days))
	for _, d := range h.Days {
		days[d.date] = d
	}
	today := now.In(e.loc).Format(time.DateOnly)
	for _, row := range h.Checkpoint {
		r := row.Response
		date := e.dayOf(r.EndMs)
		if date >= today || !selected.matches(r.Source, date) || e.active == nil || slices.Contains(e.active, r.Source) {
			continue
		}
		d := days[date]
		if d == nil {
			d = newDay(date)
			days[date] = d
			h.Days = append(h.Days, d)
		}
		d.apply(row.entry(), 1, e.loc)
	}
	return h, nil
}

func mergeCleanupRanges(old []archiveCleanupRange, next archiveCleanupRange) []archiveCleanupRange {
	ranges := append(slices.Clone(old), next)
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].Source != ranges[j].Source {
			return ranges[i].Source < ranges[j].Source
		}
		return ranges[i].From < ranges[j].From
	})
	out := []archiveCleanupRange{}
	for _, r := range ranges {
		if len(out) > 0 {
			prev := &out[len(out)-1]
			through, _ := time.Parse(time.DateOnly, prev.Through)
			if prev.Source == r.Source && r.From <= through.AddDate(0, 0, 1).Format(time.DateOnly) {
				prev.Through = max(prev.Through, r.Through)
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func cleanupCandidate(h historyFile, r archiveCleanupRange, loc *time.Location) historyFile {
	days := make([]*day, 0, len(h.Days))
	for _, d := range h.Days {
		if d.date < r.From || d.date > r.Through {
			days = append(days, d)
			continue
		}
		left := sourceDay(d, func(src usage.Source) bool { return !r.matches(src, d.date) })
		if left.total.Requests > 0 {
			days = append(days, left)
		}
	}
	h.Days = days
	h.Checkpoint = slices.DeleteFunc(slices.Clone(h.Checkpoint), func(row checkpointEntry) bool {
		return r.matches(row.Response.Source, time.UnixMilli(row.Response.EndMs).In(loc).Format(time.DateOnly))
	})
	h.Cleanup = mergeCleanupRanges(h.Cleanup, r)
	h.Restored = maps.Clone(h.Restored)
	for src, dates := range h.Restored {
		copy := maps.Clone(dates)
		for date := range copy {
			if r.matches(src, date) {
				delete(copy, date)
			}
		}
		h.Restored[src] = copy
	}
	return h
}

func (e *Engine) PreviewArchiveCleanup(path string, filter ArchiveCleanupFilter, now time.Time) (*ArchiveCleanupPlan, error) {
	r, err := cleanupRange(filter, now, e.loc)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	h, err := e.cleanupSnapshot(now, r)
	if err != nil {
		return nil, err
	}
	selected := cleanupSelected(h, r)
	summary := ArchiveCleanupSummary{From: r.From, Through: r.Through, Days: len(selected)}
	for _, d := range selected {
		summary.Requests += d.total.Requests
	}
	before, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	after, err := json.Marshal(cleanupCandidate(h, r, e.loc))
	if err != nil {
		return nil, err
	}
	if summary.Days > 0 {
		summary.Bytes = max(0, int64(len(before)-len(after)))
	}
	return &ArchiveCleanupPlan{owner: e, filter: r, selected: selected, summary: summary}, nil
}

func (e *Engine) ApplyArchiveCleanup(ctx context.Context, path string, plan *ArchiveCleanupPlan, now time.Time) (ArchiveCleanupResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if plan == nil || plan.owner != e || plan.filter.Through >= now.In(e.loc).Format(time.DateOnly) {
		return ArchiveCleanupResult{}, ErrStaleArchive
	}
	h, err := e.cleanupSnapshot(now, plan.filter)
	if err != nil {
		return ArchiveCleanupResult{}, err
	}
	if !reflect.DeepEqual(plan.selected, cleanupSelected(h, plan.filter)) {
		return ArchiveCleanupResult{}, ErrStaleArchive
	}
	result := ArchiveCleanupResult{ArchiveCleanupSummary: plan.summary}
	if result.Days == 0 {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return ArchiveCleanupResult{}, err
	}
	candidate := cleanupCandidate(h, plan.filter, e.loc)
	// The normal restore dialog accepts this envelope and can restore selected
	// historical days without reopening the whole deleted interval to scanning.
	bundle := struct {
		Format  string          `json:"format"`
		Version int             `json:"version"`
		History portableHistory `json:"history"`
	}{"code-speed-backup", 1, portableHistory{Version: historyVersion, Days: slices.Collect(maps.Values(plan.selected))}}
	data, err := json.Marshal(bundle)
	if err != nil {
		return ArchiveCleanupResult{}, err
	}
	if len(data) > 64<<20 {
		return ArchiveCleanupResult{}, errors.New("cleanup backup exceeds the 64 MiB restore limit; choose a smaller date range")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return ArchiveCleanupResult{}, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "code-speed-backup-cleanup-*.json")
	if err != nil {
		return ArchiveCleanupResult{}, err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return ArchiveCleanupResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ArchiveCleanupResult{}, err
	}
	if err := e.writeArchive(path, candidate); err != nil {
		return ArchiveCleanupResult{}, err
	}
	for _, d := range h.Days {
		delete(e.days, d.date)
	}
	for _, d := range candidate.Days {
		e.days[d.date] = d
	}
	e.closed, e.restored, e.cleanup = candidate.Closed, candidate.Restored, candidate.Cleanup
	e.finishCheckpoint(candidate, now)
	remove := func(_ string, en *entry) bool { return plan.filter.matches(en.r.Source, e.dayOf(en.r.EndMs)) }
	maps.DeleteFunc(e.known, remove)
	maps.DeleteFunc(e.recent, remove)
	maps.DeleteFunc(e.lastHour, remove)
	maps.DeleteFunc(e.openUsage, remove)
	if e.last != nil && plan.filter.matches(e.last.r.Source, e.dayOf(e.last.r.EndMs)) {
		e.last = nil
	}
	e.archiveVersion++
	result.Backup = file.Name()
	return result, nil
}
