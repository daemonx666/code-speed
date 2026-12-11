package pricing

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Multiplier is what an agent or provider really charges against the list
// price: one factor, or factors for spans of time. In custom-prices.json
// it is a number, or a list of {"value", "from", "to"} where from and to
// are dates ("2026-12-01", local midnight) or times with an offset; a
// missing bound is open, and an entry with neither applies outside every
// dated one.
//
//	"claude-code": 0.3
//	"claude-code": [{"value": 0.5, "from": "2026-12-01"}, {"value": 1}]
type Multiplier []MultiplierSpan

// MultiplierSpan is one factor and when it applies.
type MultiplierSpan struct {
	Value float64 `json:"value"`
	From  string  `json:"from,omitempty"`
	To    string  `json:"to,omitempty"` // exclusive

	from, to int64 // Unix ms; 0: open
}

func (m *Multiplier) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] != '[' {
		var v float64
		if err := json.Unmarshal(b, &v); err != nil {
			return errors.New("a multiplier is a number or a list of spans")
		}
		*m = Multiplier{{Value: v}}
		return nil
	}
	var spans []MultiplierSpan
	if err := json.Unmarshal(b, &spans); err != nil {
		return err
	}
	*m = spans
	return nil
}

// MarshalJSON writes one undated factor as a plain number, as before.
func (m Multiplier) MarshalJSON() ([]byte, error) {
	if len(m) == 1 && m[0].From == "" && m[0].To == "" {
		return json.Marshal(m[0].Value)
	}
	return json.Marshal([]MultiplierSpan(m))
}

func parseMultBound(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.UnixMilli(), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), nil
		}
	}
	return 0, fmt.Errorf("bad date %q", s)
}

// check validates the spans and resolves their bounds: factors 0…100,
// from before to, at most one undated span, dated spans not overlapping.
func (m Multiplier) check() (Multiplier, error) {
	if len(m) == 0 {
		return nil, errors.New("no value")
	}
	out := make(Multiplier, len(m))
	undated := 0
	for i, s := range m {
		if !(s.Value >= 0 && s.Value <= 100) {
			return nil, errors.New("must be 0…100")
		}
		var err error
		if s.from, err = parseMultBound(s.From); err != nil {
			return nil, err
		}
		if s.to, err = parseMultBound(s.To); err != nil {
			return nil, err
		}
		if s.from != 0 && s.to != 0 && s.from >= s.to {
			return nil, fmt.Errorf("%s is not before %s", s.From, s.To)
		}
		if s.From == "" && s.To == "" {
			if undated++; undated > 1 {
				return nil, errors.New("more than one entry without dates")
			}
		}
		out[i] = s
	}
	dated := slices.DeleteFunc(slices.Clone(out), func(s MultiplierSpan) bool { return s.from == 0 && s.to == 0 })
	for i, a := range dated {
		for _, b := range dated[i+1:] {
			if spansOverlap(a, b) {
				return nil, fmt.Errorf("%s overlaps %s", spanName(a), spanName(b))
			}
		}
	}
	return out, nil
}

func spansOverlap(a, b MultiplierSpan) bool {
	end := func(s MultiplierSpan) int64 {
		if s.to == 0 {
			return 1<<63 - 1
		}
		return s.to
	}
	return a.from < end(b) && b.from < end(a)
}

func spanName(s MultiplierSpan) string {
	from, to := s.From, s.To
	if from == "" {
		from = "…"
	}
	if to == "" {
		to = "…"
	}
	return from + "–" + to
}

// at is the factor for a reply that ended at atMs: the dated span that
// holds it, else the undated one.
func (m Multiplier) at(atMs int64) (float64, bool) {
	fallback, has := 0.0, false
	for _, s := range m {
		if s.from == 0 && s.to == 0 {
			fallback, has = s.Value, true
			continue
		}
		if atMs >= s.from && (s.to == 0 || atMs < s.to) {
			return s.Value, true
		}
	}
	return fallback, has
}
