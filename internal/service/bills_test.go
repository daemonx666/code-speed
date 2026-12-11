package service

import (
	"errors"
	"os"
	"testing"

	"github.com/daemonx666/code-speed/internal/engine"
)

func TestBillFilesRoundTrip(t *testing.T) {
	t.Setenv("CODE_SPEED_HOME", t.TempDir())
	s := &Service{}
	if _, err := s.ImportBill("x.csv", []byte("when,what\n1,2\n")); !errors.Is(err, engine.ErrBillFormat) {
		t.Fatalf("unsupported bill: %v", err)
	}
	if _, err := os.Stat(billsDir()); err == nil {
		if list := s.Bills(); len(list) != 0 {
			t.Fatalf("an unsupported bill was kept: %v", list)
		}
	}
	// keep the files without a running engine: import writes before it reconciles
	data := []byte("date,model,cost\n2026-11-01,claude-sonnet-4-5,1\n")
	s.billsMu.Lock()
	os.MkdirAll(billsDir(), 0o700)
	info := BillInfo{ID: "0123456789abcdef", Name: "../../evil.csv", From: "2026-11-01", To: "2026-11-01"}
	os.WriteFile(billPath(info.ID), data, 0o600)
	writeBills([]BillInfo{info})
	s.billsMu.Unlock()
	if list := s.Bills(); len(list) != 1 || list[0].ID != info.ID {
		t.Fatalf("bills %v", list)
	}
	if err := s.DeleteBill("../settings"); !errors.Is(err, ErrNoBill) {
		t.Errorf("a path as an id: %v", err)
	}
	if err := s.DeleteBill(info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(billPath(info.ID)); !os.IsNotExist(err) || len(s.Bills()) != 0 {
		t.Errorf("deleted bill still there: %v %v", err, s.Bills())
	}
	if got := billName("/tmp/a/b/anthropic.csv"); got != "anthropic.csv" {
		t.Errorf("name %q", got)
	}
}
