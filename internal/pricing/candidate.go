package pricing

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"time"
)

// CheckBundledUpdate validates a candidate using the same rules as desktop
// price sync. A higher version alone does not justify a new release.
func CheckBundledUpdate(data []byte, now time.Time) (version int, changed bool, err error) {
	table, err := Verify(data, now)
	if err != nil {
		return 0, false, err
	}
	var units struct {
		Currency string `json:"currency"`
		Unit     string `json:"unit"`
	}
	if err := json.Unmarshal(data, &units); err != nil {
		return 0, false, err
	}
	if units.Currency != "USD" || units.Unit != "perMillionTokens" {
		return 0, false, fmt.Errorf("unsupported pricing units %q/%q", units.Currency, units.Unit)
	}
	if table.Version < Bundled.Version {
		return 0, false, fmt.Errorf("upstream price table v%d is older than bundled v%d", table.Version, Bundled.Version)
	}

	// Compare effective model IDs, aliases and prices, alongside the
	// rules for resolving variant model names. Ignore display names and
	// source metadata that have no effect on resolution or billing.
	modelsEqual := maps.EqualFunc(Bundled.byKey, table.byKey, func(a, b *Model) bool {
		before, after := *a, *b
		before.Name, after.Name = "", ""
		return reflect.DeepEqual(before, after)
	})
	before, after := *Bundled, *table
	before.byKey, after.byKey = nil, nil
	before.Version, after.Version = 0, 0
	before.Updated, after.Updated = "", ""

	changed = !modelsEqual || !reflect.DeepEqual(before, after)
	if changed && table.Version == Bundled.Version {
		return 0, false, fmt.Errorf("price table contents changed without increasing version v%d", table.Version)
	}
	return table.Version, changed, nil
}
