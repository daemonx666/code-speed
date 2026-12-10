package pricing

import (
	"errors"
	"slices"
	"strings"

	"github.com/daemonx666/code-speed/internal/usage"
)

// Binding lets one tool use a known model's rates for an unrecognized ID.
type Binding struct {
	Source usage.Source `json:"source"`
	Model  string       `json:"model"`
	Target string       `json:"target"`
}

type modelBindingKey struct {
	source usage.Source
	model  string
}

func (b Binding) normalize() (modelBindingKey, string, error) {
	model := strings.ToLower(strings.TrimSpace(b.Model))
	target := strings.ToLower(strings.TrimSpace(b.Target))
	if b.Source == "" || model == "" || model == "unknown" || model == target ||
		target == "" || len(model) > 512 || len(target) > 512 {
		return modelBindingKey{}, "", errors.New("invalid model binding")
	}
	return modelBindingKey{b.Source, model}, target, nil
}

func (t *Table) pricedModel(id string) *Model {
	if m := t.byKey[id]; m != nil && m.ID == id && !m.Free {
		return m
	}
	return nil
}

// BindingTargets lists canonical models with rates in the active catalog.
func (t *Table) BindingTargets() []string {
	ids := []string{}
	for id := range t.byKey {
		if t.pricedModel(id) != nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// CanBind accepts an unrecognized, named model with no existing binding.
func (t *Table) CanBind(r usage.Response) bool {
	id := strings.TrimSpace(r.Model)
	if id == "" || strings.EqualFold(id, "unknown") || len(id) > 512 {
		return false
	}
	res := t.resolveResponse(r)
	return res.Kind == Unknown && !res.noPublicRate && res.Reason != "no fast-mode price"
}

// WithBinding updates the custom configuration while retaining existing prices.
func (t *Table) WithBinding(c *Custom, b Binding) error {
	key, target, err := b.normalize()
	if err != nil {
		return err
	}
	if !t.CanBind(usage.Response{Source: b.Source, Model: b.Model}) {
		return errors.New("this model already has a known rate or is intentionally excluded")
	}
	if t.pricedModel(target) == nil {
		return errors.New("the selected model has no available API rate")
	}
	b.Model, b.Target = strings.TrimSpace(b.Model), target
	for i, existing := range c.Bindings {
		k, _, _ := existing.normalize()
		if k == key {
			c.Bindings[i] = b
			return nil
		}
	}
	c.Bindings = append(c.Bindings, b)
	return nil
}

func (t *Table) resolveResponse(r usage.Response) Resolution {
	res := t.Resolve(r.Model, r.Provider)
	if res.Kind != Unknown || res.noPublicRate || res.Reason == "no fast-mode price" {
		return res
	}
	id := t.bindings[modelBindingKey{r.Source, strings.ToLower(strings.TrimSpace(r.Model))}]
	if m := t.pricedModel(id); m != nil {
		return Resolution{Kind: Priced, Model: m, Fast: res.Fast}
	}
	return res
}
