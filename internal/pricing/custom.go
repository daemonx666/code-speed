package pricing

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"strings"

	"github.com/daemonx666/code-speed/internal/usage"
)

// Custom is the user's own prices (custom-prices.json in code-speed's
// folder): models the bundled table lacks or prices differently (an API
// relay, a private deployment), and multipliers for what an agent or a
// provider really charges against the list price.
//
//	{
//	  "models": [{"id": "my-model", "aliases": ["my-model-latest"],
//	              "prices": {"input": 1, "cachedInput": 0.1, "output": 4}}],
//	  "multipliers": {"sources": {"claude-code": 0.3}, "providers": {"custom": 0.5}}
//	}
//
// Model entries have the bundled table's form (USD per million tokens,
// with optional tiers, fast and periods) and win over it. A multiplier
// scales a response's cost: its source's, else its provider's.
type Custom struct {
	// CostMode is which cost a response counts: CostCalculate (the
	// default, "" too), CostAuto or CostRecorded
	CostMode    string     `json:"costMode,omitempty"`
	Models      []rawModel `json:"models"`
	Bindings    []Binding  `json:"bindings,omitempty"`
	Multipliers struct {
		Sources   map[usage.Source]Multiplier `json:"sources"`
		Providers map[string]Multiplier       `json:"providers"`
	} `json:"multipliers"`
}

// LoadCustom reads a custom prices file; a missing file is none.
func LoadCustom(path string) (*Custom, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Custom
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	for _, m := range c.Models {
		if strings.TrimSpace(m.ID) == "" {
			return nil, fmt.Errorf("%s: a model without id", path)
		}
	}
	for k, v := range c.Multipliers.Sources {
		if _, err := v.check(); err != nil {
			return nil, fmt.Errorf("%s: multiplier for %s: %v", path, k, err)
		}
	}
	for k, v := range c.Multipliers.Providers {
		if _, err := v.check(); err != nil {
			return nil, fmt.Errorf("%s: multiplier for %s: %v", path, k, err)
		}
	}
	return &c, nil
}

// Models is how many models the file prices.
// MultiplierCount is how many agents and providers have a multiplier.
func (c *Custom) MultiplierCount() int {
	if c == nil {
		return 0
	}
	return len(c.Multipliers.Sources) + len(c.Multipliers.Providers)
}

// Mode is the cost mode the file sets, "" for the default.
func (c *Custom) Mode() string {
	if c == nil {
		return ""
	}
	return c.CostMode
}

func (c *Custom) Count() int {
	if c == nil {
		return 0
	}
	return len(c.Models) + len(c.Bindings)
}

// With returns a copy of t with c's models and multipliers on top.
func (t *Table) With(c *Custom) (*Table, error) {
	if c == nil {
		return t, nil
	}
	n := *t
	n.byKey = maps.Clone(t.byKey)
	for _, rm := range c.Models {
		m, err := buildModel(rm)
		if err != nil {
			return nil, err
		}
		m.Custom = true
		id := strings.ToLower(strings.TrimSpace(rm.ID))
		m.ID = id
		n.byKey[id] = m
		for _, a := range rm.Aliases {
			n.byKey[strings.ToLower(strings.TrimSpace(a))] = m
		}
	}
	n.bindings = make(map[modelBindingKey]string, len(c.Bindings))
	for _, binding := range c.Bindings {
		key, target, err := binding.normalize()
		if err != nil {
			return nil, err
		}
		if _, exists := n.bindings[key]; exists {
			return nil, fmt.Errorf("duplicate model binding for %s", binding.Model)
		}
		n.bindings[key] = target
	}
	switch c.CostMode {
	case "", CostCalculate, CostAuto, CostRecorded:
		n.costMode = c.CostMode
	default:
		return nil, fmt.Errorf("costMode %q: one of calculate, auto, recorded", c.CostMode)
	}
	n.sourceMult = map[usage.Source]Multiplier{}
	for k, v := range c.Multipliers.Sources {
		m, err := v.check()
		if err != nil {
			return nil, fmt.Errorf("multiplier for %s: %v", k, err)
		}
		n.sourceMult[k] = m
	}
	n.providerMult = map[string]Multiplier{}
	for k, v := range c.Multipliers.Providers {
		m, err := v.check()
		if err != nil {
			return nil, fmt.Errorf("multiplier for %s: %v", k, err)
		}
		n.providerMult[strings.ToLower(k)] = m
	}
	return &n, nil
}

// multiplier is what a response's cost is scaled by: its agent's factor
// for when it ended, else its provider's.
func (t *Table) multiplier(r usage.Response) (float64, bool) {
	if v, ok := t.sourceMult[r.Source].at(r.EndMs); ok {
		return v, true
	}
	if v, ok := t.providerMult[strings.ToLower(r.Provider)].at(r.EndMs); ok {
		return v, true
	}
	return 1, false
}
