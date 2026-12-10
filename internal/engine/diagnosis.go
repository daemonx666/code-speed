package engine

import (
	"cmp"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

// DiagnosisRange is the inclusive calendar span of the visible usage totals.
type DiagnosisRange struct {
	From    string `json:"from"`
	Through string `json:"through"`
}

// PricingCounts summarises the three groups shown in the pricing diagnosis.
type PricingCounts struct {
	Missing      int64 `json:"missing"`
	Backfill     int64 `json:"backfill"`
	NoPublicRate int64 `json:"noPublicRate"`
}

func CountPricingIssues(issues []UnpricedIssue) PricingCounts {
	var counts PricingCounts
	for _, issue := range issues {
		counts.add(issue.Reason, issue.Count)
	}
	return counts
}

func (c *PricingCounts) add(reason string, count int64) {
	switch reason {
	case pricing.ReasonNoPublicRate:
		c.NoPublicRate += count
	case "priced_now":
		c.Backfill += count
	default:
		c.Missing += count
	}
}

// TodayPricingCounts counts live usage without replaying logs. Today's
// charges already use the active price table and are outside repricing.
func (e *Engine) TodayPricingCounts(now time.Time) PricingCounts {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.todayPricingCounts(e.days[e.dayOf(now.UnixMilli())])
}

// todayPricingCounts reads the model totals with e.mu held.
func (e *Engine) todayPricingCounts(today *day) PricingCounts {
	var counts PricingCounts
	if today != nil {
		for model, row := range today.byModel {
			if row.Unpriced > 0 {
				counts.add(e.pricingFallback(model.Model, "request_detail_unavailable").code, row.Unpriced)
			}
		}
	}
	return counts
}

// ToolUsage is today's counted requests and prices needing review.
type ToolUsage struct {
	Date     string `json:"date"`
	Requests int64  `json:"requests"`
	Missing  int64  `json:"missing"`
}

func (e *Engine) TodayToolUsage(now time.Time, src usage.Source) ToolUsage {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := ToolUsage{Date: e.dayOf(now.UnixMilli())}
	d := e.days[out.Date]
	if d == nil || d.bySource[src] == nil {
		return out
	}
	out.Requests = d.bySource[src].Requests
	for model, row := range d.byModel {
		if model.Source == src && row.Unpriced > 0 &&
			e.pricingFallback(model.Model, "request_detail_unavailable").code != pricing.ReasonNoPublicRate {
			out.Missing += row.Unpriced
		}
	}
	return out
}

// PricingArchiveRevision changes when archived usage or its prices change.
func (e *Engine) PricingArchiveRevision() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.archiveVersion
}

// DiagnosisReplay limits a count-only replay to sources with unpriced
// archived usage in the intersection of the two date windows.
func (e *Engine) DiagnosisReplay(now time.Time, months int, span DiagnosisRange) (*Engine, time.Time, map[usage.Source]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	since := e.repriceStart(now, months)
	if date, err := time.ParseInLocation(time.DateOnly, span.From, e.loc); err == nil && date.After(since) {
		since = date
	}
	from := since.Format(time.DateOnly)
	sources := map[usage.Source]bool{}
	for date, day := range e.days {
		if date < from || date > span.Through {
			continue
		}
		for src, row := range day.bySource {
			if row.Unpriced > 0 && date <= e.closed[src] {
				sources[src] = true
			}
		}
	}
	return e.newReplay(since, sources), since, sources
}

// UnpricedIssue identifies a group of requests with the same pricing issue.
type UnpricedIssue struct {
	Date    string       `json:"date"`
	Source  usage.Source `json:"source"`
	Model   string       `json:"model"`
	Count   int64        `json:"count"`
	Reason  string       `json:"reason"`
	Detail  string       `json:"detail,omitempty"`
	CanBind bool         `json:"canBind,omitempty"`
}

type datedModel struct {
	date string
	modelKey
}

type pricingReason struct{ code, detail string }

func (e *Engine) unpricedEvidence(entries map[string]*entry, from, through string) map[datedModel]map[pricingReason]int64 {
	evidence := map[datedModel]map[pricingReason]int64{}
	for _, en := range entries {
		if en.cost.Known {
			continue
		}
		date := e.dayOf(en.r.EndMs)
		if date < from || date > through {
			continue
		}
		model := en.r.Model
		if model == "" {
			model = "unknown"
		}
		key := datedModel{date, modelKey{en.r.Source, model}}
		if evidence[key] == nil {
			evidence[key] = map[pricingReason]int64{}
		}
		code, detail := e.prices.ExplainUnpriced(en.r)
		evidence[key][pricingReason{code, detail}]++
	}
	return evidence
}

func reasonCount(reasons map[pricingReason]int64) int64 {
	var count int64
	for _, n := range reasons {
		count += n
	}
	return count
}

func addUnpriced(issues []UnpricedIssue, key datedModel, reasons map[pricingReason]int64, remainder int64, fallback pricingReason) []UnpricedIssue {
	for reason, n := range reasons {
		issues = append(issues, UnpricedIssue{key.date, key.Source, key.Model, n, reason.code, reason.detail, false})
	}
	if remainder > 0 {
		issues = append(issues, UnpricedIssue{key.date, key.Source, key.Model, remainder, fallback.code, fallback.detail, false})
	}
	return issues
}

// An explicit catalog rule can explain the model even without a matching log.
func (e *Engine) pricingFallback(model, otherwise string) pricingReason {
	code, detail := e.prices.ExplainUnpriced(usage.Response{Model: model})
	if code == "catalog_rule" || code == pricing.ReasonNoPublicRate {
		return pricingReason{code, detail}
	}
	return pricingReason{code: otherwise}
}

func (e *Engine) diagnoseUnpriced(replay *Engine, span DiagnosisRange, repriceFrom, today string, matched map[daySource]bool) []UnpricedIssue {
	var live map[datedModel]map[pricingReason]int64
	if today >= span.From && today <= span.Through {
		live = e.unpricedEvidence(e.known, today, today)
	}
	// A replay never takes a live snapshot, so its recent map still has
	// the response details gathered during the scan.
	historical := replay.unpricedEvidence(replay.recent, span.From, span.Through)
	var issues []UnpricedIssue
	for date, d := range e.days {
		if date < span.From || date > span.Through {
			continue
		}
		for model, row := range d.byModel {
			if row.Unpriced == 0 {
				continue
			}
			key := datedModel{date, model}
			if date == today {
				reasons := live[key]
				n := reasonCount(reasons)
				if n > row.Unpriced {
					reasons, n = nil, 0
				}
				issues = addUnpriced(issues, key, reasons, row.Unpriced-n, e.pricingFallback(model.Model, "request_detail_unavailable"))
				continue
			}
			if date > e.closed[model.Source] || !matched[daySource{date, model.Source}] {
				reason := "log_evidence_unavailable"
				if date < repriceFrom {
					reason = "outside_reprice_window"
				}
				issues = addUnpriced(issues, key, nil, row.Unpriced, e.pricingFallback(model.Model, reason))
				continue
			}
			replayed := replay.days[date].byModel[model]
			reasons := historical[key]
			if replayed.Unpriced == 0 {
				issues = addUnpriced(issues, key, nil, row.Unpriced, pricingReason{code: "priced_now"})
			} else if row.Unpriced == row.Requests && reasonCount(reasons) == replayed.Unpriced {
				issues = addUnpriced(issues, key, reasons, row.Unpriced-replayed.Unpriced, pricingReason{code: "priced_now"})
			} else {
				// The archive keeps counts but cannot identify the subset
				// that was unpriced when the day was originally saved.
				issues = addUnpriced(issues, key, nil, row.Unpriced, e.pricingFallback(model.Model, "request_detail_unavailable"))
			}
		}
	}
	slices.SortFunc(issues, func(a, b UnpricedIssue) int {
		return cmp.Or(cmp.Compare(b.Date, a.Date), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Model, b.Model),
			cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Detail, b.Detail))
	})
	return issues
}
