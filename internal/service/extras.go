package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/daemonx666/code-speed/internal/alerts"
	"github.com/daemonx666/code-speed/internal/appdir"
	"github.com/daemonx666/code-speed/internal/autostart"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/plugin"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/status"
	"github.com/daemonx666/code-speed/internal/update"
)

var (
	alertsOnce sync.Once
	checker    *alerts.Checker
)

// Alerts is the notification checker, its state in appdir/alerts.json.
func (s *Service) Alerts() *alerts.Checker {
	alertsOnce.Do(func() { checker = alerts.New(filepath.Join(appdir.Dir(), "alerts.json")) })
	return checker
}

// applyAutostart turns starting at login on or off; it needs the app's
// own binary.
func (s *Service) applyAutostart(on bool) error {
	if !on {
		return autostart.Set(false, "")
	}
	if s.HelperPath == "" {
		return ErrNoHelper
	}
	return autostart.Set(true, s.HelperPath)
}

// Export writes a period's usage to the Downloads folder (or code-speed's
// own, without one) and returns the file's path.
func (s *Service) Export(period, format string) (string, error) {
	rows := s.Monitor().Engine.Export(time.Now().UnixMilli(), period)
	dir := downloads()
	ext := "csv"
	if format == "json" {
		ext = "json"
	}
	path := filepath.Join(dir, fmt.Sprintf("code-speed-%s-%s.%s", period, time.Now().Format("2006-01-02-150405"), ext))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if ext == "json" {
		err = engine.WriteJSON(f, rows)
	} else {
		err = engine.WriteCSV(f, rows)
	}
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.lastExport = path
	s.mu.Unlock()
	return path, nil
}

// ErrShareName: a picture's name is not one code-speed gives.
var ErrShareName = errors.New("not a name code-speed saves pictures under")

// shareName: "code-speed-2026", "code-speed-card", "code-speed-activity-2026-12-11".
var shareName = regexp.MustCompile(`^code-speed-(\d{4}|card|activity-\d{4}-\d{2}-\d{2})$`)

// SaveShare writes a picture to the Downloads folder (else code-speed's
// own) as name.kind, never over a file: name-2, name-3… when it exists.
func (s *Service) SaveShare(name, kind string, data []byte) (string, error) {
	if !shareName.MatchString(name) || (kind != "png" && kind != "svg") {
		return "", ErrShareName
	}
	path, err := saveNew(downloads(), name, kind, data)
	if err == nil {
		s.mu.Lock()
		s.lastExport = path
		s.mu.Unlock()
	}
	return path, err
}

// saveNew writes data to dir/name.ext, or name-2.ext, name-3.ext… the
// first that does not exist.
func saveNew(dir, name, ext string, data []byte) (string, error) {
	for i := 1; i < 1000; i++ {
		base := name
		if i > 1 {
			base = fmt.Sprintf("%s-%d", name, i)
		}
		path := filepath.Join(dir, base+"."+ext)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			os.Remove(path)
			return "", err
		}
		return path, f.Close()
	}
	return "", fs.ErrExist
}

func downloads() string {
	home, _ := os.UserHomeDir()
	if d := filepath.Join(home, "Downloads"); isDir(d) {
		return d
	}
	os.MkdirAll(appdir.Dir(), 0o700)
	return appdir.Dir()
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Open shows one of code-speed's own places in the file manager or the
// browser. Only these targets: never a path or URL from the caller.
func (s *Service) Open(target string) error {
	var path string
	reveal := false
	switch target {
	case "data":
		path = appdir.Dir()
	case "plugins":
		path = plugin.Dir()
	case "export":
		s.mu.Lock()
		path, reveal = s.lastExport, true
		s.mu.Unlock()
	case "releases":
		return openURL(update.ReleasesURL)
	default:
		// a provider's status page, from the fixed list
		if id, ok := strings.CutPrefix(target, "status:"); ok {
			if p, ok := status.Lookup(id); ok {
				return openURL(p.Page)
			}
		}
		if u, ok := strings.CutPrefix(target, "incident:"); ok && s.IncidentLink(u) {
			return openURL(u)
		}
		return fmt.Errorf("nothing to open: %q", target)
	}
	if path == "" {
		return fmt.Errorf("nothing exported yet")
	}
	if !reveal {
		os.MkdirAll(path, 0o700)
	}
	switch runtime.GOOS {
	case "darwin":
		if reveal {
			return exec.Command("open", "-R", path).Start()
		}
		return exec.Command("open", path).Start()
	case "windows":
		if reveal {
			return exec.Command("explorer", "/select,", path).Start()
		}
		return exec.Command("explorer", path).Start()
	}
	if reveal {
		path = filepath.Dir(path)
	}
	return exec.Command("xdg-open", path).Start()
}

// Reveal shows path in Finder, Explorer or the file manager: a folder
// opened, a file selected in its folder.
func Reveal(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		switch runtime.GOOS {
		case "darwin":
			return exec.Command("open", path).Start()
		case "windows":
			return exec.Command("explorer", path).Start()
		}
		return exec.Command("xdg-open", path).Start()
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-R", path).Start()
	case "windows":
		return exec.Command("explorer", "/select,", path).Start()
	}
	return exec.Command("xdg-open", filepath.Dir(path)).Start()
}

func openURL(u string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", u).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	}
	return exec.Command("xdg-open", u).Start()
}

// CustomPrices is custom-prices.json as it is now (empty when none).
func (s *Service) CustomPrices() (*pricing.Custom, error) {
	c, err := pricing.LoadCustom(appdir.CustomPrices())
	if c == nil && err == nil {
		c = &pricing.Custom{}
	}
	return c, err
}

// SaveCustomPrices checks custom prices, writes them and reloads.
func (s *Service) SaveCustomPrices(c *pricing.Custom) error {
	s.pricesMu.Lock()
	defer s.pricesMu.Unlock()
	return s.saveCustomPrices(c)
}

func (s *Service) saveCustomPrices(c *pricing.Custom) error {
	if _, err := synced().Current(time.Now()).With(c); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := appdir.CustomPrices() + ".tmp"
	os.MkdirAll(appdir.Dir(), 0o700)
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if _, err := pricing.LoadCustom(tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, appdir.CustomPrices()); err != nil {
		return err
	}
	s.Reload()
	return nil
}

// CheckUpdate asks GitHub for the newest release, when the user allowed
// it, and keeps the answer for Settings.
func (s *Service) CheckUpdate(ctx context.Context) {
	if !s.Settings().UpdateCheck {
		return
	}
	r, err := update.Latest(ctx, s.Version)
	s.mu.Lock()
	if err != nil {
		s.updateErr = err.Error()
		s.mu.Unlock()
		return
	}
	s.latest, s.updateErr = &r, ""
	s.mu.Unlock()
	s.autoInstall(ctx)
}

// Update is the last answer of CheckUpdate.
func (s *Service) Update() (*update.Release, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest, s.updateErr
}
