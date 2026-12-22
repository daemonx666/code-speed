package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"time"

	"github.com/daemonx666/code-speed/internal/appdir"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/monitor"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

const ArchiveBundleLimit = 64 << 20

var ErrArchiveLoading = errors.New("usage archive is still loading")

type archivePreferences struct {
	Language, MenuBar, Theme, Numbers string
	MenuQuotaSource                   usage.Source
	Alerts                            settings.Alerts
	Budget                            settings.Budget
	Currency                          settings.Currency
	Archive                           settings.ArchiveSchedule
	Subscriptions                     map[usage.Source]float64
	Order, Hidden                     []usage.Source
}

func preferencesOf(s settings.Settings) archivePreferences {
	archive := s.Archive
	// Retention is a local deletion policy and is configured on this device.
	archive.RetentionMonths = 0
	return archivePreferences{
		Language: s.Language, MenuBar: s.MenuBar, Theme: s.Theme, Numbers: s.Numbers,
		MenuQuotaSource: s.MenuQuotaSource, Alerts: s.Alerts, Budget: s.Budget, Currency: s.Currency, Archive: archive,
		Subscriptions: s.Subscriptions, Order: s.Order, Hidden: s.Hidden,
	}
}

func (p archivePreferences) apply(s settings.Settings) settings.Settings {
	s.Language, s.MenuBar, s.Theme, s.Numbers = p.Language, p.MenuBar, p.Theme, p.Numbers
	s.MenuQuotaSource = p.MenuQuotaSource
	s.Alerts, s.Budget, s.Currency = p.Alerts, p.Budget, p.Currency
	s.Archive.Off, s.Archive.Time = p.Archive.Off, p.Archive.Time
	s.Subscriptions, s.Order, s.Hidden = p.Subscriptions, p.Order, p.Hidden
	return s.Normalize()
}

type archiveBundle struct {
	Format      string              `json:"format"`
	Version     int                 `json:"version"`
	History     json.RawMessage     `json:"history"`
	Preferences *archivePreferences `json:"preferences"`
}

type ArchiveReview struct {
	ID          string                       `json:"id"`
	Entries     []engine.ArchiveRestoreEntry `json:"entries"`
	Preferences bool                         `json:"preferences"`
}

type pendingArchiveRestore struct {
	archiveReview ArchiveReview
	monitor       *monitor.Monitor
	plan          *engine.ArchiveRestorePlan
	preferences   *archivePreferences
	priorSettings archivePreferences
	expires       time.Time
}

func (s *Service) ArchiveNow() (monitor.ArchiveStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready.Load() {
		return monitor.ArchiveStatus{}, ErrArchiveLoading
	}
	if err := s.mon.ArchiveNow(time.Now()); err != nil {
		return monitor.ArchiveStatus{}, err
	}
	return s.mon.ArchiveStatus(), nil
}

func (s *Service) ExportArchive() (string, error) {
	s.mu.Lock()
	if !s.ready.Load() {
		s.mu.Unlock()
		return "", ErrArchiveLoading
	}
	m, prefs := s.mon, preferencesOf(s.settings)
	s.mu.Unlock()
	h, err := m.Engine.ExportArchive(time.Now())
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(archiveBundle{"code-speed-backup", 1, h, &prefs})
	if err != nil {
		return "", err
	}
	if len(data) > ArchiveBundleLimit {
		return "", errors.New("archive exceeds the maximum backup size")
	}
	file, err := os.CreateTemp(downloads(), "code-speed-backup-*.json")
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.lastExport = file.Name()
	s.mu.Unlock()
	return file.Name(), nil
}

func (s *Service) PreviewArchive(data []byte) (ArchiveReview, error) {
	var b archiveBundle
	if err := json.Unmarshal(data, &b); err != nil || b.Format != "code-speed-backup" || b.Version != 1 {
		return ArchiveReview{}, engine.ErrInvalidArchive
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready.Load() {
		return ArchiveReview{}, ErrArchiveLoading
	}
	plan, err := s.mon.Engine.PreviewArchiveRestore(b.History, time.Now())
	if err != nil {
		return ArchiveReview{}, err
	}
	prior := preferencesOf(s.settings)
	var prefs *archivePreferences
	if b.Preferences != nil {
		normalized := preferencesOf(b.Preferences.apply(s.settings))
		if !reflect.DeepEqual(prior, normalized) {
			prefs = &normalized
		}
	}
	review := ArchiveReview{rand.Text(), plan.Entries(), prefs != nil}
	s.archiveReview = &pendingArchiveRestore{review, s.mon, plan, prefs, prior, time.Now().Add(15 * time.Minute)}
	return review, nil
}

func (s *Service) ConfirmArchive(ctx context.Context, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.archiveReview
	if r == nil || r.archiveReview.ID != id || r.monitor != s.mon || r.plan == nil || time.Now().After(r.expires) {
		return "", engine.ErrStaleArchive
	}
	backup, err := s.mon.ApplyArchiveRestore(ctx, r.plan, time.Now())
	if err == nil {
		r.plan = nil
	}
	return backup, err
}

func (s *Service) ApplyArchivePreferences(id string) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	s.mu.Lock()
	r := s.archiveReview
	if r == nil || r.archiveReview.ID != id || r.preferences == nil || time.Now().After(r.expires) ||
		!reflect.DeepEqual(r.priorSettings, preferencesOf(s.settings)) {
		s.mu.Unlock()
		return engine.ErrStaleArchive
	}
	next := r.preferences.apply(s.settings)
	if err := next.Save(appdir.Settings()); err != nil {
		s.mu.Unlock()
		return err
	}
	s.settings = next
	s.mon.SetArchiveSchedule(!next.Archive.Off, next.Archive.Time)
	r.preferences = nil
	cb := s.OnSettings
	s.mu.Unlock()
	if cb != nil {
		cb(next)
	}
	return nil
}
