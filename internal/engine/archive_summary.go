package engine

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

type ArchiveSourceSize struct {
	Source usage.Source `json:"source"`
	Bytes  int64        `json:"bytes"`
	Days   int          `json:"days"`
}

type ArchiveSummary struct {
	Bytes   int64               `json:"bytes"`
	Days    int                 `json:"days"`
	From    string              `json:"from"`
	Through string              `json:"through"`
	Sources []ArchiveSourceSize `json:"sources"`
}

// ArchiveSummary reads a single persisted snapshot. Source sizes estimate the
// JSON attributable to each tool, including its saved open-day requests.
func (e *Engine) ArchiveSummary(path string, now time.Time) (ArchiveSummary, error) {
	data, err := os.ReadFile(path)
	out := ArchiveSummary{Sources: []ArchiveSourceSize{}}
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	var h historyFile
	if err := json.Unmarshal(data, &h); err != nil {
		return out, err
	}
	out.Bytes = int64(len(data))
	days := map[string]bool{}
	sourceDays := map[usage.Source]map[string]bool{}
	sizes := map[usage.Source]int64{}
	addDay := func(src usage.Source, date string) {
		days[date] = true
		if sourceDays[src] == nil {
			sourceDays[src] = map[string]bool{}
		}
		sourceDays[src][date] = true
	}
	for _, d := range h.Days {
		if d == nil {
			continue
		}
		for src, a := range d.bySource {
			if a.Requests <= 0 {
				continue
			}
			addDay(src, d.date)
			bytes, err := json.Marshal(sourceDay(d, func(s usage.Source) bool { return src == s }))
			if err != nil {
				return out, err
			}
			sizes[src] += int64(len(bytes))
		}
	}
	for _, row := range h.Checkpoint {
		addDay(row.Response.Source, e.dayOf(row.Response.EndMs))
		b, err := json.Marshal(row)
		if err != nil {
			return out, err
		}
		sizes[row.Response.Source] += int64(len(b))
	}
	for date := range days {
		if out.From == "" || date < out.From {
			out.From = date
		}
		if date > out.Through {
			out.Through = date
		}
	}
	out.Days = len(days)
	for src, dates := range sourceDays {
		out.Sources = append(out.Sources, ArchiveSourceSize{Source: src, Days: len(dates), Bytes: sizes[src]})
	}
	slices.SortFunc(out.Sources, func(a, b ArchiveSourceSize) int { return cmp.Compare(a.Source, b.Source) })
	return out, nil
}
