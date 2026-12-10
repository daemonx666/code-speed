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
				series = QuotaSeries{}
			}
		}
		if len(series.Samples) == 0 {
			series = QuotaSeries{Source: q.Source, Kind: w.Kind, WindowMinutes: w.WindowMinutes}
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
		}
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
