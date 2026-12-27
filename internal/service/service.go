// Package service runs code-speed: it holds the settings and the monitor,
// and restarts the monitor when the agents to read change. The app, the
// terminal commands and the panel's API all go through it.
package service

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/daemonx666/code-speed/internal/appdir"
	"github.com/daemonx666/code-speed/internal/claudebridge"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/icloudsync"
	"github.com/daemonx666/code-speed/internal/monitor"
	"github.com/daemonx666/code-speed/internal/plugin"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/update"
	"github.com/daemonx666/code-speed/internal/usage"
)

// Service is one running code-speed.
type Service struct {
	Version string

	mu                 sync.Mutex
	repriceMu          sync.Mutex
	pricesMu           sync.Mutex
	billsMu            sync.Mutex
	priceReview        *pendingPriceReview
	diagnosisMu        sync.Mutex
	diagnosis          pricingDiagnosisCache
	costDayMu          sync.Mutex
	costDay            costDayCache
	archiveReview      *pendingArchiveRestore
	archiveCleanup     *pendingArchiveCleanup
	sessionSearchIndex *sessionSearchIndex
	icloud             *icloudsync.Client
	icloudWake         chan struct{}
	icloudCancel       context.CancelFunc
	editMu             sync.Mutex // held through an EditSettings
	settings           settings.Settings
	mon                *monitor.Monitor
	cancel             context.CancelFunc
	ready              *atomic.Bool
	// SettingsError is why the settings file couldn't be read, if it couldn't
	SettingsError error
	// OnSettings is called after the settings change (the tray relabels)
	OnSettings func(settings.Settings)
	// Plugins are the user's plugins as last loaded, broken ones included
	Plugins []plugin.Loaded
	// PricesCount and PricesError describe custom-prices.json
	PricesCount int
	// PricesMults counts the multipliers, PricesMode is the cost mode set
	PricesMults int
	PricesMode  string
	PricesError error
	lastExport  string
	latest      *update.Release
	updateErr   string

	// Restart starts cmd (which waits for this process to quit and starts
	// the updated copy) and quits; nil where the app can't (InstallUpdate)
	Restart     func(cmd *exec.Cmd)
	installStep string
	installErr  string

	// HelperPath is the code-speed binary Claude Code's status line runs
	// (`code-speed statusline`); "" in builds that can't be one (devui)
	HelperPath string
}

// ErrNoHelper: this build can't serve as Claude Code's status line.
var ErrNoHelper = errors.New("this build of Code Speed can't be Claude Code's status line")

// applyBridge installs or removes the Claude Code status-line bridge.
func (s *Service) applyBridge(on bool) error {
	if !on {
		if claudebridge.Status() == claudebridge.StatusOff {
			return nil
		}
		return claudebridge.Uninstall()
	}
	if s.HelperPath == "" {
		return ErrNoHelper
	}
	return claudebridge.Install(s.HelperPath)
}

// RepairBridge points the status line at this binary again when the
// bridge is on (the app moved or was updated). Called at start.
func (s *Service) RepairBridge() error {
	if !s.Settings().ClaudeQuota || s.HelperPath == "" {
		return nil
	}
	if st := claudebridge.Status(); st == claudebridge.StatusReplaced || st == claudebridge.StatusUnreadable {
		return nil // the user's change wins; Settings shows it
	}
	return claudebridge.Install(s.HelperPath)
}

// New loads the settings and prepares a monitor; Start runs it.
func New(version string) *Service {
	s := &Service{Version: version, icloud: icloudsync.New(appdir.Dir()), icloudWake: make(chan struct{}, 1)}
	s.settings, s.SettingsError = settings.Load(appdir.Settings())
	s.Plugins = plugin.LoadAll()
	s.mon, s.ready = s.newMonitor(), &atomic.Bool{}
	return s
}

// prices is the price table (the bundled one, or a newer one synced)
// with the user's custom prices on top.
func (s *Service) prices() *pricing.Table {
	base := synced().Current(time.Now())
	c, err := pricing.LoadCustom(appdir.CustomPrices())
	s.PricesCount, s.PricesError = c.Count(), err
	s.PricesMults, s.PricesMode = c.MultiplierCount(), c.Mode()
	if err != nil {
		return base
	}
	t, err := base.With(c)
	if err != nil {
		s.PricesError = err
		return base
	}
	return t
}

func (s *Service) newMonitor() *monitor.Monitor {
	s.sessionSearchIndex = nil
	st := s.settings
	source.SetExtra(extraOf(st))
	m := monitor.New(engine.New(s.prices(), time.Local), func(src usage.Source) bool { return st.Enabled(src) })
	m.LoadHistory(appdir.History())
	m.SetArchiveSchedule(!st.Archive.Off, st.Archive.Time)
	m.SetArchiveRetention(st.Archive.RetentionMonths)
	return m
}

// Start reads the history behind the scenes and then follows the logs.
func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	m, ready := s.mon, s.ready
	go func() {
		m.SeedContext(ctx, time.Now())
		if ctx.Err() != nil {
			return // replaced or quitting; what is unread stays open
		}
		ready.Store(true)
		go m.FillOldDays(ctx)
		if settings.ICloudSupported() {
			go s.runICloud(ctx, m)
		}
		m.Run(ctx)
	}()
}

// SeedNow reads the history and returns when done: the terminal commands.
func (s *Service) SeedNow() {
	s.mu.Lock()
	m := s.mon
	s.mu.Unlock()
	m.Seed(time.Now())
	s.ready.Store(true)
}

// Stop stops following the logs and writes the history.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mon.CloseHistory(time.Now())
}

// Monitor is the monitor now running.
func (s *Service) Monitor() *monitor.Monitor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mon
}

// Ready reports whether the history has been read.
func (s *Service) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready.Load()
}

// Settings is the settings now.
func (s *Service) Settings() settings.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// ErrRepriceMonths indicates a requested window outside one to twelve months.
var (
	ErrRepriceMonths  = errors.New("history window must be between 1 and 12 months")
	ErrDiagnosisDates = errors.New("invalid diagnosis date range")
)

// PriceReview is the preview shown before applying a history update.
type PriceReview struct {
	engine.RepricePreview
	ID            string `json:"id,omitempty"`
	PricesVersion int    `json:"pricesVersion"`
	PricesUpdated string `json:"pricesUpdated"`
}

// pendingPriceReview is protected by repriceMu.
type pendingPriceReview struct {
	id      string
	monitor *monitor.Monitor
	plan    *engine.RepricePlan
}

// PreviewReprice diagnoses unpriced usage and prepares an optional archive
// update using the current price table.
func (s *Service) PreviewReprice(ctx context.Context, months int, diagnosis engine.DiagnosisRange) (PriceReview, error) {
	if months < 1 || months > 12 {
		return PriceReview{}, ErrRepriceMonths
	}
	now := time.Now()
	if diagnosis != (engine.DiagnosisRange{}) && !validDiagnosisDates(diagnosis, now) {
		return PriceReview{}, ErrDiagnosisDates
	}
	if !s.repriceMu.TryLock() {
		return PriceReview{}, errors.New("history repricing is already running")
	}
	defer s.repriceMu.Unlock()
	s.priceReview = nil

	s.mu.Lock()
	m, ready := s.mon, s.ready.Load()
	s.mu.Unlock()
	if !ready {
		return PriceReview{}, errors.New("history is still loading")
	}
	replay, since, sources := m.Engine.HistoryReplay(now, months)
	if len(sources) != 0 {
		if err := m.ReplayHistory(ctx, replay, sources, since, now); err != nil {
			return PriceReview{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mon != m {
		return PriceReview{}, engine.ErrStaleReprice
	}
	plan := m.Engine.PreviewReprice(replay, since, now, diagnosis)
	table := m.Engine.Prices()
	result := PriceReview{
		RepricePreview: plan.Preview, PricesVersion: table.Version, PricesUpdated: table.Updated,
	}
	for i := range result.Unpriced {
		issue := &result.Unpriced[i]
		issue.CanBind = issue.Reason != "priced_now" && issue.Reason != pricing.ReasonNoPublicRate &&
			table.CanBind(usage.Response{Source: issue.Source, Model: issue.Model})
	}
	if plan.Preview.Changed != 0 {
		result.ID = rand.Text()
		s.priceReview = &pendingPriceReview{result.ID, m, plan}
	}
	return result, nil
}

// ConfirmReprice applies the most recent preview once, using the exact
// amounts the user reviewed.
func (s *Service) ConfirmReprice(ctx context.Context, id string) (engine.RepriceResult, error) {
	if !s.repriceMu.TryLock() {
		return engine.RepriceResult{}, errors.New("history repricing is already running")
	}
	defer s.repriceMu.Unlock()
	review := s.priceReview
	if review == nil || review.id != id {
		return engine.RepriceResult{}, engine.ErrStaleReprice
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mon != review.monitor {
		s.priceReview = nil
		return engine.RepriceResult{}, engine.ErrStaleReprice
	}
	result, err := review.monitor.SaveRepricedHistory(ctx, review.plan)
	if err == nil || errors.Is(err, engine.ErrStaleReprice) {
		s.priceReview = nil
	}
	return result, err
}

// Reload reads the plugins and custom prices again and restarts the
// monitor with them. Responses already in the history file keep the price
// they had.
func (s *Service) Reload() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mon.CloseHistory(time.Now())
	s.Plugins = plugin.LoadAll()
	s.mon, s.ready = s.newMonitor(), &atomic.Bool{}
	running := s.cancel != nil
	s.mu.Unlock()
	if running {
		s.Start()
	}
}

// EditSettings changes the settings as they are now. The panel, the tray,
// the shortcuts and the orb all save settings: each must change only its
// own fields, never put back a copy it read earlier.
func (s *Service) EditSettings(change func(*settings.Settings) error) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	st := s.Settings()
	if err := change(&st); err != nil {
		return err
	}
	return s.UpdateSettings(st)
}

// UpdateSettings saves new settings and applies them. Turning an agent on
// or off restarts the monitor, which rereads the days the history file
// doesn't hold.
func (s *Service) UpdateSettings(n settings.Settings) error {
	n = n.Normalize()
	if err := n.Check(); err != nil {
		return err
	}
	if n.ClaudeQuota != s.Settings().ClaudeQuota {
		if err := s.applyBridge(n.ClaudeQuota); err != nil {
			return err
		}
	}
	if n.LaunchAtLogin != s.Settings().LaunchAtLogin {
		if err := s.applyAutostart(n.LaunchAtLogin); err != nil {
			return err
		}
	}
	if err := n.Save(appdir.Settings()); err != nil {
		return err
	}
	s.mu.Lock()
	moved := placesChanged(n, s.settings)
	var before source.Extra
	if moved {
		before = extraOf(s.settings)
	}
	restart := moved || !maps.Equal(n.Sources, s.settings.Sources)
	archiveChanged := n.Archive != s.settings.Archive
	icloudChanged := n.ICloudSync != s.settings.ICloudSync
	if icloudChanged && s.icloudCancel != nil {
		s.icloudCancel()
	}
	s.settings = n
	running := s.cancel != nil
	if restart {
		if s.cancel != nil {
			s.cancel()
		}
		s.mon.CloseHistory(time.Now())
		s.mon, s.ready = s.newMonitor(), &atomic.Bool{}
		if moved {
			for _, src := range movedSources(n, before, extraOf(n)) {
				s.mon.Engine.Forget(src)
			}
		}
	} else if archiveChanged {
		s.mon.SetArchiveSchedule(!n.Archive.Off, n.Archive.Time)
		s.mon.SetArchiveRetention(n.Archive.RetentionMonths)
	}
	cb := s.OnSettings
	s.mu.Unlock()
	if restart && running {
		s.Start()
	}
	if icloudChanged && n.ICloudSync {
		s.signalICloud()
	}
	if cb != nil {
		cb(n)
	}
	return nil
}
