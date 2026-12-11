package engine

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func hm(h, m int) int64 { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC).UnixMilli() }

func timed(key string, src usage.Source, start, end int64, fast bool) usage.Response {
	return usage.Response{Key: key, Source: src, Model: "gpt-6.2", StartMs: start, EndMs: end, Final: true, Fast: fast,
		Tokens: usage.Tokens{Input: 1000, Output: 600}}
}

func TestConcurrencyCountsBusyAndParallelMinutes(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	// two 10-minute requests overlapping by 5 minutes (MaxInterval allows them)
	e.Response(timed("a", "codex", hm(10, 0), hm(10, 10), false))
	e.Response(timed("b", "claude", hm(10, 5), hm(10, 15), false))
	untimed := timed("c", "codex", 0, hm(11, 0), false)
	e.Response(untimed)
	v := e.Period(hm(12, 0), PeriodDay)
	c := v.Concurrency
	if c.BusyMin != 15 || c.ParallelMin != 5 || c.Max != 2 || c.Untimed != 1 {
		t.Fatalf("concurrency %+v", c)
	}
	if h := c.Series[10]; h.BusyMin != 15 || h.Max != 2 || h.Avg < 1.33 || h.Avg > 1.34 {
		t.Errorf("10:00 hour %+v", h)
	}
	// one agent alone has nothing in parallel
	if cx := v.ConcurrencyBy["codex"]; cx.BusyMin != 10 || cx.ParallelMin != 0 || cx.Untimed != 1 {
		t.Errorf("codex alone %+v", cx)
	}
	// replacing a response takes its minutes back out
	e.Response(timed("b", "claude", hm(10, 20), hm(10, 25), false))
	if c := e.Period(hm(12, 0), PeriodDay).Concurrency; c.BusyMin != 15 || c.ParallelMin != 0 {
		t.Errorf("after replace %+v", c)
	}
}

func TestModesSplitUsageAndSpeedRows(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	for i := range 40 {
		fast := i < 10
		start := hm(9, 0) + int64(i)*60_000
		e.Response(timed(string(rune('A'+i)), "codex", start, start+10_000, fast))
	}
	v := e.Period(hm(12, 0), PeriodDay)
	modes := map[string]int64{}
	for _, r := range v.ByMode {
		modes[r.Name] = r.Requests
	}
	if modes[ModeFast] != 10 || modes[ModeStandard] != 30 {
		t.Fatalf("by mode %+v", v.ByMode)
	}
	var rows []string
	for _, r := range v.Speeds {
		if r.Model == "gpt-6.2" {
			rows = append(rows, map[bool]string{true: "fast", false: "standard"}[r.Fast])
			if want := map[bool]int64{true: 10, false: 30}[r.Fast]; r.Requests != want {
				t.Errorf("%v row requests %d, want %d", r.Fast, r.Requests, want)
			}
		}
	}
	if len(rows) != 2 {
		t.Errorf("speed rows %v", rows)
	}
	if v.ModeSince != "2026-12-01" {
		t.Errorf("mode since %q", v.ModeSince)
	}
}

func TestDayJSONStaysReadableByTheOlderFormat(t *testing.T) {
	d := newDay("2026-12-01")
	loc := time.UTC
	for i, fast := range []bool{false, true} {
		r := timed(string(rune('a'+i)), "codex", hm(10, 0), hm(10, 3), fast)
		r.FirstMs = r.StartMs + 500
		d.apply(&entry{r: r}, 1, loc)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	// the form before modes: only these fields
	var old struct {
		Date  string      `json:"date"`
		Total Agg         `json:"total"`
		Dists []keyedDist `json:"dists"`
	}
	if err := json.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	if old.Total.Requests != 2 || len(old.Dists) != 1 {
		t.Fatalf("older reader sees %d requests, %d spreads", old.Total.Requests, len(old.Dists))
	}
	var back day
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !back.modeTracked || len(back.dists) != 2 || back.fast[modelKey{"codex", "gpt-6.2"}].Requests != 1 {
		t.Fatalf("round trip: tracked %v dists %d fast %+v", back.modeTracked, len(back.dists), back.fast)
	}
	if m := back.busy["codex"]; m == nil || m[600] != 2 || m[602] != 2 || m[603] != 0 {
		t.Fatalf("busy minutes lost: %v", m != nil)
	}
	// a day from an older file has no split
	var legacy day
	if err := json.Unmarshal([]byte(`{"date":"2026-11-01","total":{"requests":3}}`), &legacy); err != nil || legacy.modeTracked {
		t.Fatalf("legacy day tracked=%v err=%v", legacy.modeTracked, err)
	}
}

func TestBaselineAndSlowLastHour(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	n := 0
	reply := func(end int64, tps float64) {
		n++
		r := timed("k"+string(rune(n)), "codex", end-int64(600/tps*1000), end, false)
		r.FirstMs = r.StartMs + 1000
		e.Response(r)
	}
	// 40 replies at 100 tok/s over the 14 days before 2026-12-01
	for i := range 40 {
		reply(time.Date(2026, 11, 17+i%14, 12, i, 0, 0, time.UTC).UnixMilli(), 100)
	}
	now := hm(15, 0)
	for i := range 8 {
		reply(now-int64(i+1)*60_000, 65)
	}
	if s := e.SlowModels(now); len(s) != 0 {
		t.Fatalf("8 replies are too few to judge: %+v", s)
	}
	for i := range 4 {
		reply(now-int64(i+20)*60_000, 65)
	}
	s := e.SlowModels(now)
	if len(s) != 1 || s[0].N != 12 || s[0].SlowerP < 0.3 || s[0].SlowerP > 0.4 {
		t.Fatalf("slow models %+v", s)
	}
	v := e.Period(now, PeriodDay)
	var row *SpeedRow
	for i := range v.Speeds {
		if v.Speeds[i].Model == "gpt-6.2" {
			row = &v.Speeds[i]
		}
	}
	if row == nil || row.Base == nil || row.Base.N != 40 || row.Base.P50 < 95 || row.Base.P50 > 105 || !row.SlowNow {
		t.Fatalf("speed row %+v base %+v", row, row.Base)
	}
	// replies older than the hour no longer count
	if s := e.SlowModels(now + 2*3600_000); len(s) != 0 {
		t.Errorf("stale replies judged: %+v", s)
	}
}

func TestSpeedTitles(t *testing.T) {
	for tps, want := range map[float64]string{0: "起步", 9.9: "起步", 10: "散步", 49: "慢跑", 130: "飞驰", 799: "光速", 800: "超光速", 5000: "超光速"} {
		if got := Title(tps, "zh-CN"); got != want {
			t.Errorf("Title(%v) = %s, want %s", tps, got, want)
		}
	}
	if Title(130, "en") != "Glide" || Tier(85) != 4 {
		t.Errorf("en %s, tier %d", Title(130, "en"), Tier(85))
	}
}
