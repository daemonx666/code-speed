package monitor

import (
	"errors"
	"io/fs"
	"time"

	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

// CollectionStatus describes the current monitor's last successful read and
// a failure still present in a file, its discovery walk, or a poller.
type CollectionStatus struct {
	SuccessMs int64  `json:"successMs,omitzero"`
	Failure   string `json:"failure,omitempty"`
	Path      string `json:"failurePath,omitempty"`
}

type failureKey struct{ stage, path string }

type collectionState struct {
	successMs int64
	failures  map[failureKey]CollectionStatus
}

func (m *Monitor) recordCollection(src usage.Source, stage, path string, success bool, err error) {
	m.collectionMu.Lock()
	defer m.collectionMu.Unlock()
	if m.collection == nil {
		m.collection = make(map[usage.Source]*collectionState)
	}
	s := m.collection[src]
	if s == nil {
		s = &collectionState{failures: make(map[failureKey]CollectionStatus)}
		m.collection[src] = s
	}
	key := failureKey{stage, path}
	if stage == "poll" {
		key.path = ""
	}
	if success {
		s.successMs = time.Now().UnixMilli()
	}
	if err == nil {
		delete(s.failures, key)
		return
	}
	reason := stage
	switch {
	case errors.Is(err, fs.ErrPermission):
		reason = "permission"
	case errors.Is(err, fs.ErrNotExist):
		reason = "missing"
	case errors.Is(err, source.ErrUnsupportedCollection):
		reason = "unsupported"
	case stage == "pollRead":
		reason = "read"
	}
	s.failures[key] = CollectionStatus{Failure: reason, Path: path}
}

func (m *Monitor) recordScan(root source.Root, err error) {
	m.recordCollection(root.Source, "scan", root.Dir, false, err)
}

func (m *Monitor) readTail(t *source.Tail, changed bool) {
	mod, size := t.ModTime, t.Size
	err := t.Read(m.dedup, m.Engine)
	if err == nil {
		m.Engine.Agent(t.Parser.State())
	} else if errors.Is(err, fs.ErrNotExist) {
		// Rotated/deleted logs are expected; archived usage is still available.
		err = nil
		changed = false
	}
	m.recordCollection(t.Source, "read", t.Path, changed || !t.ModTime.Equal(mod) || t.Size != size, err)
}

type pollObservation struct {
	source.Sink
	observed bool
	usage    bool // some replies came
	reads    map[string]error
}

func (p *pollObservation) Response(r usage.Response) {
	p.observed, p.usage = true, true
	p.Sink.Response(r)
}

func (p *pollObservation) Agent(a usage.AgentState) {
	p.observed = p.observed || a.Agent != ""
	p.Sink.Agent(a)
}

func (p *pollObservation) Quota(q usage.Quota) {
	p.observed = true
	p.Sink.Quota(q)
}

func (p *pollObservation) CollectionRead(path string, err error) {
	if p.reads == nil {
		p.reads = make(map[string]error)
	}
	p.reads[path] = err
}

func (m *Monitor) recordPoll(src usage.Source, result *pollObservation, err error) {
	for path, readErr := range result.reads {
		m.recordCollection(src, "pollRead", path, readErr == nil, readErr)
	}
	// Providers and command plugins may return sensitive server responses.
	m.recordCollection(src, "poll", "", result.observed, err)
}

// CollectionStatuses copies the observed status for each tool.
func (m *Monitor) CollectionStatuses() map[usage.Source]CollectionStatus {
	m.collectionMu.Lock()
	defer m.collectionMu.Unlock()
	out := make(map[usage.Source]CollectionStatus, len(m.collection))
	for src, state := range m.collection {
		v := CollectionStatus{SuccessMs: state.successMs}
		for _, failure := range state.failures {
			if v.Failure == "" || (failure.Path != "" && (v.Path == "" || failure.Path < v.Path)) {
				v.Failure, v.Path = failure.Failure, failure.Path
			}
		}
		out[src] = v
	}
	return out
}
