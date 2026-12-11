package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestYearSumsUpTheYearAndMatchesThePeriod(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	n := 0
	add := func(src usage.Source, model string, day time.Time, out int64, secs int64) {
		n++
		end := day.Add(12 * time.Hour).UnixMilli()
		e.Response(usage.Response{Key: fmt.Sprint("k", n), Source: src, Model: model,
			StartMs: end - secs*1000, EndMs: end, Final: true, Tokens: usage.Tokens{Input: 1000, Output: out}})
	}
	jan := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	for i := range 3 { // three days running in January
		for range 12 {
			add(usage.Codex, "gpt-6.2", jan.AddDate(0, 0, i), 1000, 10) // 100 tok/s
		}
	}
	for range 30 { // the busiest day, and a faster model
		add(usage.ClaudeCode, "claude-opus-5-5", time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), 2000, 10) // 200 tok/s
	}
	add(usage.Codex, "gpt-6.2", time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), 1000, 10) // last year
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC).UnixMilli()

	y := e.Year(now, 2026)
	if y.ActiveDays != 4 || y.Longest != 3 || y.Requests != 66 || !y.Partial || y.Through != "2026-12-11" {
		t.Fatalf("year: active %d longest %d requests %d partial %v through %s", y.ActiveDays, y.Longest, y.Requests, y.Partial, y.Through)
	}
	if len(y.Days) != 345 || y.Days[0].Date != "2026-01-01" {
		t.Fatalf("days %d from %s", len(y.Days), y.Days[0].Date)
	}
	if y.BusyDay != "2026-03-02" || len(y.Agents) != 2 || y.Agents[0].Source != usage.ClaudeCode {
		t.Fatalf("busy %s, agents %+v", y.BusyDay, y.Agents)
	}
	if y.Fastest == nil || y.Fastest.Model != "claude-opus-5-5" || y.Fastest.N != 30 {
		t.Fatalf("fastest %+v", y.Fastest)
	}
	// the same numbers as the year period
	if p := e.Period(now, PeriodYear); p.Requests != y.Requests || p.Total() != y.Tokens {
		t.Fatalf("period %d/%d, year %d/%d", p.Requests, p.Total(), y.Requests, y.Tokens)
	}
	if got := e.Years(); len(got) != 2 || got[0] != 2026 || got[1] != 2025 {
		t.Fatalf("years %v", got)
	}
	// a whole past year
	if old := e.Year(now, 2025); old.Partial || len(old.Days) != 365 || old.ActiveDays != 1 || old.Fastest != nil {
		t.Fatalf("2025: partial %v days %d active %d", old.Partial, len(old.Days), old.ActiveDays)
	}
	c := e.Card(now)
	if c.Date != "2026-12-11" || len(c.Last30) != 30 || c.TokensAll != y.Tokens+2000 || c.Tokens30 != 0 {
		t.Fatalf("card %s all %d 30 %d", c.Date, c.TokensAll, c.Tokens30)
	}
}
