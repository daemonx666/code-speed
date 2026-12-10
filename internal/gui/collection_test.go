package gui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/service"
)

func TestCollectionDiagnosticsAndPriceBinding(t *testing.T) {
	t.Setenv("CODE_SPEED_HOME", t.TempDir())
	home := t.TempDir()
	setHome(t, home)
	codex := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", codex)
	dir := filepath.Join(codex, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for _, model := range []string{"relay-model-test", "codex-auto-review"} {
		at := now.Format(time.RFC3339)
		events := fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"cwd":"/work/test","model_provider":"openai"}}
{"timestamp":%q,"type":"turn_context","payload":{"model":%q,"effort":"high"}}
{"timestamp":%q,"type":"token_usage_record","payload":{"response_id":%q,"usage":{"input_tokens":1000,"output_tokens":100}}}
`, at, model, at, model, at, model)
		if err := os.WriteFile(filepath.Join(dir, model+".jsonl"), []byte(events), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := service.New("test")
	s.SeedNow()
	h := Handler(s, nil, nil)
	diagnosis := func() struct {
		Paths     []string
		SuccessMs int64
		Requests  int64
		Missing   int64
		Failure   string
	} {
		t.Helper()
		var d struct {
			Paths     []string
			SuccessMs int64
			Requests  int64
			Missing   int64
			Failure   string
		}
		get(t, h, "/api/sources/codex/diagnostics", &d)
		return d
	}
	if d := diagnosis(); !slices.Contains(d.Paths, dir) || d.SuccessMs == 0 || d.Requests != 2 || d.Missing != 1 || d.Failure != "" {
		t.Fatalf("diagnosis before binding: %+v", d)
	}
	var models []string
	get(t, h, "/api/prices/models", &models)
	if !slices.Contains(models, "gpt-6.2-astra") || slices.Contains(models, "codex-auto-review") {
		t.Fatal("binding targets must be priced models")
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return rec
	}
	reviewResponse := post("/api/prices/reprice/preview", "{}")
	var review service.PriceReview
	if err := json.Unmarshal(reviewResponse.Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	if review.PricesVersion == 0 || len(review.Unpriced) != 2 {
		t.Fatalf("pricing review: %+v", review)
	}
	for _, issue := range review.Unpriced {
		if issue.CanBind != (issue.Model == "relay-model-test") {
			t.Fatalf("unexpected binding option: %+v", issue)
		}
	}

	if rec := post("/api/prices/bind", `{"source":"codex","model":"codex-auto-review","target":"gpt-6.2-astra"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unpublished model binding should be rejected: %d", rec.Code)
	}
	if rec := post("/api/prices/bind", `{"source":"codex","model":"relay-model-test","target":"gpt-6.2-astra"}`); rec.Code != http.StatusOK {
		t.Fatalf("binding: %d %s", rec.Code, rec.Body)
	}
	s.SeedNow()
	if d := diagnosis(); d.Requests != 2 || d.Missing != 0 {
		t.Fatalf("diagnosis after binding: %+v", d)
	}
	var snapshot view
	get(t, h, "/api/snapshot", &snapshot)
	if snapshot.Today.CostMicro == 0 || snapshot.Today.Unpriced != 1 {
		t.Fatalf("unexpected result after binding: %+v", snapshot.Today)
	}
}
