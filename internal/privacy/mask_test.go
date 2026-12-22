package privacy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMaskHidesMoneyProjectsTitlesAndPaths(t *testing.T) {
	m := New()
	o := Opts{Name: "项目 %d", Amount: "$•••"}
	in := `{
	  "today": {"costMicro": 18700000, "output": 1200, "avgSpeed": 84.2},
	  "last30BySource": {"codex": 5000000},
	  "liveCostPerHour": 120,
	  "cost": "$18.70",
	  "agents": [{"id": "/logs/a.jsonl", "label": "fix the login bug", "phase": "idle", "project": "acme-web"}],
	  "byProject": [{"name": "secret-app", "label": "Secret", "costMicro": 9}, {"name": "acme-web", "label": "acme-web"}],
	  "messages": [{"role": "user", "text": "here is my api key"}],
	  "dataDir": "/Users/me/Library/code-speed",
	  "alerts": [{"kind": "budget", "title": "Today's spend reached 80%", "body": "$8 spent of $10"},
	             {"kind": "quota", "title": "Codex weekly quota at 81%", "body": "Resets in 3d"}],
	  "quotas": [{"usedPercent": 81}]
	}`
	var v map[string]any
	if err := json.Unmarshal(m.JSON([]byte(in), o), &v); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(v)
	s := string(out)
	for _, leak := range []string{"18700000", "5000000", "18.70", "fix the login", "secret-app", "Secret", "acme-web",
		"api key", "/Users/me", "$8 spent"} {
		if strings.Contains(s, leak) {
			t.Errorf("%q leaks: %s", leak, s)
		}
	}
	for _, kept := range []string{`"output":1200`, `"avgSpeed":84.2`, `"usedPercent":81`, `"privacy":true`,
		`"cost":"$•••"`, "Resets in 3d", `"id":"/logs/a.jsonl"`} {
		if !strings.Contains(s, kept) {
			t.Errorf("%s lost: %s", kept, s)
		}
	}
	// the same project keeps its number, in the order first seen
	if p := v["agents"].([]any)[0].(map[string]any)["project"]; p != "项目 1" {
		t.Errorf("agent project %v", p)
	}
	rows := v["byProject"].([]any)
	if a, b := rows[0].(map[string]any), rows[1].(map[string]any); a["name"] != "项目 2" || a["label"] != "项目 2" || b["name"] != "项目 1" {
		t.Errorf("project rows %v", rows)
	}
	if m.Real("项目 2") != "secret-app" || m.Real("Project 2") != "secret-app" || m.Real("other") != "other" {
		t.Errorf("real names: %q %q", m.Real("项目 2"), m.Real("other"))
	}
	// a document that isn't JSON passes unchanged
	if got := string(m.JSON([]byte("not json"), o)); got != "not json" {
		t.Errorf("non-JSON %q", got)
	}
}

// Message search answers with pieces of the conversation.
func TestMaskHidesSearchHits(t *testing.T) {
	in := `{"hits":[{"agent":"/logs/a.jsonl","source":"codex","project":"acme-web","anchor":"7","role":"user","before":"the $40 ","match":"key","after":" of acme"}],
	  "change":{"before":{"requests":3},"after":{"requests":4}}}`
	out := string(New().JSON([]byte(in), Opts{Name: "Project %d", Amount: "$•••"}))
	for _, leak := range []string{"$40", `"key"`, "of acme", "acme-web"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaks: %s", leak, out)
		}
	}
	for _, kept := range []string{`"anchor":"7"`, `"role":"user"`, `"before":{"requests":3}`, `"after":{"requests":4}`} {
		if !strings.Contains(out, kept) {
			t.Errorf("%s lost: %s", kept, out)
		}
	}
}
