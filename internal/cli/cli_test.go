package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestVersus(t *testing.T) {
	for _, c := range []struct {
		now, base float64
		lower     bool
		want      string
	}{
		{72, 100, false, "28% slower"},
		{112, 100, false, "12% faster"},
		{103, 100, false, "as usual"},
		{1500, 2000, true, "25% faster"},
		{0, 100, false, ""},
	} {
		if got := Versus(c.now, c.base, c.lower); got != c.want {
			t.Errorf("Versus(%v, %v, %v) = %q, want %q", c.now, c.base, c.lower, got, c.want)
		}
	}
}

func TestPrivacyHidesAmountsAndProjects(t *testing.T) {
	hideAs = "$•••"
	defer func() { hideAs = "" }()
	a := engine.Agg{Requests: 3, CostMicro: 18_700_000}
	var out bytes.Buffer
	printStats(&out, engine.PeriodView{Period: "day", Agg: a, ByProject: []engine.Row{{Name: "acme-web", Label: "acme-web", Source: usage.Codex, Agg: a}}},
		"project", settings.Settings{ProjectAliases: map[string]string{"acme-web": "Acme"}})
	s := engine.Snapshot{LiveCostPerHour: 5_000_000}
	s.Today.CostMicro = 18_700_000
	out.WriteString(Line(s))
	if err := printJSON(&out, map[string]any{"project": "acme-web", "costMicro": 18_700_000}); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"18.7", "18700000", "$5", "acme", "Acme"} {
		if strings.Contains(out.String(), leak) {
			t.Errorf("%q leaks:\n%s", leak, &out)
		}
	}
	if !strings.Contains(out.String(), "Project 1") || !strings.Contains(out.String(), "$•••") {
		t.Errorf("no stand-ins:\n%s", &out)
	}
}
