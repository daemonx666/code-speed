package gui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/service"
)

func TestLocalSessionSearchAndActions(t *testing.T) {
	t.Setenv("CODE_SPEED_HOME", t.TempDir())
	home := t.TempDir()
	setHome(t, home)
	codex := filepath.Join(home, "codex")
	claude := filepath.Join(home, "claude")
	t.Setenv("CODEX_HOME", codex)
	t.Setenv("CLAUDE_CONFIG_DIR", claude)

	project := filepath.Join(home, "my project")
	downloads := filepath.Join(home, "Downloads")
	for _, dir := range []string{project, downloads} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	date := time.Now().AddDate(0, 0, -30)
	at := time.Date(date.Year(), date.Month(), date.Day(), 12, 0, 0, 0, time.Local)
	before := at.AddDate(0, 0, -60)
	stamp := func(ts time.Time) string { return ts.Format(time.RFC3339) }
	log := fmt.Appendf(nil, `{"type":"session_meta","timestamp":%q,"payload":{"id":"fixture","cwd":%q}}
{"type":"response_item","timestamp":%q,"payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Hidden context"},{"type":"input_text","text":"Fix the Café search"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["agents_md.instructions","user.text"]}}}
{"type":"event_msg","timestamp":%q,"payload":{"type":"user_message","message":"Fix the Café search"}}
{"type":"turn_context","timestamp":%q,"payload":{"model":"gpt-6.2-astra"}}
{"type":"response_item","timestamp":%q,"payload":{"type":"reasoning","summary":[{"text":"Private reasoning"}]}}
{"type":"response_item","timestamp":%q,"payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Use **Unicode**."}]}}
{"type":"turn_context","timestamp":%q,"payload":{"model":"gpt-6.2-sol"}}
`, stamp(before), project, stamp(at), stamp(at), stamp(at), stamp(at), stamp(at), stamp(at.AddDate(0, 0, 1)))

	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	zipped := encoder.EncodeAll(log, nil)
	encoder.Close()
	archived := filepath.Join(codex, "archived_sessions", "fixture.jsonl.zst")
	writeSessionFixture(t, archived, zipped)
	// An older-started file in Codex's day tree also participates after a resume.
	resumed := filepath.Join(codex, "sessions", before.Format("2006"), before.Format("01"), before.Format("02"), "resumed.jsonl")
	writeSessionFixture(t, resumed, bytes.Replace(log, []byte("fixture"), []byte("resumed"), 1))

	claudeLog := filepath.Join(claude, "projects", "p", "claude.jsonl")
	writeSessionFixture(t, claudeLog, fmt.Appendf(nil, `{"type":"user","timestamp":%q,"cwd":%q,"message":{"role":"user","content":"Other question"}}
{"type":"user","timestamp":%q,"isMeta":true,"message":{"content":"Hidden context"}}
{"type":"assistant","timestamp":%q,"message":{"id":"abc","model":"claude-sonnet-5-5","content":[{"type":"thinking","thinking":"Private reasoning"},{"type":"text","text":"Claude response"}]}}
{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","content":"Private tool output"}]}}
`, stamp(at), project, stamp(at), stamp(at), stamp(at)))

	h := Handler(service.New("v9"), nil, nil) // cold engine; no seeding
	post := func(path string, v any, contentType string) *httptest.ResponseRecorder {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	search := func(q service.SessionSearch, want int) {
		t.Helper()
		rec := post("/api/sessions/search", q, "application/json")
		var result []engine.Session
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || len(result) != want {
			t.Fatalf("search %+v: %d %s", q, rec.Code, rec.Body.String())
		}
	}
	day := at.Format(time.DateOnly)
	search(service.SessionSearch{Keyword: "CAFÉ", Model: "ASTRA", Project: "my project", From: day, To: day}, 2)
	search(service.SessionSearch{Keyword: "other question", From: day, To: day}, 1)
	search(service.SessionSearch{Keyword: "Café", To: before.AddDate(0, 0, -1).Format(time.DateOnly)}, 0)
	search(service.SessionSearch{Keyword: "Hidden context", From: day, To: day}, 0)
	search(service.SessionSearch{Model: "GPT-UNKNOWN", From: day, To: day}, 0)
	if rec := post("/api/sessions/search", service.SessionSearch{From: day, To: before.Format(time.DateOnly)}, "application/json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid dates: %d", rec.Code)
	}

	var detail service.SessionDetail
	get(t, h, "/api/session?id="+url.QueryEscape(archived), &detail)
	if !detail.Transcript || !detail.ProjectDir || detail.Session.Project != "my project" || detail.From != "log" {
		t.Fatalf("unexpected archived session detail: %+v", detail)
	}
	for _, file := range []string{archived, claudeLog} {
		var messages []service.SessionMessage
		get(t, h, "/api/session/conversation?id="+url.QueryEscape(file), &messages)
		if len(messages) != 2 || messages[0].Role != "user" || messages[1].Role != "assistant" {
			t.Fatalf("unexpected conversation: %+v", messages)
		}
	}

	messageSearch := func(q service.SessionSearch, want int) service.SessionMessageResults {
		t.Helper()
		rec := post("/api/sessions/messages/search", q, "application/json")
		var result service.SessionMessageResults
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || len(result.Hits) != want {
			t.Fatalf("message search %+v: %d %s", q, rec.Code, rec.Body.String())
		}
		return result
	}
	hits := messageSearch(service.SessionSearch{Keyword: "CAFÉ", Project: "my project", From: day, To: day}, 2).Hits
	for _, hit := range hits {
		var messages []service.SessionMessage
		get(t, h, "/api/session/conversation?id="+url.QueryEscape(hit.Agent), &messages)
		if hit.Anchor == "" || hit.Anchor != messages[0].Anchor || hit.Match != "Café" ||
			hit.Before != "Fix the " || hit.After != " search" || hit.Ms != at.UnixMilli() {
			t.Fatalf("message hit does not identify rendered message: %+v", hit)
		}
	}
	messageSearch(service.SessionSearch{Keyword: "Café", From: at.AddDate(0, 0, 1).Format(time.DateOnly)}, 0)
	messageSearch(service.SessionSearch{Keyword: "Café", From: day, To: day, Project: "different project"}, 0)
	messageSearch(service.SessionSearch{Keyword: "Hidden context", From: day, To: day}, 0)
	messageSearch(service.SessionSearch{Keyword: "Private tool output", From: day, To: day}, 0)
	claudeHits := messageSearch(service.SessionSearch{Keyword: "claude response", From: day, To: day}, 1).Hits
	var claudeMessages []service.SessionMessage
	get(t, h, "/api/session/conversation?id="+url.QueryEscape(claudeLog), &claudeMessages)
	if claudeHits[0].Anchor == "" || claudeHits[0].Anchor != claudeMessages[1].Anchor {
		t.Fatalf("Claude result does not identify rendered message: %+v", claudeHits)
	}
	messageSearch(service.SessionSearch{Project: "my project", From: day, To: day}, 6)
	if rec := post("/api/sessions/messages/search", service.SessionSearch{From: day, To: before.Format(time.DateOnly)}, "application/json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid message search dates: %d", rec.Code)
	}

	var many []byte
	for i := range 100 {
		many = fmt.Appendf(many, "{\"type\":\"user\",\"timestamp\":%q,\"cwd\":%q,\"message\":{\"content\":%q}}\n",
			stamp(at.Add(time.Duration(i)*time.Second)), filepath.Join(home, "results"), fmt.Sprintf("same label %03d", i))
	}
	longLog := filepath.Join(claude, "projects", "results", "many.jsonl")
	writeSessionFixture(t, longLog, many)
	bounded := messageSearch(service.SessionSearch{Keyword: "same label", Project: "results", From: day, To: day}, 80)
	if !bounded.Truncated || bounded.Hits[0].After != " 099" || bounded.Hits[79].After != " 020" {
		t.Fatalf("unexpected bounded results: truncated=%v, first=%+v, last=%+v", bounded.Truncated, bounded.Hits[0], bounded.Hits[79])
	}

	req := map[string]string{"id": archived}
	rec := post("/api/session/export", req, "application/json")
	var out struct{ Path string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || filepath.Dir(out.Path) != downloads || filepath.Ext(out.Path) != ".md" {
		t.Fatalf("export: %d %s", rec.Code, rec.Body.String())
	}
	data, err := os.ReadFile(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "## User\n\nFix the Café search") ||
		!strings.Contains(string(data), "## Assistant\n\nUse **Unicode**.") || strings.Contains(string(data), "Private") {
		t.Fatalf("unexpected Markdown: %q", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(out.Path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("export is not private: %v %v", info, err)
		}
	}
	if rec := post("/api/session/export", req, "text/plain"); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("cross-origin simple content type accepted: %d", rec.Code)
	}
	outside := filepath.Join(home, "outside.jsonl")
	writeSessionFixture(t, outside, log)
	access := func(path string) {
		t.Helper()
		for _, endpoint := range []string{"/api/session/export", "/api/session/project"} {
			if rec := post(endpoint, map[string]string{"id": path}, "application/json"); rec.Code != http.StatusNotFound {
				t.Fatalf("access outside session roots: %s %d", endpoint, rec.Code)
			}
		}
	}
	access(outside)
	link := filepath.Join(filepath.Dir(archived), "link.jsonl")
	if err := os.Symlink(outside, link); err == nil {
		access(link)
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
}

func writeSessionFixture(t *testing.T, file string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
