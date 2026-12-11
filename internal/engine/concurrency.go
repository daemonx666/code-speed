package engine

import (
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// applyBusy counts a response in every minute of the day its timed span
// covers. A span that began the day before counts from midnight: that day
// may already be closed. Responses without a timed span count as untimed.
func (d *day) applyBusy(r usage.Response, sign int64, loc *time.Location) {
	if !r.Final {
		return
	}
	start, end, ok := r.Interval()
	if !ok {
		d.untimed[r.Source] += sign
		if d.untimed[r.Source] == 0 {
			delete(d.untimed, r.Source)
		}
		return
	}
	endT := time.UnixMilli(end - 1).In(loc)
	midnight := time.Date(endT.Year(), endT.Month(), endT.Day(), 0, 0, 0, 0, loc).UnixMilli()
	from := max(start, midnight)
	first := minuteOfDay(time.UnixMilli(from).In(loc))
	last := minuteOfDay(endT)
	m := d.busy[r.Source]
	if m == nil {
		m = &[1440]uint16{}
		d.busy[r.Source] = m
	}
	for i := first; i <= last; i++ {
		m[i] = uint16(int64(m[i]) + sign)
	}
}

func minuteOfDay(t time.Time) int { return min(t.Hour()*60+t.Minute(), 1439) }

// busy is a day's per-minute counts as runs of equal counts, the form the
// history file keeps (most minutes are zero).
type busy struct {
	// Runs are triples: first minute, minutes, count
	Runs    []int `json:"runs,omitempty"`
	Untimed int64 `json:"untimed,omitempty"`
}

func packBusy(m *[1440]uint16, untimed int64) busy {
	b := busy{Untimed: untimed}
	for i := 0; i < len(m); {
		j := i
		for j < len(m) && m[j] == m[i] {
			j++
		}
		if m[i] != 0 {
			b.Runs = append(b.Runs, i, j-i, int(m[i]))
		}
		i = j
	}
	return b
}

func (b busy) unpack() (*[1440]uint16, bool) {
	if len(b.Runs) == 0 || len(b.Runs)%3 != 0 {
		return nil, false
	}
	m := &[1440]uint16{}
	for i := 0; i < len(b.Runs); i += 3 {
		from, n, c := b.Runs[i], b.Runs[i+1], b.Runs[i+2]
		if from < 0 || n <= 0 || from+n > len(m) || c <= 0 || c > 65535 {
			return nil, false
		}
		for k := from; k < from+n; k++ {
			m[k] = uint16(c)
		}
	}
	return m, true
}

// Concurrency sums a period's generating minutes. BusyMin: minutes with a
// request generating; ParallelMin: with two or more; Max: the most at once
// in a minute; Avg: the mean over the busy minutes. Untimed counts the
// requests with no timed span, which aren't in any minute. Series is per
// hour for a day, per day otherwise.
type Concurrency struct {
	BusyMin     int64              `json:"busyMin"`
	ParallelMin int64              `json:"parallelMin"`
	Max         int64              `json:"max"`
	Avg         float64            `json:"avg"`
	Untimed     int64              `json:"untimed"`
	Series      []ConcurrencyPoint `json:"series"`
}

// ConcurrencyPoint is one hour or day: its busy and parallel minutes, and
// the most requests at once.
type ConcurrencyPoint struct {
	Label       string  `json:"label"`
	BusyMin     int64   `json:"busyMin"`
	ParallelMin int64   `json:"parallelMin"`
	Max         int64   `json:"max"`
	Avg         float64 `json:"avg,omitempty"` // over its busy minutes
	sum         int64
}

// concurrency adds up days (oldest first) for the agents keep accepts,
// per hour when byHour, else per day.
func concurrency(days []*day, keep func(usage.Source) bool, byHour bool) Concurrency {
	var c Concurrency
	var total int64
	if byHour {
		c.Series = make([]ConcurrencyPoint, 24)
		for h := range c.Series {
			c.Series[h].Label = time.Date(2000, 1, 1, h, 0, 0, 0, time.UTC).Format("15")
		}
	}
	for _, d := range days {
		var sum [1440]int64
		for src, m := range d.busy {
			if !keep(src) {
				continue
			}
			for i, n := range m {
				sum[i] += int64(n)
			}
		}
		for src, n := range d.untimed {
			if keep(src) {
				c.Untimed += n
			}
		}
		var p ConcurrencyPoint
		if !byHour {
			p.Label = d.date
		}
		for i, n := range sum {
			if n == 0 {
				continue
			}
			pt := &p
			if byHour {
				pt = &c.Series[i/60]
			}
			pt.BusyMin++
			if n >= 2 {
				pt.ParallelMin++
			}
			pt.Max = max(pt.Max, n)
			pt.sum += n
			c.BusyMin++
			if n >= 2 {
				c.ParallelMin++
			}
			c.Max = max(c.Max, n)
			total += n
		}
		if !byHour {
			c.Series = append(c.Series, p)
		}
	}
	if c.BusyMin > 0 {
		c.Avg = float64(total) / float64(c.BusyMin)
	}
	for i := range c.Series {
		if p := &c.Series[i]; p.BusyMin > 0 {
			p.Avg = float64(p.sum) / float64(p.BusyMin)
		}
	}
	if c.Series == nil {
		c.Series = []ConcurrencyPoint{}
	}
	return c
}
