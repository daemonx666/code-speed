package alerts

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

const now = int64(1_794_600_000_000)

func snap(used float64, pace *usage.Pace) engine.Snapshot {
	var s engine.Snapshot
	s.NowMs = now
	s.Today.Date = "2026-11-14"
	s.Quotas = []usage.Quota{{Source: usage.Codex, Windows: []usage.QuotaWindow{
		{Kind: "sevenDay", UsedPercent: used, WindowMinutes: 10080, ResetsAtMs: now + 3*86_400_000, Pace: pace}}}}
	return s
}

func keys(as []Alert) string {
	var k []string
	for _, a := range as {
		k = append(k, a.Kind)
	}
	return strings.Join(k, ",")
}

func TestQuotaThresholdsFireOncePerWindowAndSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	st := settings.Default()
	c := New(path)
	if got := c.Check(snap(70, nil), st, "en"); len(got) != 0 {
		t.Fatalf("70%%: %v", keys(got))
	}
	got := c.Check(snap(81, nil), st, "en")
	if len(got) != 1 || got[0].Title != "Codex weekly quota at 81%" || !strings.HasPrefix(got[0].Body, "Resets in 3d") {
		t.Fatalf("81%%: %+v", got)
	}
	if again := c.Check(snap(85, nil), st, "en"); len(again) != 0 {
		t.Fatal("80% fired twice in one window")
	}
	// a restart remembers; 95 % still fires
	c = New(path)
	if got := c.Check(snap(96, nil), st, "zh-CN"); len(got) != 1 || got[0].Title != "Codex 每周 额度已用 96%" {
		t.Fatalf("96%% after restart: %+v", got)
	}
	// jumping straight past both thresholds in a new window notifies once
	s := snap(97, nil)
	s.Quotas[0].Windows[0].ResetsAtMs += 7 * 86_400_000
	if got := c.Check(s, st, "en"); len(got) != 1 || !strings.Contains(got[0].Title, "97%") {
		t.Fatalf("new window: %+v", got)
	}
	if len(c.Recent()) != 3 {
		t.Fatalf("recent %d", len(c.Recent()))
	}
}

func TestPaceAndBudget(t *testing.T) {
	st := settings.Default()
	st.Budget = settings.Budget{Daily: 10, Monthly: 100}
	st.Currency = settings.Currency{Code: "CNY", Rate: 7.2}
	c := New("")
	s := snap(40, &usage.Pace{RunsOutInMs: 36 * 3_600_000})
	s.Today.CostMicro = 8_500_000 // 85 % of the day
	s.MonthCostMicro = 120_000_000
	got := c.Check(s, st, "en")
	if keys(got) != "pace,budget,budget" {
		t.Fatalf("alerts %v", keys(got))
	}
	if got[1].Title != "Today's spend reached 80% of the budget" || got[1].Body != "¥61.20 spent of ¥72.00 (API price)" {
		t.Fatalf("day budget %+v", got[1])
	}
	if !strings.Contains(got[2].Title, "100%") {
		t.Fatalf("month budget %+v", got[2])
	}
	// over 100 % later today: once more; the 80 % one is not repeated
	s.Today.CostMicro = 11_000_000
	if got := c.Check(s, st, "en"); keys(got) != "budget" || !strings.Contains(got[0].Title, "100%") {
		t.Fatalf("day over: %+v", got)
	}
	// turned off: nothing
	st.Alerts = settings.Alerts{}
	if got := New("").Check(s, st, "en"); len(got) != 0 {
		t.Fatalf("off: %v", keys(got))
	}
}

func TestPeakRecord(t *testing.T) {
	st := settings.Default()
	st.Alerts.Peak = true
	c := New("")
	s := snap(10, nil)
	for i, live := range []float64{30, 32, 40, 60} {
		s.NowMs = now + int64(i)*60_000
		s.Live = live
		got := c.Check(s, st, "en")
		// the day's first reading never notifies; 32 isn't 10 % over 30;
		// 40 is; 60 comes within 30 minutes of it
		want := map[int]int{0: 0, 1: 0, 2: 1, 3: 0}[i]
		if len(got) != want {
			t.Fatalf("reading %d (%v): %v", i, live, keys(got))
		}
	}
}

func TestExpiringFiresOncePerLongWindow(t *testing.T) {
	st := settings.Default()
	s := snap(50, nil)
	s.Quotas[0].ObservedMs = now - 60_000
	s.Quotas[0].Windows[0].ResetsAtMs = now + 20*3_600_000
	c := New("")
	if got := c.Check(s, st, "en"); keys(got) != "" {
		t.Fatalf("off by default: %v", keys(got))
	}
	st.Alerts.Expiring = true
	got := c.Check(s, st, "en")
	if keys(got) != "expiring" || got[0].Title != "Codex weekly quota: 50% still unused" ||
		!strings.HasPrefix(got[0].Body, "Resets in 20h 0m") {
		t.Fatalf("expiring: %+v", got)
	}
	if again := c.Check(s, st, "en"); len(again) != 0 {
		t.Fatal("fired twice in one window")
	}
	// too little left, too far from the reset, a short window, stale data
	for name, edit := range map[string]func(*engine.Snapshot){
		"little left": func(s *engine.Snapshot) { s.Quotas[0].Windows[0].UsedPercent = 70 },
		"far":         func(s *engine.Snapshot) { s.Quotas[0].Windows[0].ResetsAtMs = now + 30*3_600_000 },
		"five hours": func(s *engine.Snapshot) {
			s.Quotas[0].Windows[0].Kind, s.Quotas[0].Windows[0].WindowMinutes = "fiveHour", 300
		},
		"stale": func(s *engine.Snapshot) { s.Quotas[0].ObservedMs = now - 7*3_600_000 },
	} {
		x := snap(50, nil)
		x.Quotas[0].ObservedMs = now - 60_000
		x.Quotas[0].Windows[0].ResetsAtMs = now + 20*3_600_000
		edit(&x)
		if got := New("").Check(x, st, "en"); len(got) != 0 {
			t.Errorf("%s: %v", name, keys(got))
		}
	}
}

func TestSlowFiresAtMostEveryThreeHours(t *testing.T) {
	st := settings.Default()
	s := snap(10, nil)
	s.Slow = []engine.SlowModel{{Source: usage.Codex, Model: "gpt-6.2", N: 12, Speed: 65, SlowerP: 0.35,
		Base: engine.SpeedBase{N: 40, P50: 100}}}
	c := New("")
	if got := c.Check(s, st, "en"); keys(got) != "" {
		t.Fatalf("off by default: %v", keys(got))
	}
	st.Alerts.Slow = true
	got := c.Check(s, st, "zh-CN")
	if keys(got) != "slow" || got[0].Title != "Codex · gpt-6.2 最近 1 小时比平时慢 35%" {
		t.Fatalf("slow: %+v", got)
	}
	s.NowMs += 30 * 60_000
	if again := c.Check(s, st, "en"); len(again) != 0 {
		t.Fatalf("again within 3 hours: %+v", again)
	}
	s.NowMs += 3 * 3_600_000
	if again := c.Check(s, st, "en"); keys(again) != "slow" {
		t.Fatalf("after 3 hours: %+v", again)
	}
}

func TestPrivacyKeepsMoneyOutOfNotifications(t *testing.T) {
	st := settings.Default()
	st.Budget = settings.Budget{Daily: 10}
	st.Privacy = true
	s := snap(10, nil)
	s.Today.CostMicro = 8_500_000
	got := New("").Check(s, st, "en")
	if keys(got) != "budget" || got[0].Body != "" || strings.Contains(got[0].Title, "$") {
		t.Fatalf("budget in privacy mode: %+v", got)
	}
}

func TestTrayHiddenIsToldOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC).UnixMilli()
	if a := New(path).TrayHidden(now, "zh-CN"); len(a) != 1 || a[0].Key != TrayHiddenKey || a[0].Body == "" {
		t.Fatalf("first: %+v", a)
	}
	// not again after a restart, nor the next day
	if a := New(path).TrayHidden(now+24*3600_000, "en"); len(a) != 0 {
		t.Fatalf("again: %+v", a)
	}
}
