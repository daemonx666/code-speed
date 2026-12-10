package monitor

import (
	"io/fs"
	"testing"

	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestCollectionReadRecoveryKeepsOtherFailures(t *testing.T) {
	m := &Monitor{}
	src := usage.Source("test")
	first := &pollObservation{}
	first.CollectionRead("/a.db", fs.ErrPermission)
	first.CollectionRead("/b.db", source.ErrUnsupportedCollection)
	m.recordPoll(src, first, nil)
	if st := m.CollectionStatuses()[src]; st.SuccessMs != 0 || st.Failure != "permission" || st.Path != "/a.db" {
		t.Fatalf("first read: %+v", st)
	}

	later := &pollObservation{}
	later.CollectionRead("/a.db", nil)
	m.recordPoll(src, later, nil)
	if st := m.CollectionStatuses()[src]; st.SuccessMs == 0 || st.Failure != "unsupported" || st.Path != "/b.db" {
		t.Fatalf("after one path recovers: %+v", st)
	}
	later.CollectionRead("/b.db", nil)
	m.recordPoll(src, later, nil)
	if st := m.CollectionStatuses()[src]; st.SuccessMs == 0 || st.Failure != "" {
		t.Fatalf("after recovery: %+v", st)
	}
}
