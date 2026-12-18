package engine

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// Some sources use a log path in their request keys. A stable digest lets a
// local log replace the imported request without exporting those paths.
func archiveRequestKey(r usage.Response) string {
	sum := sha256.Sum256([]byte(string(r.Source) + "\x00" + r.Key))
	return "backup:" + hex.EncodeToString(sum[:])
}

// Redact a fresh checkpoint copy, never the monitor's own request keys.
func (e *Engine) archiveRequests(rows []checkpointEntry, today string) []checkpointEntry {
	rows = slices.DeleteFunc(rows, func(row checkpointEntry) bool {
		return e.dayOf(row.Response.EndMs) != today
	})
	for i := range rows {
		r := &rows[i].Response
		if !rows[i].Imported {
			r.Key = archiveRequestKey(*r)
		}
		r.Agent = ""
		rows[i].Imported = false
	}
	slices.SortFunc(rows, func(a, b checkpointEntry) int { return cmp.Compare(a.Response.Key, b.Response.Key) })
	return rows
}

// When a backup is opened on a later day, its requests use the same
// date/source conflict rules as other historical totals. Only today's
// requests can be matched individually against live logs.
func (e *Engine) prepareArchiveRequests(h *portableHistory, today string) bool {
	days := make(map[string]*day)
	for _, d := range h.Days {
		days[d.date] = d
	}
	seen := make(map[string]bool, len(h.Checkpoint))
	open := h.Checkpoint[:0]
	for _, saved := range h.Checkpoint {
		r := saved.Response
		digest, ok := strings.CutPrefix(r.Key, "backup:")
		if !ok || len(digest) != 2*sha256.Size || seen[r.Key] || r.Source == "" || r.Agent != "" ||
			r.EndMs <= 0 || time.UnixMilli(r.EndMs).In(e.loc).Year() > 9999 || r.StartMs < 0 || r.FirstMs < 0 ||
			r.RecordedMicro < 0 || saved.Micro < 0 || (!saved.Priced && saved.Micro != 0) ||
			!archiveRowOK(&Agg{Tokens: r.Tokens}) {
			return false
		}
		if _, err := hex.DecodeString(digest); err != nil || strings.ToLower(digest) != digest {
			return false
		}
		seen[r.Key] = true
		saved.Imported = false
		date := e.dayOf(r.EndMs)
		if date == today {
			open = append(open, saved)
			continue
		}
		d := days[date]
		if d == nil {
			d = newDay(date)
			days[date] = d
			h.Days = append(h.Days, d)
		}
		d.apply(saved.entry(), 1, e.loc)
	}
	h.Checkpoint = open
	return true
}

func (e *Engine) compareArchiveRequests(incoming []checkpointEntry, today string) ([]ArchiveRestoreEntry, []checkpointEntry) {
	rows := []ArchiveRestoreEntry{}
	if len(incoming) == 0 {
		return rows, nil
	}
	local := map[string]checkpointEntry{}
	for _, saved := range e.archiveRequests(e.usageCheckpoint(e.closed, true, today), today) {
		local[saved.Response.Key] = saved
	}
	counts := map[ArchiveRestoreEntry]int64{}
	var pending []checkpointEntry
	for _, saved := range incoming {
		r := saved.Response
		status := "add"
		if current, ok := local[r.Key]; ok {
			status = "conflict"
			if current == saved {
				status = "duplicate"
			}
		} else if today <= e.closed[r.Source] || e.restored[r.Source][today] {
			status = "open"
		} else {
			saved.Imported = true
			pending = append(pending, saved)
		}
		counts[ArchiveRestoreEntry{Date: today, Source: r.Source, Status: status}]++
	}
	for row, count := range counts {
		row.Requests = count
		rows = append(rows, row)
	}
	return rows, pending
}
