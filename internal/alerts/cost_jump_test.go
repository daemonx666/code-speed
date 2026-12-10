package alerts

import (
	"path/filepath"
	"testing"

	"github.com/daemonx666/code-speed/internal/settings"
)

func TestCostJumpNeedsBothThresholdsAndFiresOncePerDay(t *testing.T) {
	st := settings.Default()
	st.Alerts.CostJump = true
	path := filepath.Join(t.TempDir(), "alerts.json")
	c := New(path)
	s := snap(0, nil)
	for _, example := range []struct{ yesterday, today int64 }{
		{0, 20_000_000},
		{20_000_000, 26_000_000},
		{3_000_000, 6_000_000},
	} {
		s.YesterdayCostMicro, s.Today.CostMicro = example.yesterday, example.today
		if got := c.Check(s, st, "en"); len(got) != 0 {
			t.Fatalf("ineligible cost %v triggered %v", example, got)
		}
	}
	s.YesterdayCostMicro, s.Today.CostMicro = 10_000_000, 15_000_000
	if got := c.Check(s, st, "en"); keys(got) != "cost-jump" || got[0].Key != "cost-jump:2026-11-14" {
		t.Fatalf("eligible cost triggered %v", got)
	}
	if got := New(path).Check(s, st, "en"); len(got) != 0 {
		t.Fatalf("repeated alert after restart: %v", got)
	}
}
