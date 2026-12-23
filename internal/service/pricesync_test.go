package service

import (
	"testing"
	"time"
)

func TestPriceSyncTimes(t *testing.T) {
	zone := time.FixedZone("CST", 8*3600)
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, zone) }
	for _, c := range []struct {
		name      string
		last, now time.Time
		want      bool
	}{
		{"never tried", time.UnixMilli(0), at(23, 8, 0), true},
		{"before the first time", at(22, 19, 0), at(23, 9, 29), false},
		{"morning", at(22, 19, 0), at(23, 9, 30), true},
		// a failed fetch is an attempt too: nothing until the next time
		{"tried this morning", at(23, 9, 30), at(23, 12, 29), false},
		{"noon", at(23, 9, 30), at(23, 12, 30), true},
		{"evening", at(23, 12, 30), at(23, 19, 0), true},
		{"tried this evening", at(23, 19, 0), at(23, 23, 59), false},
		{"past midnight", at(23, 19, 0), at(24, 0, 5), false},
		{"asleep at the time", at(23, 9, 30), at(23, 14, 10), true},
		{"closed for days", at(20, 19, 0), at(23, 8, 0), true},
		{"checked by hand just before", at(23, 9, 20), at(23, 9, 30), true},
		{"the clock was ahead", at(30, 9, 30), at(23, 10, 0), true},
	} {
		if got := priceSyncDue(c.last, c.now); got != c.want {
			t.Errorf("%s: due %v, want %v", c.name, got, c.want)
		}
	}
}
