package engine

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// BillLine is one day of one model on a provider's bill, in micro-USD.
type BillLine struct {
	Date      string `json:"date"` // YYYY-MM-DD, as the bill dates it (UTC for both vendors)
	Model     string `json:"model"`
	CostMicro int64  `json:"costMicro"`
}

// Bill is a provider's cost export summed by day and model.
type Bill struct {
	Lines    []BillLine `json:"lines"`
	From, To string     // first and last day
}

// ErrBillFormat is a CSV whose header has no date, model and cost columns.
var ErrBillFormat = errors.New("unsupported bill: needs a date, a model and a cost (USD) column")

// The header names a bill's columns go by, the best first. Matching is on
// the lower-cased, trimmed header; the Anthropic Console and OpenAI cost
// exports both name theirs among these.
// ASSUMPTION: unverified against real exports; any CSV with these columns
// is read the same way.
var (
	billDateCols  = []string{"date", "usage_date_utc", "usage_date", "day", "start_time_iso", "starting_at", "start_time", "bucket_start_time"}
	billModelCols = []string{"model", "model_name", "model_id", "line_item"}
	billCostCols  = []string{"cost_usd", "cost (usd)", "total_cost_usd", "amount_value", "cost", "amount", "total_cost", "usd"}
)

func billColumn(header []string, names []string) int {
	for _, n := range names {
		if i := slices.Index(header, n); i >= 0 {
			return i
		}
	}
	return -1
}

// ParseBill reads a cost CSV into lines summed by day and model. A file
// without the columns is ErrBillFormat; a currency column other than USD
// is refused too.
func ParseBill(r io.Reader) (Bill, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if err != nil {
		return Bill{}, ErrBillFormat
	}
	for i, h := range header {
		header[i] = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
	}
	dateCol, modelCol, costCol := billColumn(header, billDateCols), billColumn(header, billModelCols), billColumn(header, billCostCols)
	if dateCol < 0 || modelCol < 0 || costCol < 0 {
		return Bill{}, ErrBillFormat
	}
	currencyCol := billColumn(header, []string{"currency", "amount_currency", "cost_currency"})

	type key struct{ date, model string }
	sums := map[key]int64{}
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Bill{}, fmt.Errorf("line %d: %v", line, err)
		}
		if len(rec) <= max(dateCol, modelCol, costCol) {
			continue
		}
		if currencyCol >= 0 && currencyCol < len(rec) {
			if c := strings.ToLower(strings.TrimSpace(rec[currencyCol])); c != "" && c != "usd" {
				return Bill{}, fmt.Errorf("line %d: currency %s, only USD bills can be compared", line, rec[currencyCol])
			}
		}
		date, ok := billDate(rec[dateCol])
		model := strings.TrimSpace(rec[modelCol])
		if !ok || model == "" {
			continue // a total or blank row
		}
		usd, err := strconv.ParseFloat(strings.NewReplacer("$", "", ",", "", " ", "").Replace(rec[costCol]), 64)
		if err != nil || math.IsNaN(usd) || math.IsInf(usd, 0) {
			return Bill{}, fmt.Errorf("line %d: cost %q is not a number", line, rec[costCol])
		}
		sums[key{date, model}] += int64(math.Round(usd * 1e6))
	}
	if len(sums) == 0 {
		return Bill{}, errors.New("the bill has no dated rows")
	}
	var b Bill
	for k, v := range sums {
		b.Lines = append(b.Lines, BillLine{Date: k.date, Model: k.model, CostMicro: v})
	}
	slices.SortFunc(b.Lines, func(x, y BillLine) int {
		return cmp.Or(cmp.Compare(y.Date, x.Date), cmp.Compare(x.Model, y.Model))
	})
	b.To, b.From = b.Lines[0].Date, b.Lines[len(b.Lines)-1].Date
	return b, nil
}

// billDate reads a date, a date-time or Unix seconds as a UTC day.
func billDate(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 10 {
		if t, err := time.Parse(time.DateOnly, s[:10]); err == nil {
			return t.Format(time.DateOnly), true
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1e9 && n < 1e10 {
		return time.Unix(n, 0).UTC().Format(time.DateOnly), true
	}
	return "", false
}

// ReconRow is one day and model: the bill's cost and the estimate for the
// same model from local logs. Status is "" when both have it, "billOnly"
// for a bill row no local request matches, "localOnly" for local use of
// the bill's provider the bill doesn't list.
type ReconRow struct {
	Date      string         `json:"date"`
	Model     string         `json:"model"`
	BillMicro int64          `json:"billMicro"`
	EstMicro  int64          `json:"estMicro"`
	Sources   []usage.Source `json:"sources,omitempty"`
	Status    string         `json:"status,omitempty"`
}

// Reconciliation compares a bill with the local estimate day by day.
// Matched sums only the rows both have, which is what Multiplier (bill
// over estimate, 0 when there is nothing to compare) is taken from.
type Reconciliation struct {
	From        string         `json:"from"`
	To          string         `json:"to"`
	Provider    string         `json:"provider,omitempty"`
	Rows        []ReconRow     `json:"rows"`
	BillMicro   int64          `json:"billMicro"`
	EstMicro    int64          `json:"estMicro"`
	MatchedBill int64          `json:"matchedBillMicro"`
	MatchedEst  int64          `json:"matchedEstMicro"`
	Multiplier  float64        `json:"multiplier,omitempty"`
	Sources     []usage.Source `json:"sources,omitempty"` // agents behind the matched rows
}

// canonModel is the price table's id for a model, or the id lower-cased
// when the table doesn't know it; and that model's provider.
func (e *Engine) canonModel(model string) (id, provider string) {
	if res := e.prices.Resolve(model, ""); res.Model != nil {
		return res.Model.ID, strings.ToLower(res.Model.Provider)
	}
	return strings.ToLower(strings.TrimSpace(model)), ""
}

// Reconcile matches a bill's rows with the local per-day, per-model costs
// (model ids normalised through the price table). Local days are the
// machine's calendar days; both vendors date their bills in UTC, so rows
// near midnight can land a day apart.
func (e *Engine) Reconcile(b Bill) Reconciliation {
	e.mu.Lock()
	defer e.mu.Unlock()

	type key struct{ date, model string }
	rows := map[key]*ReconRow{}
	providers := map[string]int{}
	row := func(k key) *ReconRow {
		r := rows[k]
		if r == nil {
			r = &ReconRow{Date: k.date, Model: k.model}
			rows[k] = r
		}
		return r
	}
	for _, l := range b.Lines {
		id, prov := e.canonModel(l.Model)
		if prov != "" {
			providers[prov]++
		}
		row(key{l.Date, id}).BillMicro += l.CostMicro
	}
	// the bill's provider: the one most of its rows are priced as
	var provider string
	for p, n := range providers {
		if n > providers[provider] || (n == providers[provider] && p < provider) {
			provider = p
		}
	}

	billed := map[string]bool{} // models the bill names
	for k := range rows {
		billed[k.model] = true
	}
	for date := b.From; date <= b.To; date = nextDate(date) {
		d := e.days[date]
		if d == nil {
			continue
		}
		for mk, a := range d.byModel {
			id, prov := e.canonModel(mk.Model)
			if !billed[id] && (provider == "" || prov != provider) {
				continue
			}
			r := row(key{date, id})
			r.EstMicro += a.CostMicro
			if !slices.Contains(r.Sources, mk.Source) {
				r.Sources = append(r.Sources, mk.Source)
			}
		}
	}

	out := Reconciliation{From: b.From, To: b.To, Provider: provider}
	for _, r := range rows {
		slices.Sort(r.Sources)
		out.BillMicro += r.BillMicro
		out.EstMicro += r.EstMicro
		switch {
		case r.EstMicro == 0 && len(r.Sources) == 0:
			r.Status = "billOnly"
		case r.BillMicro == 0:
			r.Status = "localOnly"
		default:
			out.MatchedBill += r.BillMicro
			out.MatchedEst += r.EstMicro
			for _, s := range r.Sources {
				if !slices.Contains(out.Sources, s) {
					out.Sources = append(out.Sources, s)
				}
			}
		}
		out.Rows = append(out.Rows, *r)
	}
	slices.Sort(out.Sources)
	slices.SortFunc(out.Rows, func(x, y ReconRow) int {
		return cmp.Or(cmp.Compare(y.Date, x.Date), cmp.Compare(x.Model, y.Model))
	})
	if out.MatchedEst > 0 && out.MatchedBill > 0 {
		out.Multiplier = math.Round(float64(out.MatchedBill)/float64(out.MatchedEst)*1000) / 1000
	}
	return out
}

func nextDate(date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return "9999-12-31"
	}
	return t.AddDate(0, 0, 1).Format(time.DateOnly)
}
