package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/appdir"
	"github.com/daemonx666/code-speed/internal/engine"
)

// BillLimit is the largest bill CSV accepted.
const BillLimit = 8 << 20

// BillInfo is an imported bill: the file as the user named it and the
// days it covers. The CSV itself is kept beside the index, unchanged.
type BillInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	From       string `json:"from"`
	To         string `json:"to"`
	ImportedMs int64  `json:"importedMs"`
}

// BillReport is a bill with its reconciliation against local usage.
type BillReport struct {
	Bill BillInfo `json:"bill"`
	engine.Reconciliation
}

func billsDir() string          { return filepath.Join(appdir.Dir(), "bills") }
func billsIndex() string        { return filepath.Join(billsDir(), "bills.json") }
func billPath(id string) string { return filepath.Join(billsDir(), id+".csv") }

func validBillID(id string) bool {
	if len(id) != 16 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// Bills lists the imported bills, newest first.
func (s *Service) Bills() []BillInfo {
	s.billsMu.Lock()
	defer s.billsMu.Unlock()
	return readBills()
}

func readBills() []BillInfo {
	var out []BillInfo
	b, err := os.ReadFile(billsIndex())
	if err != nil || json.Unmarshal(b, &out) != nil {
		return []BillInfo{}
	}
	return out
}

func writeBills(list []BillInfo) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := billsIndex() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, billsIndex())
}

// ImportBill checks a bill CSV, keeps it, and reconciles it. A file the
// parser can't read is refused and not kept; the same file again replaces
// its earlier import.
func (s *Service) ImportBill(name string, data []byte) (BillReport, error) {
	bill, err := engine.ParseBill(bytes.NewReader(data))
	if err != nil {
		return BillReport{}, err
	}
	sum := sha256.Sum256(data)
	info := BillInfo{ID: hex.EncodeToString(sum[:8]), Name: billName(name), From: bill.From, To: bill.To,
		ImportedMs: time.Now().UnixMilli()}

	s.billsMu.Lock()
	defer s.billsMu.Unlock()
	if err := os.MkdirAll(billsDir(), 0o700); err != nil {
		return BillReport{}, err
	}
	if err := os.WriteFile(billPath(info.ID), data, 0o600); err != nil {
		return BillReport{}, err
	}
	list := slices.DeleteFunc(readBills(), func(b BillInfo) bool { return b.ID == info.ID })
	list = append([]BillInfo{info}, list...)
	if err := writeBills(list); err != nil {
		return BillReport{}, err
	}
	return BillReport{Bill: info, Reconciliation: s.Monitor().Engine.Reconcile(bill)}, nil
}

func billName(name string) string {
	name = strings.TrimSpace(filepath.Base(name))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "bill.csv"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[:120])
	}
	return name
}

// ErrNoBill is an id no imported bill has.
var ErrNoBill = errors.New("no such bill")

// Bill reconciles an imported bill against local usage as it is now.
func (s *Service) Bill(id string) (BillReport, error) {
	if !validBillID(id) {
		return BillReport{}, ErrNoBill
	}
	s.billsMu.Lock()
	i := slices.IndexFunc(readBills(), func(b BillInfo) bool { return b.ID == id })
	var info BillInfo
	if i >= 0 {
		info = readBills()[i]
	}
	data, err := os.ReadFile(billPath(id))
	s.billsMu.Unlock()
	if i < 0 || err != nil {
		return BillReport{}, ErrNoBill
	}
	bill, err := engine.ParseBill(bytes.NewReader(data))
	if err != nil {
		return BillReport{}, fmt.Errorf("%s: %w", info.Name, err)
	}
	return BillReport{Bill: info, Reconciliation: s.Monitor().Engine.Reconcile(bill)}, nil
}

// DeleteBill forgets an imported bill and its file. Usage data is never
// changed by a bill, so there is nothing else to undo.
func (s *Service) DeleteBill(id string) error {
	if !validBillID(id) {
		return ErrNoBill
	}
	s.billsMu.Lock()
	defer s.billsMu.Unlock()
	list := readBills()
	n := len(list)
	list = slices.DeleteFunc(list, func(b BillInfo) bool { return b.ID == id })
	if len(list) == n {
		return ErrNoBill
	}
	if err := writeBills(list); err != nil {
		return err
	}
	if err := os.Remove(billPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
