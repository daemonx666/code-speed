package engine

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestParseBillSumsByDayAndModel(t *testing.T) {
	csv := "\ufeffusage_date_utc,model,token_type,cost_usd\n" +
		"2026-11-28,claude-sonnet-4-5,input,1.50\n" +
		"2026-11-28,claude-sonnet-4-5,output,\"$2.50\"\n" +
		"2026-11-29T00:00:00Z,claude-opus-4-5,input,10\n" +
		",Total,,14.00\n"
	b, err := ParseBill(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	if b.From != "2026-11-28" || b.To != "2026-11-29" || len(b.Lines) != 2 {
		t.Fatalf("bill %+v", b)
	}
	if l := b.Lines[1]; l.Model != "claude-sonnet-4-5" || l.CostMicro != 4_000_000 {
		t.Errorf("sonnet line %+v", l)
	}
	// OpenAI-style: Unix seconds and amount_value
	b, err = ParseBill(strings.NewReader("start_time,line_item,amount_value,amount_currency\n1796083200,gpt-5,0.25,usd\n"))
	if err != nil || len(b.Lines) != 1 || b.Lines[0].Date != "2026-12-01" || b.Lines[0].CostMicro != 250_000 {
		t.Fatalf("openai bill %+v %v", b, err)
	}
	if _, err := ParseBill(strings.NewReader("when,what\n1,2\n")); !errors.Is(err, ErrBillFormat) {
		t.Errorf("unknown header: %v", err)
	}
	if _, err := ParseBill(strings.NewReader("date,model,cost,currency\n2026-11-01,x,1,eur\n")); err == nil {
		t.Error("a non-USD bill should be refused")
	}
}

func TestReconcileMatchesDaysAndModels(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	day := func(d int) int64 { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC).UnixMilli() }
	n := 0
	add := func(d int, model string) {
		n++
		e.Response(usage.Response{Key: string(rune('a' + n)), Source: "claude", Model: model, EndMs: day(d), Final: true,
			Tokens: usage.Tokens{Input: 1_000_000, Output: 100_000}})
	}
	// 3 days × 2 models locally; the bill lists the same, plus a model
	// nobody here used, and misses one local day
	for d := 28; d <= 30; d++ {
		add(d, "claude-sonnet-4-5")
		add(d, "claude-opus-4-5")
	}
	var rows []string
	for d := 28; d <= 30; d++ {
		date := time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		rows = append(rows, date+",claude-sonnet-4-5-20250929,4.00")
		if d != 30 {
			rows = append(rows, date+",claude-opus-4-5,10.00")
		}
	}
	rows = append(rows, "2026-11-29,claude-haiku-4-5,0.31")
	b, err := ParseBill(strings.NewReader("date,model,cost\n" + strings.Join(rows, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	r := e.Reconcile(b)
	if r.Provider != "anthropic" || len(r.Rows) != 7 {
		t.Fatalf("provider %q rows %+v", r.Provider, r.Rows)
	}
	status := map[string]string{}
	for _, row := range r.Rows {
		status[row.Date+" "+row.Model] = row.Status
	}
	if status["2026-11-29 claude-haiku-4-5"] != "billOnly" || status["2026-11-30 claude-opus-4-5"] != "localOnly" ||
		status["2026-11-30 claude-sonnet-4-5"] != "" {
		t.Errorf("statuses %v", status)
	}
	if r.BillMicro != 32_310_000 || r.MatchedBill != 32_000_000 {
		t.Errorf("bill totals %d matched %d", r.BillMicro, r.MatchedBill)
	}
	if r.MatchedEst <= 0 || r.EstMicro <= r.MatchedEst || len(r.Sources) != 1 || r.Sources[0] != "claude" {
		t.Errorf("estimates %d matched %d sources %v", r.EstMicro, r.MatchedEst, r.Sources)
	}
	want := float64(r.MatchedBill) / float64(r.MatchedEst)
	if r.Multiplier < want-0.001 || r.Multiplier > want+0.001 {
		t.Errorf("multiplier %v, want about %v", r.Multiplier, want)
	}
}
