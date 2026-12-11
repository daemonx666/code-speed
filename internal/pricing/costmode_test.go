package pricing

import (
	"testing"

	"github.com/daemonx666/code-speed/internal/usage"
)

func TestCostModes(t *testing.T) {
	logged := usage.Response{Source: "pi", Model: "claude-sonnet-4-5", EndMs: 1,
		Tokens: usage.Tokens{Input: 1000, Output: 1000}, RecordedMicro: 120_000}
	plain := logged
	plain.RecordedMicro = 0
	calc := Bundled.ResponseCost(logged)
	if !calc.Known || calc.Micro == 120_000 {
		t.Fatalf("calculate should price the tokens: %+v", calc)
	}
	for _, tc := range []struct {
		mode          string
		logged, plain int64
	}{
		{CostCalculate, calc.Micro, calc.Micro},
		{CostAuto, 120_000, calc.Micro},
		{CostRecorded, 120_000, 0},
	} {
		tab, err := Bundled.With(&Custom{CostMode: tc.mode})
		if err != nil {
			t.Fatal(err)
		}
		if c := tab.ResponseCost(logged); !c.Known || c.Micro != tc.logged {
			t.Errorf("%s logged: %+v, want %d", tc.mode, c, tc.logged)
		}
		if c := tab.ResponseCost(plain); !c.Known || c.Micro != tc.plain {
			t.Errorf("%s plain: %+v, want %d", tc.mode, c, tc.plain)
		}
		if c := tab.CalculatedCost(logged); c.Micro != calc.Micro {
			t.Errorf("%s calculated: %+v", tc.mode, c)
		}
	}
	if _, err := Bundled.With(&Custom{CostMode: "bogus"}); err == nil {
		t.Error("an unknown mode should be refused")
	}
}
