package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestCostAttributionUsesHeadlinePeriods(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	old := withProject(resp("old", "/old", 0, at(6, 9), 400), usage.Codex, "old-project")
	old.Tokens.CachedInput = 500
	e.Response(old)

	growing := withProject(resp("growing-before", "/g", 0, at(6, 9), 100), usage.Codex, "growing-project")
	e.Response(growing)
	growing.Key, growing.EndMs, growing.Tokens.Output, growing.Tokens.CachedInput = "growing-after", at(12, 9), 2_000, 600
	e.Response(growing)

	added := withProject(resp("added", "/added", 0, at(14, 9), 200), usage.ClaudeCode, "new-project")
	added.Model = "claude-sonnet-4-6"
	e.Response(added)

	view := e.PeriodWithAttribution(at(14, 12), PeriodWeek, CostDayBaseline{}, "2026-11-14")
	attr := view.Attribution
	if view.Focused == nil || view.Focused.Requests != 1 || view.Requests != 2 || view.Prev.Requests != 2 ||
		attr == nil || attr.ToolOnly || view.CostMicro <= view.Prev.CostMicro {
		t.Fatalf("wrong weekly comparison: focused=%+v, requests=%d/%d, attribution=%+v", view.Focused, view.Requests, view.Prev.Requests, attr)
	}
	for _, rows := range [][]CostChange{attr.ByProject, attr.ByModel, attr.BySource} {
		var total, last int64
		for i, row := range rows {
			magnitude := max(row.DeltaMicro, -row.DeltaMicro)
			if magnitude == 0 || (i > 0 && magnitude > last) {
				t.Fatalf("drivers not ranked by size: %+v", rows)
			}
			total += row.DeltaMicro
			last = magnitude
		}
		if total != view.CostMicro-view.Prev.CostMicro {
			t.Fatalf("drivers sum to %d, comparison is %d: %+v", total, view.CostMicro-view.Prev.CostMicro, rows)
		}
	}
	growthIndex := slices.IndexFunc(attr.ByProject, func(row CostChange) bool { return row.Name == "growing-project" })
	if growthIndex < 0 {
		t.Fatalf("missing growing project in %+v", attr.ByProject)
	}
	growth := attr.ByProject[growthIndex]
	if growth.Before.CacheHit == nil || *growth.Before.CacheHit != 0 || growth.After.CacheHit == nil ||
		*growth.After.CacheHit != 60 || growth.Before.Tokens != 1100 || growth.After.Tokens != 3000 {
		t.Fatalf("wrong period details: %+v", growth)
	}
	for name, delta := range map[string]int64{"old-project": -1, "new-project": 1} {
		index := slices.IndexFunc(attr.ByProject, func(row CostChange) bool { return row.Name == name })
		if index < 0 {
			t.Fatalf("missing project %q in %+v", name, attr.ByProject)
		}
		row := attr.ByProject[index]
		if row.After.Requests-row.Before.Requests != delta ||
			(delta < 0 && (row.DeltaMicro >= 0 || row.After.CacheHit != nil)) ||
			(delta > 0 && (row.DeltaMicro <= 0 || row.Before.CacheHit != nil)) {
			t.Fatalf("wrong requests or cost direction for %q: %+v", name, row)
		}
	}
	if view := e.PeriodWithAttribution(at(14, 12), PeriodAll, CostDayBaseline{}); view.Attribution != nil {
		t.Fatal("all time has no comparison period")
	}
}

func TestCostAttributionDayReconcilesYesterdayThroughTheCurrentHour(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	morning := withProject(resp("am", "/f", 0, at(13, 9), 120), usage.Codex, "morning")
	morning.Tokens.CachedInput = 200
	afternoon := withProject(resp("pm", "/f", 0, at(13, 16), 300), usage.Codex, "afternoon")
	today := withProject(resp("today", "/f", 0, at(14, 8), 220), usage.Codex, "morning")
	for _, r := range []usage.Response{morning, afternoon, today} {
		e.Response(r)
	}

	now := at(14, 12)
	replay, since, sources := e.CostDayReplay(now)
	if replay == nil || since.UnixMilli() != at(13, 0) || !sources[usage.Codex] {
		t.Fatalf("wrong replay: since=%v sources=%v", since, sources)
	}
	replay.Response(morning)
	partial := e.PeriodWithAttribution(now, PeriodDay, e.BuildCostDayBaseline(now, replay))
	if partial.Prev.Requests != 1 || !partial.Attribution.ToolOnly ||
		len(partial.Attribution.ByProject) != 0 || len(partial.Attribution.ByModel) != 0 ||
		len(partial.Attribution.BySource) != 1 || partial.Attribution.BySource[0].Before.CacheHit != nil ||
		partial.Attribution.BySource[0].DeltaMicro != partial.CostMicro-partial.Prev.CostMicro {
		t.Fatalf("unverified detail leaked: %+v", partial.Attribution)
	}

	replay.Response(afternoon)
	view := e.PeriodWithAttribution(now, PeriodDay, e.BuildCostDayBaseline(now, replay))
	if view.Attribution.ToolOnly || len(view.Attribution.ByProject) != 1 || len(view.Attribution.ByModel) != 1 {
		t.Fatalf("wrong same-hour comparison: %+v", view.Attribution)
	}
	row := view.Attribution.ByProject[0]
	if row.Name != "morning" || row.Before.Requests != 1 || row.Before.Tokens != 1120 ||
		row.Before.CacheHit == nil || *row.Before.CacheHit != 20 ||
		row.DeltaMicro != view.CostMicro-view.Prev.CostMicro {
		t.Fatalf("wrong same-hour attribution: %+v", row)
	}

	late := at(14, 17)
	full := e.PeriodWithAttribution(late, PeriodDay, e.BuildCostDayBaseline(late, nil))
	if full.Attribution.ToolOnly || full.Prev.Requests != 2 || len(full.Attribution.ByProject) != 2 {
		t.Fatalf("a fully covered comparison does not need replay: %+v", full.Attribution)
	}
}
