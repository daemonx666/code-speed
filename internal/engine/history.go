package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// historyVersion changes when a saved day would be read differently, or
// its numbers made differently (2: Codex fast-tier prices; 3: speed and
// first-content spread per model; 4: reasoning effort), so the history
// is rebuilt from the logs once.
const historyVersion = 4

type historyFile struct {
	Version int `json:"version"`
	// Closed is, per agent, the last day counted here
	Closed         map[usage.Source]string          `json:"closed"`
	Restored       map[usage.Source]map[string]bool `json:"restored,omitempty"`
	Days           []*day                           `json:"days"`
	CheckpointTime int64                            `json:"checkpointMs,omitzero"`
	Checkpoint     []checkpointEntry                `json:"checkpoint,omitempty"`
	Cleanup        []archiveCleanupRange            `json:"cleanup,omitempty"`
	MessagesRead   bool                             `json:"messagesRead,omitempty"`
	SplitRead      bool                             `json:"splitRead,omitempty"`
}

// SetSources tells the engine which agents are being read, so the history
// closes their days and the logs are reread for an agent turned on.
func (e *Engine) SetSources(srcs []usage.Source) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.active = srcs
}

// activeSources lists the agents read: the ones set, else every one seen.
// Called with mu held.
func (e *Engine) activeSources() []usage.Source {
	if e.active != nil {
		return e.active
	}
	seen := map[usage.Source]bool{}
	for src := range e.closed {
		seen[src] = true
	}
	for _, d := range e.days {
		for src := range d.bySource {
			seen[src] = true
		}
	}
	var out []usage.Source
	for src := range seen {
		out = append(out, src)
	}
	return out
}

// LoadHistory reads the days kept by SaveHistory. A missing file is no
// history; a file that can't be read is set aside, not overwritten, and
// the history is rebuilt from the logs.
func (e *Engine) LoadHistory(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var h historyFile
	if err := json.Unmarshal(b, &h); err != nil {
		_ = os.Rename(path, path+".unreadable")
		return nil
	}
	if h.Version != historyVersion {
		e.mu.Lock()
		e.cleanup = h.Cleanup
		e.mu.Unlock()
		// kept, not deleted: an older build reads it if the user goes back
		_ = os.Rename(path, fmt.Sprintf("%s.v%d", path, h.Version))
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.archiveVersion++
	for _, d := range h.Days {
		if d != nil {
			e.days[d.date] = d
		}
	}
	for src, c := range h.Closed {
		e.closed[src] = c
	}
	e.restored = h.Restored
	e.msgsRead, e.splitRead = h.MessagesRead, h.SplitRead
	e.cleanup = h.Cleanup
	e.restoreCheckpoint(h)
	return nil
}

// SaveHistory writes every day before today to path and closes those days
// for the agents being read: a response of theirs that ends on one is not
// counted again. Written to a temporary file and renamed over the old.
func (e *Engine) SaveHistory(path string, nowMs int64) error {
	return e.saveHistory(path, nowMs, false)
}

// SaveDailyArchive also saves usage already read for the unfinished day.
func (e *Engine) SaveDailyArchive(path string, nowMs int64) error {
	return e.saveHistory(path, nowMs, true)
}

func (e *Engine) saveHistory(path string, nowMs int64, capture bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.UnixMilli(nowMs)
	h := e.historyForSave(now, capture)
	if capture {
		h.CheckpointTime = nowMs
	}
	if err := e.writeArchive(path, h); err != nil {
		return err
	}
	if !maps.Equal(e.closed, h.Closed) {
		e.archiveVersion++
		e.closed = h.Closed
	}
	e.finishCheckpoint(h, now)
	e.forgetMessageKeys()
	return nil
}

// historyForSave seals prior days, as far as they were read, and keeps only still-open requests in
// the checkpoint, including when a restore runs just after midnight.
func (e *Engine) historyForSave(now time.Time, capture bool) historyFile {
	yesterday := now.In(e.loc).AddDate(0, 0, -1).Format(time.DateOnly)
	h := e.history(yesterday)
	for _, src := range e.activeSources() {
		if through := min(yesterday, e.readThrough(src, yesterday)); h.Closed[src] < through {
			h.Closed[src] = through
		}
	}
	h.Checkpoint = e.usageCheckpoint(h.Closed, capture, now.In(e.loc).Format(time.DateOnly))
	return h
}

// history builds a file snapshot through the given day with e.mu held.
func (e *Engine) history(through string) historyFile {
	h := historyFile{Version: historyVersion, Closed: maps.Clone(e.closed), Restored: e.restored,
		CheckpointTime: e.checkpointTime, Checkpoint: e.checkpoint, Cleanup: e.cleanup, MessagesRead: e.msgsRead, SplitRead: e.splitRead}
	for date, d := range e.days {
		if date <= through {
			h.Days = append(h.Days, d)
		}
	}
	sort.Slice(h.Days, func(i, j int) bool { return h.Days[i].date < h.Days[j].date })
	return h
}

func writeHistory(path string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SeedSince is where reading the records of srcs starts (none given: of
// every agent being read): the day after the earliest day closed for one
// of them, or the beginning when one has no history yet.
func (e *Engine) SeedSince(srcs ...usage.Source) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(srcs) == 0 {
		srcs = e.activeSources()
	}
	if len(srcs) == 0 {
		return time.Time{}
	}
	earliest := ""
	for _, src := range srcs {
		c := e.closed[src]
		if c == "" {
			return time.Time{}
		}
		if earliest == "" || c < earliest {
			earliest = c
		}
	}
	d, err := time.ParseInLocation("2006-01-02", earliest, e.loc)
	if err != nil {
		return time.Time{}
	}
	return d.AddDate(0, 0, 1)
}

// Closed is the earliest day the history file holds for the agents being
// read, "" when one has none.
func (e *Engine) Closed() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := ""
	for _, src := range e.activeSources() {
		c := e.closed[src]
		if c == "" {
			return ""
		}
		if out == "" || c < out {
			out = c
		}
	}
	return out
}

// Forget drops what the history holds of src, every day, and reopens its
// days, so the next seed reads all of its logs again: its log folders
// changed, and old days of a new folder would otherwise be skipped.
func (e *Engine) Forget(src usage.Source) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.archiveVersion++
	delete(e.closed, src)
	maps.DeleteFunc(e.agents, func(_ string, st usage.AgentState) bool { return st.Source == src })
	maps.DeleteFunc(e.sessionStates, func(_ string, st usage.AgentState) bool { return st.Source == src })
	e.checkpoint = slices.DeleteFunc(e.checkpoint, func(saved checkpointEntry) bool { return saved.Response.Source == src })
	maps.DeleteFunc(e.openUsage, func(_ string, en *entry) bool { return en.r.Source == src })
	for _, d := range e.days {
		if e.restored[src][d.date] {
			continue
		}
		if a := d.bySource[src]; a != nil {
			d.total.sub(a)
			delete(d.bySource, src)
			delete(d.imported, src)
		}
		for k := range d.byModel {
			if k.Source == src {
				delete(d.byModel, k)
			}
		}
		for k := range d.byProject {
			if k.Source == src {
				delete(d.byProject, k)
			}
		}
		for k := range d.byEffort {
			if k.Source == src {
				delete(d.byEffort, k)
			}
		}
		for k := range d.dists {
			if k.Source == src {
				delete(d.dists, k)
			}
		}
		for k := range d.fast {
			if k.Source == src {
				delete(d.fast, k)
			}
		}
		delete(d.busy, src)
		delete(d.untimed, src)
		delete(d.hours, src)
		delete(d.msgs, src)
		d.dropSplit(src)
	}
	maps.DeleteFunc(e.msgKeys, func(key, _ string) bool { return strings.HasPrefix(key, string(src)+":") })
	for k, en := range e.known {
		if en.r.Source == src {
			delete(e.known, k)
		}
	}
	for k, en := range e.recent {
		if en.r.Source == src {
			delete(e.recent, k)
		}
	}
	for k, en := range e.lastHour {
		if en.r.Source == src {
			delete(e.lastHour, k)
		}
	}
}
