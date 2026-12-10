package engine

import (
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestDeviceUsageDoesNotPublishRestoredUsage(t *testing.T) {
	now := time.UnixMilli(at(14, 12))
	e := New(pricing.Bundled, time.UTC)
	e.Response(withProject(resp("remote", "/transcript", 0, at(13, 10), 980), usage.ClaudeCode, "remote-project"))
	e.Response(withProject(resp("local", "/local-transcript", 0, at(13, 11), 120), usage.Codex, "local-project"))
	e.Response(resp("today", "/today", 0, at(14, 9), 240))
	e.restored = map[usage.Source]map[string]bool{usage.ClaudeCode: {"2026-11-13": true}}

	if view := e.Period(now.UnixMilli(), PeriodAll); view.Requests != 3 {
		t.Fatalf("restored usage no longer in local history: %+v", view.Agg)
	}
	days := e.DeviceUsage(now)
	if len(days) != 2 || days[0].Requests != 1 || days[0].Output != 120 ||
		days[1].Requests != 1 || days[1].Output != 240 {
		t.Fatalf("unexpected device totals: %+v", days)
	}
}
