package pricing

import (
	"testing"

	"github.com/daemonx666/code-speed/internal/usage"
)

func TestCostPartsAddUp(t *testing.T) {
	tk := usage.Tokens{Input: 120_000, CachedInput: 100_000, CacheWrite: 15_000, CacheWrite1h: 15_000, Output: 3_000}
	for _, model := range []string{"claude-opus-5-6", "gpt-6.3-astra", "claude-haiku-5-5"} {
		for _, fast := range []bool{false, true} {
			c := Bundled.CostOf(model, "", tk, fast, 0)
			if c.Known && c.Parts.Sum() != c.Micro {
				t.Errorf("%s fast %v: %+v makes %d, not %d", model, fast, c.Parts, c.Parts.Sum(), c.Micro)
			}
		}
	}
	// Opus 5.6: $4 in, $0.20 read, $8 written for an hour, $20 out
	c := Bundled.CostOf("claude-opus-5-6", "", tk, false, 0)
	if want := (Parts{Input: 20_000, Read: 20_000, Write: 120_000, Output: 60_000, Full: 540_000}); c.Parts != want {
		t.Fatalf("parts %+v, want %+v", c.Parts, want)
	}
	// base prices alone: the estimate is the real thing
	p, exact, ok := Bundled.EstimateParts(usage.ClaudeCode, "claude-opus-5-6", tk, usage.Tokens{}, c.Micro)
	if !ok || !exact || p != c.Parts {
		t.Fatalf("estimate %+v exact %v", p, exact)
	}
	// twice the cost (a dearer tier): divided alike, and said to be a guess
	p, exact, ok = Bundled.EstimateParts(usage.ClaudeCode, "claude-opus-5-6", tk, usage.Tokens{}, 2*c.Micro)
	if !ok || exact || p.Sum() != 2*c.Micro || p.Write != 240_000 {
		t.Fatalf("scaled %+v exact %v", p, exact)
	}
	if _, _, ok := Bundled.EstimateParts(usage.ClaudeCode, "no-such-model", tk, usage.Tokens{}, 5); ok {
		t.Fatal("split a cost without prices")
	}
}
