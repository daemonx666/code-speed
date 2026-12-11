package engine

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"os"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

const (
	quotaMaxAge      = 6 * time.Hour
	quotaResetJitter = int64(60_000) // countdown-based reports can differ slightly
	quotaBucketMs    = int64(5 * 60_000)
	quotaMaxMinutes  = int64(31 * 24 * 60)
)

// QuotaStale is shared by the tray and the quota history forecast.
func QuotaStale(observedMs, resetsAtMs, nowMs int64) bool {
	return observedMs <= 0 || observedMs > nowMs || nowMs-observedMs > quotaMaxAge.Milliseconds() ||
		(resetsAtMs != 0 && resetsAtMs <= nowMs)
}

type QuotaSample struct {
	AtMs        int64   `json:"atMs"`
	UsedPercent float64 `json:"usedPercent"`
}

type quotaSeriesKey struct {
	source  usage.Source
	kind    string
	minutes int64
}

type QuotaSeries struct {
	Source        usage.Source  `json:"source"`
	Kind          string        `json:"kind"`
	WindowMinutes int64         `json:"windowMinutes"`
	ResetsAtMs    int64         `json:"resetsAtMs"`
	Samples       []QuotaSample `json:"samples"`
	// Past are the finished cycles, oldest first, kept quotaPastMaxAge
	Past []QuotaPastWindow `json:"past,omitempty"`
}

// QuotaPastWindow is one finished cycle of a window: kept as a summary
// when the next cycle starts, its use filled in from the hourly history
// when shown.
type QuotaPastWindow struct {
	StartMs     int64   `json:"startMs"`
	EndMs       int64   `json:"endMs"`
	PeakPercent float64 `json:"peakPercent"`
	Samples     int     `json:"samples"`
	// EarlyReset: the next cycle began before this one's reset time (the
	// provider reset the limit early), so EndMs is when it was first seen
	EarlyReset bool `json:"earlyReset,omitzero"`
	// filled in by QuotaHistory, not kept
	Tokens    int64 `json:"tokens,omitzero"`
	CostMicro int64 `json:"costMicro,omitzero"`
	// Approx: the cycle doesn't start or end on the hour, so its use counts
	// its first and last hour whole
	Approx bool `json:"approx,omitzero"`
	// GapMs is the time from the previous cycle's end to this one's start
	// (0 for the first), GapTokens the use in that gap: none means idle,
	// some means no quota reading covered it
	GapMs     int64 `json:"gapMs,omitzero"`
	GapTokens int64 `json:"gapTokens,omitzero"`
}

// quotaPastMaxAge is how long finished cycles are kept, as the samples.
const quotaPastMaxAge = quotaMaxMinutes * 60_000

// close turns the current cycle into a past one and drops past cycles
// older than quotaPastMaxAge before nowMs, the time the next cycle was
// first seen (or now). A cycle the next one cut short ends there.
func (s *QuotaSeries) close(nowMs int64) {
	if len(s.Samples) > 0 && s.ResetsAtMs > 0 {
		w := QuotaPastWindow{StartMs: s.ResetsAtMs - s.WindowMinutes*60_000, EndMs: s.ResetsAtMs, Samples: len(s.Samples)}
		if last := s.Samples[len(s.Samples)-1].AtMs; nowMs < w.EndMs && nowMs > last {
			w.EndMs, w.EarlyReset = nowMs, true
		}
		for _, x := range s.Samples {
			w.PeakPercent = max(w.PeakPercent, x.UsedPercent)
		}
		if n := len(s.Past); n == 0 || s.Past[n-1].EndMs < w.EndMs {
			s.Past = append(s.Past, w)
		}
	}
	s.Past = slices.DeleteFunc(s.Past, func(w QuotaPastWindow) bool { return w.EndMs < nowMs-quotaPastMaxAge })
}

type QuotaHistoryView struct {
	QuotaSeries
	ObservedMs   int64 `json:"observedMs"`
	Stale        bool  `json:"stale"`
	RunsOutAtMs  int64 `json:"runsOutAtMs,omitempty"`
	LastsToReset bool  `json:"lastsToReset,omitempty"`
}

type quotaHistory struct {
	series         map[quotaSeriesKey]QuotaSeries
	version, saved uint64
}

func quotaHistoryKey(src usage.Source, w usage.QuotaWindow) (quotaSeriesKey, bool) {
	if src != usage.Codex && src != usage.ClaudeCode {
		return quotaSeriesKey{}, false
	}
	var kind string
	switch w.Kind {
	case "fiveHour", "sevenDay":
		kind = w.Kind
	case "other":
		if src != usage.Codex {
			return quotaSeriesKey{}, false
		}
		kind = w.Kind
	default:
		return quotaSeriesKey{}, false
	}
	return quotaSeriesKey{src, kind, w.WindowMinutes}, w.WindowMinutes > 0 && w.WindowMinutes <= quotaMaxMinutes
}

func (h *quotaHistory) record(q usage.Quota) {
	for _, w := range q.Windows {
		key, ok := quotaHistoryKey(q.Source, w)
		if !ok || !validQuotaSample(q.ObservedMs, w) {
			continue
		}
		if h.series == nil {
			h.series = make(map[quotaSeriesKey]QuotaSeries)
		}
		series := h.series[key]
		reset := w.ResetsAtMs
		if len(series.Samples) > 0 {
			last := series.Samples[len(series.Samples)-1].AtMs
			delta := reset - series.ResetsAtMs
			sameWindow := delta >= -quotaResetJitter && delta <= quotaResetJitter &&
				q.ObservedMs < series.ResetsAtMs && last < reset
			switch {
			case sameWindow && q.ObservedMs < last:
				reset = series.ResetsAtMs
			case !sameWindow && (q.ObservedMs <= last || delta <= 0):
				continue // replay must not replace a newer cycle
			case !sameWindow:
				series.close(q.ObservedMs)
				series = QuotaSeries{Past: series.Past}
			}
		}
		if len(series.Samples) == 0 {
			series = QuotaSeries{Source: q.Source, Kind: w.Kind, WindowMinutes: w.WindowMinutes, Past: series.Past}
		}
		samples := series.Samples
		bucket := q.ObservedMs / quotaBucketMs
		i, found := slices.BinarySearchFunc(samples, bucket, func(s QuotaSample, b int64) int {
			return cmp.Compare(s.AtMs/quotaBucketMs, b)
		})
		sample := QuotaSample{AtMs: q.ObservedMs, UsedPercent: min(100, w.UsedPercent)}
		if found {
			if sample.AtMs < samples[i].AtMs || (sample == samples[i] && reset == series.ResetsAtMs) {
				continue
			}
			samples[i] = sample
		} else {
			samples = slices.Insert(samples, i, sample)
		}
		start := reset - w.WindowMinutes*60_000
		first, _ := slices.BinarySearchFunc(samples, start, func(s QuotaSample, bound int64) int {
			return cmp.Compare(s.AtMs, bound)
		})
		series.ResetsAtMs, series.Samples = reset, samples[first:]
		h.series[key] = series
		h.version++
	}
}

func validQuotaSample(at int64, w usage.QuotaWindow) bool {
	return at > 0 && at < w.ResetsAtMs && at >= w.ResetsAtMs-w.WindowMinutes*60_000 &&
		!math.IsNaN(w.UsedPercent) && !math.IsInf(w.UsedPercent, 0) && w.UsedPercent >= 0
}

func compareQuotaSeries(a, b QuotaSeries) int {
	return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.WindowMinutes, b.WindowMinutes), cmp.Compare(a.Kind, b.Kind))
}

// QuotaHistory includes only the latest cycle per window. After reset the
// previous samples are withheld until the provider reports the new cycle.
func (e *Engine) QuotaHistory(nowMs int64) []QuotaHistoryView {
	e.mu.Lock()
	defer e.mu.Unlock()
	result := make([]QuotaHistoryView, 0, len(e.quotaHistory.series))
	for _, series := range e.quotaHistory.series {
		if e.active != nil && !slices.Contains(e.active, series.Source) {
			continue
		}
		latest := e.quotas[series.Source]
		if latest.ObservedMs >= series.Samples[len(series.Samples)-1].AtMs &&
			!slices.ContainsFunc(latest.Windows, func(w usage.QuotaWindow) bool {
				return w.Kind == series.Kind && w.WindowMinutes == series.WindowMinutes
			}) {
			continue // the provider no longer reports this limit
		}
		end, _ := slices.BinarySearchFunc(series.Samples, nowMs, func(s QuotaSample, now int64) int {
			return cmp.Compare(s.AtMs, now)
		})
		if end < len(series.Samples) && series.Samples[end].AtMs == nowMs {
			end++
		}
		if end == 0 {
			continue
		}
		last := series.Samples[end-1]
		view := QuotaHistoryView{QuotaSeries: series, ObservedMs: last.AtMs,
			Stale: QuotaStale(last.AtMs, series.ResetsAtMs, nowMs)}
		view.Samples = nil
		if series.ResetsAtMs > nowMs {
			view.Samples = slices.Clone(series.Samples[:end])
		} else {
			// the last cycle has ended but no reading of the next came yet
			series.close(nowMs)
		}
		view.Past = e.pastWindows(series.Source, series.Past)
		if !view.Stale {
			// Use the same newest quota and time basis as Snapshot.
			window := usage.QuotaWindow{Kind: series.Kind, WindowMinutes: series.WindowMinutes,
				ResetsAtMs: series.ResetsAtMs, UsedPercent: last.UsedPercent}
			if pace := PaceOf(window, nowMs); pace != nil {
				view.LastsToReset = pace.LastsToReset
				if pace.RunsOutInMs > 0 {
					view.RunsOutAtMs = nowMs + pace.RunsOutInMs
				}
			}
		}
		result = append(result, view)
	}
	slices.SortFunc(result, func(a, b QuotaHistoryView) int { return compareQuotaSeries(a.QuotaSeries, b.QuotaSeries) })
	return result
}

// LoadQuotaHistory reads the local series before the monitor starts seeding.
func (e *Engine) LoadQuotaHistory(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var series []QuotaSeries
	if err := json.Unmarshal(b, &series); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range series {
		window := usage.QuotaWindow{Kind: s.Kind, WindowMinutes: s.WindowMinutes, ResetsAtMs: s.ResetsAtMs}
		for _, sample := range s.Samples {
			window.UsedPercent = sample.UsedPercent
			e.quotaHistory.record(usage.Quota{Source: s.Source, ObservedMs: sample.AtMs, Windows: []usage.QuotaWindow{window}})
		}
		if key, ok := quotaHistoryKey(s.Source, window); ok && len(s.Past) > 0 {
			loaded := e.quotaHistory.series[key]
			if loaded.Source == "" {
				loaded = QuotaSeries{Source: s.Source, Kind: s.Kind, WindowMinutes: s.WindowMinutes}
			}
			loaded.Past = make([]QuotaPastWindow, 0, len(s.Past))
			for _, p := range s.Past {
				if p.EndMs > p.StartMs {
					loaded.Past = append(loaded.Past, QuotaPastWindow{StartMs: p.StartMs, EndMs: p.EndMs,
						PeakPercent: p.PeakPercent, Samples: p.Samples, EarlyReset: p.EarlyReset})
				}
			}
			if e.quotaHistory.series == nil {
				e.quotaHistory.series = make(map[quotaSeriesKey]QuotaSeries)
			}
			e.quotaHistory.series[key] = loaded
		}
	}
	e.quotaHistory.saved = e.quotaHistory.version
	return nil
}

// SaveQuotaHistory writes changed series only. The monitor serializes writes.
func (e *Engine) SaveQuotaHistory(path string) error {
	e.mu.Lock()
	version := e.quotaHistory.version
	if e.quotaHistory.saved == version {
		e.mu.Unlock()
		return nil
	}
	series := make([]QuotaSeries, 0, len(e.quotaHistory.series))
	for _, s := range e.quotaHistory.series {
		s.Samples = slices.Clone(s.Samples)
		series = append(series, s)
	}
	e.mu.Unlock()
	slices.SortFunc(series, compareQuotaSeries)
	if err := writeHistory(path, series); err != nil {
		return err
	}
	e.mu.Lock()
	e.quotaHistory.saved = version
	e.mu.Unlock()
	return nil
}

// pastWindows fills finished cycles with the source's use from the hourly
// history, and the gap before each. With e.mu held.
func (e *Engine) pastWindows(src usage.Source, past []QuotaPastWindow) []QuotaPastWindow {
	if len(past) == 0 {
		return nil
	}
	out := slices.Clone(past)
	for i := range out {
		w := &out[i]
		// a cycle the next one began inside of was reset early: it ended
		// where the next began (cycles kept before EarlyReset existed too)
		if i+1 < len(out) && out[i+1].StartMs < w.EndMs && out[i+1].StartMs > w.StartMs {
			w.EndMs, w.EarlyReset = out[i+1].StartMs, true
		}
		w.Tokens, w.CostMicro, w.Approx = e.hourUse(src, w.StartMs, w.EndMs)
		if i > 0 {
			if prev := out[i-1].EndMs; w.StartMs > prev {
				w.GapMs = w.StartMs - prev
				w.GapTokens, _, _ = e.hourUse(src, prev, w.StartMs)
			}
		}
	}
	return out
}

// hourUse sums a source's hourly history over [from, to): every hour that
// starts in the span, and the partial hour it starts in. approx says the
// span's ends don't fall on the hour. With e.mu held.
func (e *Engine) hourUse(src usage.Source, from, to int64) (tokens, cost int64, approx bool) {
	start := time.UnixMilli(from).In(e.loc).Truncate(time.Hour)
	approx = start.UnixMilli() != from || time.UnixMilli(to).In(e.loc).Truncate(time.Hour).UnixMilli() != to
	for t := start; t.UnixMilli() < to; t = t.Add(time.Hour) {
		d := e.days[t.Format("2006-01-02")]
		if d == nil {
			continue
		}
		if hs := d.hours[src]; hs != nil {
			h := hs[t.Hour()]
			tokens += h.Tokens
			cost += h.CostMicro
		}
	}
	return tokens, cost, approx
}
