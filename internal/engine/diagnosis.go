package engine

import (
	"cmp"
	"slices"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

// DiagnosisRange is the inclusive calendar span of the visible usage totals.
type DiagnosisRange struct {
	From    string `json:"from"`
	Through string `json:"through"`
}

// UnpricedIssue identifies a group of requests with the same pricing issue.
type UnpricedIssue struct {
	Date   string       `json:"date"`
	Source usage.Source `json:"source"`
	Model  string       `json:"model"`
	Count  int64        `json:"count"`
	Reason string       `json:"reason"`
	Detail string       `json:"detail,omitempty"`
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
		issues = append(issues, UnpricedIssue{key.date, key.Source, key.Model, n, reason.code, reason.detail})
	}
	if remainder > 0 {
		issues = append(issues, UnpricedIssue{key.date, key.Source, key.Model, remainder, fallback.code, fallback.detail})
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
	live := e.unpricedEvidence(e.known, today, today)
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
