// Package icloudsync exchanges numeric usage snapshots via Apple's iCloud
// Drive folder. It has no dependency on transcripts, credentials or archives.
package icloudsync

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
)

const (
	deviceIDFile = "icloud-device-id"
	cacheFile    = "icloud-usage-cache-v1.json"
	cloudFolder  = "Code Speed/sync-v1/devices"
	maxDevices   = 64
	maxDays      = 36_600
	maxValue     = 1_000_000_000_000
	maxSnapshot  = 8 << 20
	maxCache     = 128 << 20
)

type deviceFile struct {
	Version   int                `json:"version"`
	DeviceID  string             `json:"deviceID"`
	UpdatedMs int64              `json:"updatedMs"`
	Days      []engine.DeviceDay `json:"days"`
}

type Device struct {
	ID        string `json:"id"`
	Local     bool   `json:"local"`
	UpdatedMs int64  `json:"updatedMs"`
	engine.DeviceTotals
}

type View struct {
	Supported bool                `json:"supported"`
	Enabled   bool                `json:"enabled"`
	LastOKMs  int64               `json:"lastOKMs,omitzero"`
	Problem   string              `json:"problem,omitempty"`
	Totals    engine.DeviceTotals `json:"totals"`
	Devices   []Device            `json:"devices"`
}

type state struct {
	local    deviceFile
	remotes  map[string]deviceFile
	lastOKMs int64
	problem  string
}

// Client serializes sync passes. Readers can display the last good snapshots
// while macOS makes a pending file available.
type Client struct {
	mu       sync.Mutex
	state    atomic.Pointer[state]
	stateDir string
	driveDir func() (string, error)

	id         string
	published  deviceFile
	cacheDirty bool
}

func New(stateDir string) *Client {
	c := &Client{stateDir: stateDir, driveDir: driveDirectory}
	c.state.Store(&state{})
	return c
}

func driveDirectory() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("iCloud Drive sync requires macOS")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"), nil
}

func (c *Client) View(from, to string) View {
	s := c.state.Load()
	out := View{LastOKMs: s.lastOKMs, Problem: s.problem, Devices: []Device{}}
	add := func(f deviceFile, local bool) {
		var d Device
		d.ID, d.Local, d.UpdatedMs = f.DeviceID, local, f.UpdatedMs
		for _, day := range f.Days {
			if day.Date >= from && (to == "" || day.Date <= to) {
				d.DeviceTotals.Add(day.DeviceTotals)
			}
		}
		out.Totals.Add(d.DeviceTotals)
		out.Devices = append(out.Devices, d)
	}
	if s.local.DeviceID != "" {
		add(s.local, true)
	}
	for _, remote := range s.remotes {
		add(remote, false)
	}
	slices.SortFunc(out.Devices, func(a, b Device) int {
		switch {
		case a.Local:
			return -1
		case b.Local:
			return 1
		default:
			return cmp.Compare(a.ID, b.ID)
		}
	})
	return out
}

// Sync publishes this device once and updates the latest snapshot for each
// peer. A missing, older or invalid file never evicts a previously read peer.
func (c *Client) Sync(ctx context.Context, days []engine.DeviceDay, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	next := *c.state.Load()
	var err error
	if c.id == "" {
		c.id, err = localID(c.stateDir)
		if err != nil {
			next.problem = "local"
			c.state.Store(&next)
			return
		}
	}
	if next.remotes == nil {
		next.remotes = loadCache(c.stateDir, c.id, now)
	}
	next.local = deviceFile{Version: 1, DeviceID: c.id, UpdatedMs: now.UnixMilli(), Days: slices.Clone(days)}
	next.problem = c.exchange(ctx, &next, now)
	if ctx.Err() != nil {
		return
	}
	if next.problem == "" {
		next.lastOKMs = now.UnixMilli()
	}
	c.state.Store(&next)
}

func (c *Client) exchange(ctx context.Context, next *state, now time.Time) string {
	drive, err := c.driveDir()
	if err != nil || ctx.Err() != nil {
		return "drive"
	}
	root, err := os.OpenRoot(drive)
	if err != nil {
		return "drive"
	}
	defer root.Close()
	if ctx.Err() != nil {
		return "drive"
	}
	if err := root.MkdirAll(cloudFolder, 0o700); err != nil {
		return "write"
	}
	dir, err := root.OpenRoot(cloudFolder)
	if err != nil {
		return "drive"
	}
	defer dir.Close()

	problem := ""
	name := c.id + ".json"
	// Inspect our canonical file on each pass so sync also heals a dropped
	// local cloud copy and avoids rewriting unchanged totals on a restart.
	own, ownErr := readDevice(dir, name, now)
	if ownErr != nil || !slices.Equal(own.Days, next.local.Days) {
		previousWrite := max(own.UpdatedMs, c.published.UpdatedMs)
		next.local.UpdatedMs = max(next.local.UpdatedMs, previousWrite+1)
		if validDevice(next.local, now) && writeJSON(ctx, dir, name, next.local, maxSnapshot) == nil {
			c.published = next.local
		} else {
			problem = "write"
		}
	} else {
		c.published = own
	}
	if c.published.DeviceID != "" {
		next.local.UpdatedMs = c.published.UpdatedMs
	}

	files, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return cmp.Or(problem, "read")
	}
	peers := maps.Clone(next.remotes)
	seen := map[string]bool{}
	partial, changed := false, false
	for _, item := range files {
		if ctx.Err() != nil {
			return problem
		}
		id, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok || !validID(id) || id == c.id || !item.Type().IsRegular() {
			continue
		}
		seen[id] = true
		previous, exists := peers[id]
		if !exists && len(peers) >= maxDevices-1 {
			partial = true
			continue
		}
		f, err := readDevice(dir, item.Name(), now)
		if err != nil {
			partial = true
			continue
		}
		if !exists || f.UpdatedMs > previous.UpdatedMs {
			peers[id] = f
			changed = true
		}
	}
	for id := range peers {
		partial = partial || !seen[id]
	}
	next.remotes = peers
	c.cacheDirty = c.cacheDirty || changed
	if c.cacheDirty {
		local, err := os.OpenRoot(c.stateDir)
		if err != nil {
			return cmp.Or(problem, "local")
		}
		defer local.Close()
		if err := writeJSON(ctx, local, cacheFile, peers, maxCache); err != nil {
			return cmp.Or(problem, "local")
		}
		c.cacheDirty = false
	}
	if partial {
		return cmp.Or(problem, "partial")
	}
	return problem
}

func validID(id string) bool {
	if len(id) != 32 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func localID(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, deviceIDFile)
	data, err := os.ReadFile(path)
	if err == nil {
		id := string(data)
		if !validID(id) {
			return "", errors.New("invalid local device ID")
		}
		return id, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var random [16]byte
	rand.Read(random[:])
	id := hex.EncodeToString(random[:])
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := writeBytes(context.Background(), root, deviceIDFile, []byte(id)); err != nil {
		return "", err
	}
	return id, nil
}

func readDevice(dir *os.Root, name string, now time.Time) (deviceFile, error) {
	var f deviceFile
	id, _ := strings.CutSuffix(name, ".json")
	if err := readJSON(dir, name, &f, maxSnapshot); err != nil {
		return deviceFile{}, err
	}
	if f.DeviceID != id || !validDevice(f, now) {
		return deviceFile{}, errors.New("invalid device snapshot")
	}
	return f, nil
}

func validDevice(f deviceFile, now time.Time) bool {
	if f.Version != 1 || !validID(f.DeviceID) || f.UpdatedMs <= 0 ||
		f.UpdatedMs > now.Add(24*time.Hour).UnixMilli() || f.Days == nil || len(f.Days) > maxDays {
		return false
	}
	last := ""
	for _, d := range f.Days {
		if d.Date <= last {
			return false
		}
		if parsed, err := time.Parse(time.DateOnly, d.Date); err != nil || parsed.Format(time.DateOnly) != d.Date {
			return false
		}
		for _, v := range []int64{d.Requests, d.Input, d.CachedInput, d.Output, d.CostMicro, d.Unpriced} {
			if v < 0 || v > maxValue {
				return false
			}
		}
		if d.CachedInput > d.Input || d.Unpriced > d.Requests {
			return false
		}
		last = d.Date
	}
	return true
}

func loadCache(dir, id string, now time.Time) map[string]deviceFile {
	peers := map[string]deviceFile{}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return peers
	}
	defer root.Close()
	var cache map[string]deviceFile
	if readJSON(root, cacheFile, &cache, maxCache) != nil {
		return peers
	}
	for key, f := range cache {
		if key != id && key == f.DeviceID && validDevice(f, now) && len(peers) < maxDevices-1 {
			peers[key] = f
		}
	}
	return peers
}

func readJSON(dir *os.Root, name string, dst any, maxSize int64) error {
	info, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return errors.New("invalid snapshot file")
	}
	f, err := dir.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > maxSize {
		return errors.New("snapshot file too large")
	}
	return json.Unmarshal(data, dst)
}

func writeJSON(ctx context.Context, dir *os.Root, name string, value any, maxSize int) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > maxSize {
		return errors.New("snapshot file too large")
	}
	return writeBytes(ctx, dir, name, data)
}

func writeBytes(ctx context.Context, dir *os.Root, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	temp := name + "." + rand.Text() + ".tmp"
	f, err := dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer dir.Remove(temp) // this operation's own temporary file only
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return dir.Rename(temp, name)
}
