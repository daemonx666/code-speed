package engine

import (
	"maps"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// A day is sealed in the history file once every record of it was read: a
// sealed day's records are never read again. The monitor says how far it
// got, so quitting during the first read, or an agent whose database or
// API failed, leaves the days open for the next start instead of sealing
// them half empty.
type reads struct {
	files  int64                  // when every log file was last read to its end, ms; 0: not yet
	polled map[usage.Source]int64 // the same for the agents that are polled
}

// TrackReads makes sealing wait for MarkFilesRead and, for the polled
// agents, MarkPolled. Without it every active agent counts as read.
func (e *Engine) TrackReads(polled []usage.Source) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reads = &reads{polled: map[usage.Source]int64{}}
	for _, src := range polled {
		e.reads.polled[src] = 0
	}
}

// MarkFilesRead says every log file held at the given time was read.
func (e *Engine) MarkFilesRead(at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reads != nil {
		e.reads.files = max(e.reads.files, at.UnixMilli())
	}
}

// MarkPolled says a poll begun at the given time read what src had.
func (e *Engine) MarkPolled(src usage.Source, at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reads == nil {
		return
	}
	if last, ok := e.reads.polled[src]; ok {
		e.reads.polled[src] = max(last, at.UnixMilli())
	}
}

// readThrough is the last day of src read whole: the day before its last
// complete read, "" when there was none. Called with mu held.
func (e *Engine) readThrough(src usage.Source, yesterday string) string {
	if e.reads == nil {
		return yesterday
	}
	at, polled := e.reads.polled[src]
	if !polled {
		at = e.reads.files
	}
	if at == 0 {
		return ""
	}
	return time.UnixMilli(at).In(e.loc).AddDate(0, 0, -1).Format(time.DateOnly)
}

// writeArchive writes h without the usage of days still open: the next
// start reads it from the records again, and would count it twice.
// Called with mu held.
func (e *Engine) writeArchive(path string, h historyFile) error {
	if e.reads != nil {
		h.Days = slices.Clone(h.Days)
		for i, d := range h.Days {
			sealed := func(src usage.Source) bool { return d.date <= h.Closed[src] || h.Restored[src][d.date] }
			for _, src := range slices.Concat(slices.Collect(maps.Keys(d.bySource)), slices.Collect(maps.Keys(d.msgs))) {
				if !sealed(src) {
					h.Days[i] = sourceDay(d, sealed)
					break
				}
			}
		}
		h.Days = slices.DeleteFunc(h.Days, func(d *day) bool { return len(d.bySource) == 0 })
	}
	return writeHistory(path, h)
}
