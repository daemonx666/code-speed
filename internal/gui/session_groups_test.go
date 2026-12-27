package gui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestSessionFamilyListsAndDetailsCountRequestsOnce(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("CODE_SPEED_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	project := filepath.Join(home, "claude", "projects", "project")
	root := filepath.Join(project, "root.jsonl")
	child := filepath.Join(project, "root", "subagents", "agent-child.jsonl")
	orphan := filepath.Join(project, "missing", "subagents", "agent-orphan.jsonl")
	now := time.Now().Add(-time.Second)
	record := func(id string, output int, at time.Time) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":"claude-sonnet-5-5","stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":%d}}}`+"\n",
			at.Format(time.RFC3339Nano), id, output)
	}
	shared := record("shared", 40, now.Add(-2*time.Second))
	childOnly := record("child-only", 60, now)
	writeSessionFixture(t, root, []byte(shared))
	writeSessionFixture(t, child, []byte(shared+childOnly))
	writeSessionFixture(t, orphan, []byte(record("orphan", 999, now)))

	assertDetail := func(h http.Handler) {
		t.Helper()
		var detail service.SessionDetail
		get(t, h, "/api/session?id="+url.QueryEscape(root), &detail)
		if got := detail.Session; got.Agent != root || got.Subagent || got.Requests != 2 || got.Input != 200 || got.Output != 100 || got.CostMicro <= 0 {
			t.Fatalf("wrong family summary: %+v", got)
		}
		if len(detail.Requests) != 1 || len(detail.Children) != 1 || len(detail.Children[0].Requests) != 1 ||
			detail.Children[0].Requests[0].Key != "child-only" || detail.Children[0].Session.Agent != child ||
			detail.Session.CostMicro != detail.Requests[0].CostMicro+detail.Children[0].Requests[0].CostMicro {
			t.Fatalf("incorrect or duplicated child detail: %+v", detail)
		}
	}
	svc := service.New("dev")
	svc.SeedNow()
	handler := Handler(svc, nil, nil)
	var rows []engine.Session
	get(t, handler, "/api/sessions?since=week", &rows)
	if len(rows) != 1 || rows[0].Agent != root || rows[0].Requests != 2 || rows[0].Input != 200 || rows[0].Output != 100 {
		t.Fatalf("list must only have the main session with unique usage: %+v", rows)
	}
	assertDetail(handler)
	if total := svc.Monitor().Engine.Period(time.Now().UnixMilli(), engine.PeriodAll); total.Requests != 3 || total.Output != 1099 {
		t.Fatalf("orphan filtering changed underlying usage: %+v", total.Agg)
	}
	costs, err := svc.CostSessions(t.Context(), service.CostSessionQuery{
		Source: usage.ClaudeCode, Dimension: "source", Period: engine.PeriodWeek,
	})
	if err != nil || len(costs) != 1 || costs[0].Session.Agent != root || costs[0].Session.Requests != 2 ||
		len(costs[0].Children) != 1 {
		t.Fatalf("cost drilldown split the family or miscounted it: %+v %v", costs, err)
	}
	var scopedCost int64
	for _, r := range costs[0].Requests {
		scopedCost += r.CostMicro
	}
	for _, r := range costs[0].Children[0].Requests {
		scopedCost += r.CostMicro
	}
	if scopedCost != costs[0].Session.CostMicro {
		t.Fatalf("scoped cost %d != family cost %d", scopedCost, costs[0].Session.CostMicro)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/session?id="+url.QueryEscape(orphan), nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing parent appeared in session detail: HTTP %d", rec.Code)
	}

	// Archived-day search resolves the relationship even with a cold engine.
	fresh := Handler(service.New("dev"), nil, nil)
	search := httptest.NewRequest(http.MethodPost, "/api/sessions/search", strings.NewReader(`{}`))
	search.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	fresh.ServeHTTP(rec, search)
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || rec.Code != http.StatusOK ||
		len(rows) != 1 || rows[0].Agent != root || rows[0].Requests != 2 || rows[0].Output != 100 {
		t.Fatalf("cold search lost or double counted the family: %s, %v", rec.Body, err)
	}
	assertDetail(fresh)
}
