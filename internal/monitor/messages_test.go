package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

func said(id string, at time.Time) string {
	return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":%q,"cwd":"/w/acme","origin":{"kind":"human"},"message":{"role":"user","content":"hello"}}`+"\n",
		id, at.UTC().Format(time.RFC3339Nano))
}

func TestMessagesAreCountedOnceAndKept(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	old := now.AddDate(0, 0, -5)
	log := func(name string, mod time.Time, text string) {
		path := filepath.Join(root, name)
		os.WriteFile(path, []byte(text), 0o600)
		os.Chtimes(path, mod, mod)
	}
	log("old.jsonl", old, said("u1", old)+assistant("a1", old, 10)+said("u2", old)+assistant("a2", old, 10))
	// a fork copies the history it begins with
	log("fork.jsonl", now, said("u1", old)+assistant("a1", old, 10)+said("u3", now)+assistant("a3", now, 10)+assistant("a4", now, 10))
	roots := []source.Root{{Source: usage.ClaudeCode, Dir: root}}
	hist := filepath.Join(t.TempDir(), "history.json")
	check := func(when string, m *Monitor) {
		t.Helper()
		v := m.Engine.Period(time.Now().UnixMilli(), engine.PeriodWeek).Messages
		if v == nil || v.Count != 3 || v.Requests != 4 || v.Days != 2 || v.Missing != 0 || v.Series[1] != 2 || v.Series[6] != 1 ||
			len(v.ByProject) != 1 || v.ByProject[0].Name != "acme" || v.ByProject[0].Count != 3 {
			t.Fatalf("%s: %+v", when, v)
		}
		all := m.Engine.Period(time.Now().UnixMilli(), engine.PeriodWeek)
		for _, r := range append(append(all.BySource, all.ByModel...), all.ByProject...) {
			if r.CostMicro <= 0 || r.Split == nil || r.Split.Sum() != r.CostMicro || r.Split.EstMicro != 0 || r.Split.Full != r.CostMicro {
				t.Fatalf("%s: %s cost %d, parts %+v", when, r.Name, r.CostMicro, r.Split)
			}
		}
		if n := m.Engine.Snapshot(time.Now().UnixMilli()).Today.Messages; n == nil || *n != 1 {
			t.Fatalf("%s: today %v", when, n)
		}
	}
	for start := range 3 {
		m := open(t, hist, roots, nil)
		m.Seed(time.Now())
		check(fmt.Sprintf("start %d", start+1), m)
		m.CloseHistory(time.Now())
	}

	// a history from before messages were counted
	strip := func() {
		b, _ := os.ReadFile(hist)
		var h map[string]any
		json.Unmarshal(b, &h)
		delete(h, "messagesRead")
		delete(h, "splitRead")
		for _, d := range h["days"].([]any) {
			delete(d.(map[string]any), "messages")
			delete(d.(map[string]any), "split")
		}
		b, _ = json.Marshal(h)
		os.WriteFile(hist, b, 0o600)
	}
	strip()
	m := open(t, hist, roots, nil)
	m.Seed(time.Now())
	if v := m.Engine.Period(time.Now().UnixMilli(), engine.PeriodWeek).Messages; v.Missing != 1 || v.Count != 1 || !v.Counting {
		t.Fatalf("before looking: %+v", v)
	}
	m.FillOldDays(context.Background())
	check("looked up in the logs", m)
	m.CloseHistory(time.Now())
	m = open(t, hist, roots, nil)
	m.Seed(time.Now())
	check("and kept", m)
	if _, _, ok := m.Engine.OldDaysMissing(); ok {
		t.Fatal("it would read all the logs again")
	}
	m.CloseHistory(time.Now())

	// the old log is gone but for the part the fork has: not known, not 1
	strip()
	os.Remove(filepath.Join(root, "old.jsonl"))
	m = open(t, hist, roots, nil)
	m.Seed(time.Now())
	m.FillOldDays(context.Background())
	if v := m.Engine.Period(time.Now().UnixMilli(), engine.PeriodWeek).Messages; v.Missing != 1 || v.Count != 1 || v.Counting {
		t.Fatalf("with a log gone: %+v", v)
	}
}
