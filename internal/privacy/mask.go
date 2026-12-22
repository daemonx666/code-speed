// Package privacy hides what a screen share shouldn't show: money,
// project names, session titles, conversation text and file paths. The
// panel's API runs every JSON answer through a Masker while the user has
// privacy on, so a new page cannot forget to.
package privacy

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
)

// Money keys hold amounts: numbers become 0, text the currency's "•••".
// Any key ending in "Micro" is money too.
var Money = []string{"liveCostPerHour", "last30BySource", "costUSD", "cost", "subscriptions"}

// Hidden keys hold text that names the user's work: it becomes "".
var Hidden = []string{"text", "cwd", "path", "paths", "dataDir", "pluginDir", "pricesPath", "projectDir", "roots", "transcript"}

// Projects keys hold one project name, or a list of rows of them
// ("byProject"), each shown as "Project 1", "Project 2", … in the order
// first seen, the same for as long as the app runs.
var Projects = []string{"project", "projects", "byProject"}

// Kept keys look sensitive by name but hold nothing to hide ("title" is
// an alert's, which names no amount; a session's title is its "label",
// masked by the object's shape); the test of the API's types fails on a
// name in none of these lists.
var Kept = []string{"bill", "title", "context", "contextWindow", "files", "costMode", "costMicroPerMillion", "pricesCount", "pricesError", "pricesMode", "pricesMults",
	"pricesUpdated", "pricesVersion", "deltaPercent", "noPublicRate", "unpriced", "priced", "pricing", "priceTable"}

// Masker turns real names into stable stand-ins.
type Masker struct {
	mu       sync.Mutex
	projects map[string]int
}

// Opts are how stand-ins read.
type Opts struct {
	// Name formats a project's number ("Project %d", "项目 %d")
	Name string
	// Amount is how a hidden amount shows in text ("$•••")
	Amount string
}

// New makes a Masker.
func New() *Masker { return &Masker{projects: map[string]int{}} }

// Project is the stand-in for one project name.
func (m *Masker) Project(name string, o Opts) string {
	if name == "" {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.projects[name]
	if !ok {
		n = len(m.projects) + 1
		m.projects[name] = n
	}
	return fmt.Sprintf(o.Name, n)
}

// Real is the project a stand-in ("Project 3", "项目 3") names, or the
// name itself when it is none.
func (m *Masker) Real(name string) string {
	i := strings.LastIndexByte(name, ' ')
	var n int
	if _, err := fmt.Sscanf(name[i+1:], "%d", &n); err != nil || n == 0 {
		return name
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for real, k := range m.projects {
		if k == n {
			return real
		}
	}
	return name
}

// JSON masks a JSON document; one it can't read comes back unchanged.
// An object at the top gets "privacy": true.
func (m *Masker) JSON(b []byte, o Opts) []byte {
	var v any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return b
	}
	v = m.walk("", v, o)
	if o, ok := v.(map[string]any); ok {
		o["privacy"] = true
	}
	out, err := json.Marshal(v)
	if err != nil {
		return b
	}
	return append(out, '\n')
}

func in(list []string, k string) bool {
	for _, x := range list {
		if x == k {
			return true
		}
	}
	return false
}

// IsMoney says whether a key holds an amount.
func IsMoney(k string) bool {
	return strings.HasSuffix(k, "Micro") || strings.HasSuffix(k, "USD") || in(Money, k)
}

func (m *Masker) walk(key string, v any, o Opts) any {
	switch {
	case key == "":
	case IsMoney(key):
		return money(v, o)
	case in(Hidden, key):
		return blank(v)
	case in(Projects, key):
		return m.projectsOf(v, o)
	}
	switch x := v.(type) {
	case map[string]any:
		// engine.Session and engine.Agent: their label is the session's title
		session := has(x, "phase") && has(x, "label") && (has(x, "agent") || has(x, "id"))
		// service.SessionMessageHit: a piece of a message around the match
		hit := has(x, "anchor") && has(x, "agent")
		alert := (x["kind"] == "budget" || x["kind"] == "cost-jump") && has(x, "body")
		// in key order: projects are numbered as first seen, so the same
		// answer numbers them the same way every time
		for _, k := range slices.Sorted(maps.Keys(x)) {
			x[k] = m.walk(k, x[k], o)
		}
		if session {
			x["label"] = ""
		}
		if alert {
			x["body"] = ""
		}
		if hit {
			for _, k := range []string{"before", "match", "after"} {
				delete(x, k)
			}
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = m.walk("", e, o)
		}
		return x
	}
	return v
}

func has(o map[string]any, k string) bool { _, ok := o[k]; return ok }

// money zeroes numbers and masks text, through maps and lists.
func money(v any, o Opts) any {
	switch x := v.(type) {
	case json.Number:
		return json.Number("0")
	case string:
		if x == "" {
			return x
		}
		return o.Amount
	case map[string]any:
		for k, e := range x {
			x[k] = money(e, o)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = money(e, o)
		}
		return x
	}
	return v
}

func blank(v any) any {
	switch v.(type) {
	case string:
		return ""
	case []any:
		return []any{}
	case map[string]any:
		return map[string]any{}
	}
	return v
}

// projectsOf masks a name, a list of names, or rows ({name, label}).
func (m *Masker) projectsOf(v any, o Opts) any {
	switch x := v.(type) {
	case string:
		return m.Project(x, o)
	case []any:
		for i, e := range x {
			x[i] = m.projectsOf(e, o)
		}
		return x
	case map[string]any:
		name, _ := x["name"].(string)
		// in key order: projects are numbered as first seen, so the same
		// answer numbers them the same way every time
		for _, k := range slices.Sorted(maps.Keys(x)) {
			x[k] = m.walk(k, x[k], o)
		}
		if name != "" {
			x["name"] = m.Project(name, o)
			if has(x, "label") {
				x["label"] = x["name"]
			}
		}
		return x
	}
	return v
}
