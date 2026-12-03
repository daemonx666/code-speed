package pricing

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// bumped is the bundled table at version v, dated updated.
func bumped(v int, updated string) []byte {
	b := bytes.Replace(bundledJSON, []byte(`"version": `+strconv.Itoa(Bundled.Version)+`,`), []byte(`"version": `+strconv.Itoa(v)+`,`), 1)
	return bytes.Replace(b, []byte(`"updated": `+strconv.Quote(Bundled.Updated)), []byte(`"updated": `+strconv.Quote(updated)), 1)
}

func TestSyncKeepsOnlyNewerVerifiedTables(t *testing.T) {
	now, err := time.Parse(time.DateOnly, Bundled.Updated)
	if err != nil {
		t.Fatal(err)
	}
	version := Bundled.Version + 1
	body, etag := bumped(version, Bundled.Updated), `"new"`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write(body)
	}))
	defer srv.Close()
	old := SyncURLs
	defer func() { SyncURLs = old }()
	SyncURLs = []string{srv.URL}

	s := Synced{Dir: t.TempDir()}
	if s.Current(now) != Bundled {
		t.Fatal("no download: the bundled table")
	}
	changed, err := s.Sync(t.Context(), srv.Client(), now)
	if err != nil || !changed || s.Current(now).Version != version || s.State().Version != version {
		t.Fatalf("first sync: %v %v %+v", changed, err, s.State())
	}
	// the server says nothing changed
	if changed, err := s.Sync(t.Context(), srv.Client(), now); err != nil || changed {
		t.Fatalf("304: %v %v", changed, err)
	}

	// a table dated in the future, one whose tests fail, or the bundled version is
	// never taken
	for name, b := range map[string][]byte{
		"future":  bumped(version+1, now.AddDate(0, 0, 3).Format(time.DateOnly)),
		"tests":   bytes.Replace(bumped(version+1, Bundled.Updated), []byte(`"expect": "claude-opus-5-5"`), []byte(`"expect": "nope"`), 1),
		"bundled": bumped(Bundled.Version, Bundled.Updated),
	} {
		body, etag = b, `"`+name+`"`
		changed, err := s.Sync(t.Context(), srv.Client(), now)
		if changed || s.Current(now).Version != version {
			t.Fatalf("%s: changed %v, now v%d", name, changed, s.Current(now).Version)
		}
		if name != "bundled" && err == nil {
			t.Fatalf("%s: no error", name)
		}
	}
	// a server that fails is reported
	SyncURLs = []string{srv.URL + "/missing", "http://127.0.0.1:1/x"}
	srv.Config.Handler = http.NotFoundHandler()
	if _, err := s.Sync(t.Context(), srv.Client(), now); err == nil || s.State().LastError == "" {
		t.Fatal("failure not reported")
	}
}
