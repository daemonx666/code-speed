package gui

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/daemonx666/code-speed/internal/alerts"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/privacy"
	"github.com/daemonx666/code-speed/internal/service"
)

// sensitive names a field that may hold money, a project, a title, text
// or a path.
var sensitive = regexp.MustCompile(`(?i)cost|micro|usd|price|bill|budget|spend|project|path|dir|title|text|transcript|cwd|folder|file|subscri`)

func jsonNames(t reflect.Type, seen map[reflect.Type]bool, out map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if tag == "-" || !f.IsExported() {
			continue
		}
		if tag != "" {
			out[tag] = true
		}
		jsonNames(f.Type, seen, out)
	}
}

// The masked answers' every field whose name looks sensitive is in one of
// the masker's lists: a new field must be sorted into one.
func TestEveryMaskedFieldIsClassified(t *testing.T) {
	names := map[string]bool{}
	seen := map[reflect.Type]bool{}
	for _, v := range []any{view{}, liveView{}, trayStatus{}, engine.PeriodView{}, engine.Activity{}, engine.Session{},
		service.SessionDetail{}, service.SessionMessage{}, alerts.Alert{}, service.BillReport{}, service.BillInfo{},
		engine.QuotaPastWindow{}, engine.CostAttribution{}} {
		jsonNames(reflect.TypeOf(v), seen, names)
	}
	var missing []string
	for n := range names {
		if !sensitive.MatchString(n) || privacy.IsMoney(n) {
			continue
		}
		if !slices.Contains(privacy.Hidden, n) && !slices.Contains(privacy.Projects, n) && !slices.Contains(privacy.Kept, n) {
			missing = append(missing, n)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Fatalf("sort these into privacy.Money, Hidden, Projects or Kept: %v", missing)
	}
}

func TestMaskedPaths(t *testing.T) {
	for p, want := range map[string]bool{"/api/snapshot": true, "/api/period": true, "/api/sessions/search": true,
		"/api/settings": false, "/api/prices": false, "/api/export": false, "/api/library/skills": false, "/index.html": false} {
		if maskedPath(p) != want {
			t.Errorf("%s masked %v", p, !want)
		}
	}
}
