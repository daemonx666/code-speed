package icloudsync

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
)

func testClient(local, cloud string) *Client {
	c := New(local)
	c.driveDir = func() (string, error) { return cloud, nil }
	return c
}

func usageOn(date string, requests int64) engine.DeviceDay {
	return engine.DeviceDay{Date: date, DeviceTotals: engine.DeviceTotals{
		Requests: requests, Input: requests * 200, CachedInput: requests * 80, Output: requests * 10, CostMicro: requests * 100,
	}}
}

func TestDeviceSnapshotsReplaceAndCacheByID(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	root := t.TempDir()
	a, b := testClient(t.TempDir(), root), testClient(t.TempDir(), root)
	daysA := []engine.DeviceDay{usageOn("2026-12-09", 3), usageOn("2026-12-10", 2)}
	daysB := []engine.DeviceDay{usageOn("2026-12-10", 5)}
	a.Sync(t.Context(), daysA, now)
	b.Sync(t.Context(), daysB, now)
	if b.id == a.id || !validID(a.id) || !validID(b.id) {
		t.Fatal("expected distinct, durable device identities")
	}
	pathA := filepath.Join(root, cloudFolder, a.id+".json")
	before, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(before, &wire); err != nil || len(wire) != 4 ||
		wire["version"] == nil || wire["deviceID"] == nil || wire["updatedMs"] == nil || wire["days"] == nil {
		t.Fatalf("unexpected snapshot fields: %s (%v)", before, err)
	}
	var records []map[string]json.RawMessage
	if err := json.Unmarshal(wire["days"], &records); err != nil || len(records) != 2 || len(records[0]) != 7 {
		t.Fatalf("unexpected usage fields: %s (%v)", wire["days"], err)
	}

	for step := 1; step <= 2; step++ {
		a.Sync(t.Context(), daysA, now.Add(time.Duration(step)*time.Second))
		if v := a.View("2026-12-10", "2026-12-10"); len(v.Devices) != 2 || v.Totals.Requests != 7 ||
			!v.Devices[0].Local || v.Totals.CostMicro != 700 || v.Problem != "" {
			t.Fatalf("pass %d: wrong devices or range totals: %+v", step, v)
		}
	}
	if after, err := os.ReadFile(pathA); err != nil || !slices.Equal(before, after) {
		t.Fatalf("unchanged totals rewrote the snapshot: %v", err)
	}

	daysB[0] = usageOn("2026-12-10", 8)
	b.Sync(t.Context(), daysB, now.Add(3*time.Second))
	a.Sync(t.Context(), daysA, now.Add(4*time.Second))
	if v := a.View("", ""); v.Totals.Requests != 13 {
		t.Fatalf("new version failed to replace previous peer snapshot: %+v", v)
	}

	pathB := filepath.Join(root, cloudFolder, b.id+".json")
	if err := os.WriteFile(pathB, []byte("{pending"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Sync(t.Context(), daysA, now.Add(5*time.Second))
	if v := a.View("", ""); v.Totals.Requests != 13 || v.Problem != "partial" {
		t.Fatalf("invalid peer should retain counts and show a problem: %+v", v)
	}
	if err := os.Rename(pathB, pathB+".unavailable"); err != nil {
		t.Fatal(err)
	}
	restarted := testClient(a.stateDir, root)
	restarted.Sync(t.Context(), daysA, now.Add(6*time.Second))
	if v := restarted.View("", ""); restarted.id != a.id || v.Totals.Requests != 13 {
		t.Fatalf("restart lost identity or last good peer: %+v", v)
	}
}

func TestUnavailableDriveIsNotCreated(t *testing.T) {
	root := filepath.Join(t.TempDir(), "iCloud not enabled")
	cli := testClient(t.TempDir(), root)
	now := time.Now()
	cli.Sync(t.Context(), []engine.DeviceDay{}, now)
	if v := cli.View("", ""); v.Problem != "drive" || v.LastOKMs != 0 {
		t.Fatalf("missing iCloud Drive should be reported: %+v", v)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sync created the missing Drive root: %v", err)
	}
}
