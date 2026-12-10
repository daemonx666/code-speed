package engine

import (
	"time"

	"github.com/daemonx666/code-speed/internal/usage"
)

// CostSessionFilter identifies the exact requests behind an attribution row.
// For a partial day, ThroughHour is the last completed or current hour.
type CostSessionFilter struct {
	Source      usage.Source
	Dimension   string
	Name        string
	From, Until time.Time
	ThroughHour *int
}

// CostSessionResponses reads replies still available in this engine. A replay
// engine also holds older replies recovered from configured sources.
func (e *Engine) CostSessionResponses(f CostSessionFilter) map[string]usage.Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]usage.Response{}
	match := func(k string, en *entry) {
		r := en.r
		if r.Source != f.Source || r.Agent == "" || r.EndMs < f.From.UnixMilli() || r.EndMs >= f.Until.UnixMilli() {
			return
		}
		if f.ThroughHour != nil && time.UnixMilli(r.EndMs).In(e.loc).Hour() > *f.ThroughHour {
			return
		}
		switch f.Dimension {
		case "model":
			if r.Model != f.Name && !(r.Model == "" && f.Name == "unknown") {
				return
			}
		case "project":
			if r.Project != f.Name && !(r.Project == "" && f.Name == "—") {
				return
			}
		}
		out[k] = r
	}
	for k, en := range e.known {
		match(k, en)
	}
	for k, en := range e.recent {
		match(k, en)
	}
	for k, en := range e.openUsage {
		match(k, en)
	}
	return out
}
