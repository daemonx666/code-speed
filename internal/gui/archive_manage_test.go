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
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestArchiveCleanupRequiresCurrentPreviewAndCreatesRestorableBackup(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("CODE_SPEED_HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	svc := service.New("dev")
	handler := Handler(svc, nil, nil)
	now := time.Now()
	old := now.AddDate(0, -7, 0)
	m := svc.Monitor()
	for _, r := range []usage.Response{
		{Key: "old-codex", Source: usage.Codex, EndMs: old.UnixMilli(), Tokens: usage.Tokens{Output: 100}},
		{Key: "old-claude", Source: usage.ClaudeCode, EndMs: old.UnixMilli(), Tokens: usage.Tokens{Output: 300}},
		{Key: "new-codex", Source: usage.Codex, EndMs: now.UnixMilli(), Tokens: usage.Tokens{Output: 50}},
	} {
		m.Engine.Response(r)
	}
	svc.SeedNow()
	post := func(path string, data []byte, want int, dst any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/archive/"+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s got %d, want %d: %s", path, rec.Code, want, rec.Body.String())
		}
		if dst != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	idBody := func(id string) []byte {
		body, err := json.Marshal(map[string]string{"id": id})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}

	var info service.ArchiveManagement
	get(t, handler, "/api/archive/manage", &info)
	if info.Days != 1 || len(info.Sources) != 2 || info.Bytes <= 0 {
		t.Fatalf("archive summary: %+v", info)
	}
	post("cleanup/apply", idBody(""), http.StatusConflict, nil)
	var preview service.ArchiveCleanupReview
	post("cleanup/preview", []byte(`{"months":6,"source":"codex"}`), http.StatusOK, &preview)
	if preview.Days != 1 || preview.Requests != 1 || preview.ID == "" ||
		m.Engine.Period(now.UnixMilli(), engine.PeriodAll).Output != 450 {
		t.Fatalf("cleanup preview changed the archive or miscounted: %+v", preview)
	}
	var result engine.ArchiveCleanupResult
	post("cleanup/apply", idBody(preview.ID), http.StatusOK, &result)
	post("cleanup/apply", idBody(preview.ID), http.StatusConflict, nil)
	if remaining := m.Engine.Period(now.UnixMilli(), engine.PeriodAll).Output; remaining != 350 {
		t.Fatalf("cleanup changed usage outside the filter: %d", remaining)
	}
	data, err := os.ReadFile(result.Backup)
	if err != nil {
		t.Fatal(err)
	}
	var restore service.ArchiveReview
	post("preview", data, http.StatusOK, &restore)
	post("restore", idBody(restore.ID), http.StatusOK, nil)
	if restored := m.Engine.Period(now.UnixMilli(), engine.PeriodAll).Output; restored != 450 {
		t.Fatalf("cleanup backup could not recover usage: %d", restored)
	}
}
