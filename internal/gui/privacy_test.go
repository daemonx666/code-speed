package gui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/daemonx666/code-speed/internal/alerts"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/privacy"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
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
		engine.QuotaPastWindow{}, engine.CostAttribution{}, service.SessionMessageResults{}} {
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
		"/api/prices": false, "/api/export": false, "/api/library/skills": false, "/index.html": false} {
		if maskedPath(p) != want {
			t.Errorf("%s masked %v", p, !want)
		}
	}
}

func testHandler(t *testing.T) (http.Handler, *service.Service) {
	t.Helper()
	t.Setenv("CODE_SPEED_HOME", t.TempDir())
	setHome(t, t.TempDir()) // no real logs
	svc := service.New("v9")
	return Handler(svc, func() {}, func(string) {}), svc
}

// Every answer that carries the settings carries them whole in privacy
// mode: the page adopts them and saves them back.
func TestPrivacyNeverMasksTheSettings(t *testing.T) {
	h, svc := testHandler(t)
	st := svc.Settings()
	st.Privacy = true
	st.Subscriptions = map[usage.Source]float64{usage.ClaudeCode: 200}
	st.Paths = map[usage.Source][]string{usage.Codex: {t.TempDir()}} // absolute on Windows too
	st.Alerts.CostJumpUSD = 25
	if err := svc.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/api/settings"}, {"POST", "/api/reload"}, {"GET", "/api/update"}} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		var v settingsView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		if g := v.Settings; g.Subscriptions[usage.ClaudeCode] != 200 || len(g.Paths[usage.Codex]) != 1 || g.Alerts.CostJumpUSD != 25 {
			t.Errorf("%s masked the settings: %+v", c.path, g)
		}
		if rec.Header().Get(settingsAnswer) != "" {
			t.Errorf("%s: the mark got out", c.path)
		}
	}
	// what answers with the settings must go through writeSettings
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if !strings.HasSuffix(f, "_test.go") && strings.Contains(string(b), "writeJSON(w, settingsOf(") {
			t.Errorf("%s answers with the settings through writeJSON", f)
		}
	}
}

// The panel saves only what it changed: privacy turned on meanwhile (the
// shortcut, the tray) stays on, and so does the orb's new place.
func TestPatchKeepsWhatThePageDidNotChange(t *testing.T) {
	h, svc := testHandler(t)
	if err := svc.EditSettings(func(st *settings.Settings) error {
		st.Privacy = true
		st.Subscriptions = map[usage.Source]float64{usage.ClaudeCode: 200, usage.Codex: 20}
		st.Orb = settings.Orb{On: true, X: 40, Y: 300, Placed: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	patch := func(body string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings?patch=1", strings.NewReader(body)))
		return rec.Code
	}
	if c := patch(`{"theme":"dark","subscriptions":{"codex":20},"orb":{"on":true,"x":9,"y":9}}`); c != 200 {
		t.Fatalf("status %d", c)
	}
	st := svc.Settings()
	if !st.Privacy || st.Theme != "dark" || st.Orb != (settings.Orb{On: true, X: 40, Y: 300, Placed: true}) {
		t.Errorf("after the patch: %+v", st)
	}
	if len(st.Subscriptions) != 1 || st.Subscriptions[usage.Codex] != 20 {
		t.Errorf("a field is replaced whole: %v", st.Subscriptions)
	}
	if c := patch(`{"privacy":false}`); c != 200 || svc.Settings().Privacy {
		t.Errorf("privacy off: %d, %v", c, svc.Settings().Privacy)
	}
	if c := patch(`{"theme":`); c != 400 {
		t.Errorf("a broken patch: %d", c)
	}
}
