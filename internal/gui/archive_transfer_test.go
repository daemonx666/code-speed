package gui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestArchiveNowAndBackupIncludeLatestUsage(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	setHome(t, home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	t.Setenv("CODE_SPEED_HOME", dir)
	svc := service.New("dev")
	h := Handler(svc, nil, nil)
	post := func(route string, body []byte, want int, result any) {
		t.Helper()
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/archive/"+route, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s: %d %s", route, rec.Code, rec.Body.String())
		}
		if result != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	post("now", []byte("{}"), http.StatusServiceUnavailable, nil)
	svc.SeedNow()
	m := svc.Monitor()
	m.SetArchiveSchedule(false, "23:55")
	now := time.Now().UnixMilli()
	r := usage.Response{Key: "first", Source: usage.Codex, EndMs: now, Tokens: usage.Tokens{Output: 100}}
	m.Engine.Response(r)
	var status struct{ SavedAtMs int64 }
	post("now", []byte("{}"), http.StatusOK, &status)
	reopened := engine.New(pricing.Bundled, time.Local)
	if err := reopened.LoadHistory(filepath.Join(dir, "history.json")); err != nil {
		t.Fatal(err)
	}
	if status.SavedAtMs < now || reopened.CheckpointTime() != status.SavedAtMs || reopened.Period(now, engine.PeriodDay).Output != 100 {
		t.Fatalf("manual save failed: %+v", status)
	}
	r.Key = "second"
	m.Engine.Response(r)
	var file struct{ Path string }
	post("export", []byte("{}"), http.StatusOK, &file)
	data, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODE_SPEED_HOME", t.TempDir())
	fresh := service.New("dev")
	fresh.SeedNow()
	h = Handler(fresh, nil, nil)
	var review service.ArchiveReview
	post("preview", data, http.StatusOK, &review)
	if len(review.Entries) != 1 || review.Entries[0].Requests != 2 || review.Entries[0].Status != "add" {
		t.Fatalf("backup preview: %+v", review)
	}
	body, err := json.Marshal(map[string]string{"id": review.ID})
	if err != nil {
		t.Fatal(err)
	}
	post("restore", body, http.StatusOK, nil)
	if got := fresh.Monitor().Engine.Period(now, engine.PeriodDay); got.Output != 200 {
		t.Fatalf("backup missed usage since manual archive: %+v", got.Agg)
	}
}
