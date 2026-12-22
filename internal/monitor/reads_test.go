package monitor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

func open(t *testing.T, hist string, roots []source.Root, pollers map[usage.Source]source.Poller) *Monitor {
	t.Helper()
	m := NewWith(engine.New(pricing.Bundled, time.Local), roots, pollers)
	m.LoadHistory(hist)
	return m
}

func requests(m *Monitor) int64 {
	return m.Engine.Period(time.Now().UnixMilli(), engine.PeriodMonth).Requests
}

// A Codex session begun weeks ago and resumed today is written to its old
// day's folder. It counts on every start, not only the first.
func TestResumedCodexSessionCountsOnEveryStart(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	began := now.AddDate(0, 0, -12)
	dir := filepath.Join(root, began.Format("2006/01/02"))
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "rollout-"+began.Format("2006-01-02T15-04-05")+"-0199aaaa-bbbb-7ccc-8ddd-eeeeffff0000.jsonl")
	turn := func(at time.Time, total int) string {
		ts := func(d time.Duration) string { return at.Add(d).UTC().Format(time.RFC3339Nano) }
		return fmt.Sprintf(`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-5.6-sol"}}`+"\n"+
			`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d},"last_token_usage":{"input_tokens":100,"output_tokens":50,"total_tokens":150}}}}`+"\n",
			ts(-5*time.Second), ts(0), total*100, total*50, total*150)
	}
	os.WriteFile(path, []byte(turn(began, 1)+turn(now.Add(-time.Second), 2)), 0o600)
	roots := []source.Root{{Source: usage.Codex, Dir: root}}
	hist := filepath.Join(t.TempDir(), "history.json")
	for start := 1; start <= 3; start++ {
		m := open(t, hist, roots, nil)
		m.Seed(time.Now())
		if s := m.Engine.Snapshot(time.Now().UnixMilli()); s.Today.Requests != 1 || requests(m) != 2 {
			t.Fatalf("start %d: today %d, month %d; want 1 and 2", start, s.Today.Requests, requests(m))
		}
		m.CloseHistory(time.Now())
	}

	// and resumed while the app runs
	m := open(t, hist, roots, nil)
	m.Seed(time.Now())
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(turn(time.Now(), 3))
	f.Close()
	m.Rediscover(time.Now())
	if s := m.Engine.Snapshot(time.Now().UnixMilli()); s.Today.Requests != 2 {
		t.Fatalf("resumed live: today %d, want 2", s.Today.Requests)
	}
}

// Quitting (or changing a setting that restarts the monitor) before the
// first read is done must not seal the days it never read.
func TestQuittingBeforeTheFirstReadLosesNothing(t *testing.T) {
	root := t.TempDir()
	old := time.Now().AddDate(0, 0, -20)
	path := filepath.Join(root, "old.jsonl")
	os.WriteFile(path, []byte(assistant("old", old, 10)), 0o600)
	os.Chtimes(path, old, old)
	roots := []source.Root{{Source: usage.ClaudeCode, Dir: root}}
	hist := filepath.Join(t.TempDir(), "history.json")

	m := open(t, hist, roots, nil)
	m.CloseHistory(time.Now())

	// given up halfway: what was read is not written, or it would count twice
	m = open(t, hist, roots, nil)
	m.Engine.Response(usage.Response{Source: usage.ClaudeCode, Key: "old", EndMs: old.UnixMilli(), Final: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.SeedContext(ctx, time.Now())
	m.CloseHistory(time.Now())

	for start := 1; start <= 2; start++ {
		m = open(t, hist, roots, nil)
		m.Seed(time.Now())
		if n := requests(m); n != 1 {
			t.Fatalf("start %d after quitting early: %d requests, want 1", start, n)
		}
	}
}

const cursor = usage.Source("cursor")

type flaky struct {
	fail bool
	part bool // some records come before the failure
	at   time.Time
	from time.Time
}

func (p *flaky) Poll(_ context.Context, since, _ time.Time, _ *source.Dedup, sink source.Sink) error {
	p.from = since
	if p.fail {
		if p.part {
			sink.Response(usage.Response{Source: cursor, Key: "a", EndMs: p.at.UnixMilli(), Final: true})
		}
		return errors.New("offline")
	}
	for i, k := range []string{"a", "b"} {
		sink.Response(usage.Response{Source: cursor, Key: k, EndMs: p.at.UnixMilli() + int64(i), Final: true})
	}
	return nil
}

// An agent that couldn't be polled keeps its days open, without holding
// up the others'.
func TestFailedPollKeepsItsDaysOpen(t *testing.T) {
	root := t.TempDir()
	old := time.Now().AddDate(0, 0, -5)
	path := filepath.Join(root, "old.jsonl")
	os.WriteFile(path, []byte(assistant("old", old, 10)), 0o600)
	os.Chtimes(path, old, old)
	roots := []source.Root{{Source: usage.ClaudeCode, Dir: root}}
	hist := filepath.Join(t.TempDir(), "history.json")
	run := func(p *flaky) *Monitor {
		m := open(t, hist, roots, map[usage.Source]source.Poller{cursor: p})
		m.Seed(time.Now())
		m.CloseHistory(time.Now())
		return m
	}
	run(&flaky{fail: true, at: old})
	m := open(t, hist, roots, map[usage.Source]source.Poller{cursor: &flaky{at: old}})
	if n := m.Seed(time.Now()); n != 0 {
		t.Fatalf("Claude Code's log was read again (%d files)", n)
	}
	if n := requests(m); n != 3 {
		t.Fatalf("after the poll worked: %d requests, want 3", n)
	}
	m.CloseHistory(time.Now())
	// sealed now: the next start asks for today only and counts nothing twice
	p := &flaky{at: old}
	if n := requests(run(p)); n != 3 || p.from.Before(time.Now().AddDate(0, 0, -1)) {
		t.Fatalf("sealed: %d requests, read from %v", n, p.from)
	}
}

// What a poll did read before it failed is kept: by the next start the
// agent may have pruned it.
func TestPartOfAFailedPollIsKept(t *testing.T) {
	hist := filepath.Join(t.TempDir(), "history.json")
	at := time.Now().AddDate(0, 0, -5)
	for start, p := range []*flaky{{fail: true, part: true, at: at}, {fail: true, at: at}} {
		m := open(t, hist, nil, map[usage.Source]source.Poller{cursor: p})
		m.Seed(time.Now())
		if n := requests(m); n != 1 {
			t.Fatalf("start %d: %d requests, want 1", start+1, n)
		}
		m.CloseHistory(time.Now())
	}
}
