package engine

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

// Usage from an unfinished day is kept with its request key so rereading a
// surviving log replaces the saved contribution instead of adding to it.
type checkpointEntry struct {
	Response usage.Response `json:"response"`
	Micro    int64          `json:"costMicro,omitzero"`
	Priced   bool           `json:"priced"`
	Imported bool           `json:"imported,omitempty"`
}

func (saved checkpointEntry) entry() *entry {
	return &entry{r: saved.Response, cost: pricing.Cost{Known: saved.Priced, Micro: saved.Micro}, imported: saved.Imported}
}

func (en *entry) checkpointEntry() checkpointEntry {
	return checkpointEntry{Response: en.r, Micro: en.cost.Micro, Priced: en.cost.Known, Imported: en.imported}
}

// TrackOpenUsage keeps all open-day requests even if the recent request ring
// rolls over. The monitor calls this before it seeds the engine.
func (e *Engine) TrackOpenUsage(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.openSince = midnight(now, e.loc)
	if e.openUsage == nil {
		e.openUsage = make(map[string]*entry)
	}
}

func midnight(now time.Time, loc *time.Location) int64 {
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc).UnixMilli()
}

// CheckpointTime is the last successful manual or scheduled write.
func (e *Engine) CheckpointTime() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.checkpointTime
}

func (e *Engine) restoreCheckpoint(h historyFile) {
	e.checkpointTime = h.CheckpointTime
	e.checkpoint = h.Checkpoint
	e.addCheckpoint(h.Checkpoint)
}

func (e *Engine) addCheckpoint(rows []checkpointEntry) {
	if len(rows) == 0 {
		return
	}
	if e.openUsage == nil {
		e.openUsage = make(map[string]*entry)
	}
	for _, saved := range rows {
		r := saved.Response
		date := e.dayOf(r.EndMs)
		if r.Key == "" || r.EndMs <= 0 || date <= e.closed[r.Source] || e.wasCleaned(r.Source, date) ||
			(e.active != nil && !slices.Contains(e.active, r.Source)) || e.openUsage[r.Key] != nil {
			continue
		}
		en := saved.entry()
		e.openUsage[r.Key] = en
		e.dayFor(date).apply(en, 1, e.loc)
	}
}

func (e *Engine) usageCheckpoint(closed map[usage.Source]string, capture bool, today string) []checkpointEntry {
	keep := func(r usage.Response) bool { return e.dayOf(r.EndMs) > closed[r.Source] }
	var out []checkpointEntry
	for _, saved := range e.checkpoint {
		r := saved.Response
		// A disabled source has no new reads. Keep its last saved rows for
		// when the user turns it on again.
		if keep(r) && (!capture || (e.active != nil && !slices.Contains(e.active, r.Source))) {
			out = append(out, saved)
		}
	}
	if capture {
		for _, en := range e.openUsage {
			if keep(en.r) {
				out = append(out, en.checkpointEntry())
			}
		}
		// Engines used outside a monitor have no TrackOpenUsage call.
		if e.openSince == 0 {
			for key, en := range e.known {
				if e.openUsage[key] == nil && e.dayOf(en.r.EndMs) == today && keep(en.r) {
					out = append(out, en.checkpointEntry())
				}
			}
		}
		slices.SortFunc(out, func(a, b checkpointEntry) int { return cmp.Compare(a.Response.Key, b.Response.Key) })
	}
	return out
}

func (e *Engine) finishCheckpoint(h historyFile, now time.Time) {
	e.checkpointTime, e.checkpoint = h.CheckpointTime, h.Checkpoint
	if e.openSince != 0 {
		e.openSince = midnight(now, e.loc)
	}
	maps.DeleteFunc(e.openUsage, func(_ string, en *entry) bool {
		return e.dayOf(en.r.EndMs) <= h.Closed[en.r.Source]
	})
}
