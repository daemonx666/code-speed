package engine

import (
	"cmp"
	"slices"
	"time"
)

// DeviceTotals is the allowlist of numbers a device may share in a summary.
type DeviceTotals struct {
	Requests    int64 `json:"requests"`
	Input       int64 `json:"input"`
	CachedInput int64 `json:"cachedInput"`
	Output      int64 `json:"output"`
	CostMicro   int64 `json:"costMicro"`
	Unpriced    int64 `json:"unpriced"`
}

func (a *DeviceTotals) Add(b DeviceTotals) {
	a.Requests += b.Requests
	a.Input += b.Input
	a.CachedInput += b.CachedInput
	a.Output += b.Output
	a.CostMicro += b.CostMicro
	a.Unpriced += b.Unpriced
}

type DeviceDay struct {
	Date string `json:"date"`
	DeviceTotals
}

// DeviceUsage totals only usage originally collected on this device.
// Histories restored from another backup stay in local stats but won't be
// published again under this device's ID.
func (e *Engine) DeviceUsage(now time.Time) []DeviceDay {
	e.mu.Lock()
	defer e.mu.Unlock()
	today := now.In(e.loc).Format(time.DateOnly)
	out := []DeviceDay{}
	for date, d := range e.days {
		if date > today {
			continue
		}
		var totals DeviceTotals
		for src, a := range d.bySource {
			if a.Requests <= 0 || e.restored[src][date] {
				continue
			}
			local := *a
			if imported := d.imported[src]; imported != nil {
				local.sub(imported)
			}
			totals.Add(DeviceTotals{local.Requests, local.Input, local.CachedInput, local.Output, local.CostMicro, local.Unpriced})
		}
		if totals.Requests > 0 {
			out = append(out, DeviceDay{date, totals})
		}
	}
	slices.SortFunc(out, func(a, b DeviceDay) int { return cmp.Compare(a.Date, b.Date) })
	return out
}
