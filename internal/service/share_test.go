package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveNewNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	for i, want := range []string{"code-speed-2026.png", "code-speed-2026-2.png", "code-speed-2026-3.png"} {
		path, err := saveNew(dir, "code-speed-2026", "png", []byte{byte(i)})
		if err != nil || filepath.Base(path) != want {
			t.Fatalf("save %d: %s, %v", i, path, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "code-speed-2026.png")); len(b) != 1 || b[0] != 0 {
		t.Fatal("the first file changed")
	}
}

func TestSaveShareTakesOnlyItsOwnNames(t *testing.T) {
	s := &Service{}
	for _, bad := range [][2]string{{"../evil", "png"}, {"code-speed-2026/../x", "png"}, {"report", "svg"},
		{"code-speed-2026", "exe"}, {"code-speed-activity-2026-12", "svg"}} {
		if _, err := s.SaveShare(bad[0], bad[1], []byte("x")); err != ErrShareName {
			t.Errorf("%v: %v", bad, err)
		}
	}
	for _, good := range []string{"code-speed-2026", "code-speed-card", "code-speed-activity-2026-12-11"} {
		if !shareName.MatchString(good) {
			t.Errorf("%s refused", good)
		}
	}
}
