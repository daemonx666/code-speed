package engine

import (
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestCostSessionResponsesRespectSelectedDimensionAndHour(t *testing.T) {
	e := New(pricing.Bundled, time.UTC)
	r := withProject(resp("matching", "/session", 0, at(13, 11), 200), usage.Codex, "project")
	e.Response(r)
	r.Key, r.EndMs = "late", at(13, 17)
	e.Response(r)
	r.Key, r.EndMs, r.Model = "other-model", at(13, 11), "gpt-6.2-astra"
	e.Response(r)
	r.Key, r.Source = "other-tool", usage.ClaudeCode
	e.Response(r)

	got := e.CostSessionResponses(CostSessionFilter{
		Source: usage.Codex, Dimension: "model", Name: "gpt-6.1-terra",
		From: time.UnixMilli(at(13, 0)), Until: time.UnixMilli(at(14, 0)), ThroughHour: new(12),
	})
	if len(got) != 1 || got["matching"].Agent != "/session" {
		t.Fatalf("wrong matching requests: %+v", got)
	}
}
