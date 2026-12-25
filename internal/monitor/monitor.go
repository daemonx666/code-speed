// Package monitor keeps the engine fed: it reads the history once at
// start, then follows the logs as the agents write them.
//
// It polls instead of using file-system events, the same on every OS: a
// stat of the few files changed in the last minutes each second, and a
// walk for new files every ten seconds.
package monitor

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

const (
	hotPoll     = time.Second
	discover    = 10 * time.Second
	hotFor      = 15 * time.Minute
	forgetAfter = (engine.HistoryDays + 1) * 24 * time.Hour
	saveEvery   = 10 * time.Minute
	// seedWorkers read the history in parallel; more buy little speed
	// for a much higher peak of memory
	seedWorkers = 4
)

// Monitor follows every log under its roots and runs the pollers.
type Monitor struct {
	Engine  *engine.Engine
	roots   []source.Root
	pollers []*polled
	dedup   *source.Dedup

	mu    sync.Mutex
	tails map[string]*source.Tail

	collectionMu sync.Mutex
	collection   map[usage.Source]*collectionState

	historyMu       sync.Mutex
	retired         bool
	archiveClock    time.Time
	archiveRetry    time.Time
	archiveError    string
	retentionMonths int
	retentionDay    string
	retentionRetry  time.Time
	retentionStatus ArchiveRetentionStatus

	// HistoryPath is where finished days are kept; "" keeps none
	HistoryPath string
	seedTotal   atomic.Int64
	seedDone    atomic.Int64
}

// SeedProgress is how many of the files the seed found it has read.
func (m *Monitor) SeedProgress() (done, total int64) {
	return m.seedDone.Load(), m.seedTotal.Load()
}

// SaveHistory writes the finished days, when there is a history file.
func (m *Monitor) SaveHistory(now time.Time) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	m.saveHistory(now)
}

// CloseHistory saves once and prevents a canceled monitor from writing again.
func (m *Monitor) CloseHistory(now time.Time) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	m.saveHistory(now)
	m.retired = true
}

// SaveRepricedHistory publishes a replay only while this monitor owns history.
func (m *Monitor) SaveRepricedHistory(ctx context.Context, plan *engine.RepricePlan) (engine.RepriceResult, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if m.retired {
		return engine.RepriceResult{}, errors.New("history monitor has stopped")
	}
	return m.Engine.ApplyReprice(ctx, plan, m.HistoryPath)
}

func (m *Monitor) saveHistory(now time.Time) {
	if m.retired || m.HistoryPath == "" {
		return
	}
	if err := m.Engine.SaveHistory(m.HistoryPath, now.UnixMilli()); err != nil {
		log.Printf("history: %v", err)
	}
	if err := m.Engine.SaveQuotaHistory(filepath.Join(filepath.Dir(m.HistoryPath), "quota-history.json")); err != nil {
		log.Printf("quota history: %v", err)
	}
}

// ArchiveStatus shows when the latest manual or scheduled write succeeded.
type ArchiveStatus struct {
	SavedAtMs int64  `json:"savedAtMs,omitzero"`
	Error     string `json:"error,omitempty"`
}

func (m *Monitor) ArchiveStatus() ArchiveStatus {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	return ArchiveStatus{SavedAtMs: m.Engine.CheckpointTime(), Error: m.archiveError}
}

// SetArchiveSchedule replaces the daily local-time schedule without a restart.
func (m *Monitor) SetArchiveSchedule(enabled bool, clock string) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	m.archiveClock, m.archiveRetry, m.archiveError = time.Time{}, time.Time{}, ""
	if enabled {
		m.archiveClock, _ = time.Parse("15:04", clock)
	}
}

// ArchiveNow saves all usage read so far, even when the schedule is disabled.
func (m *Monitor) ArchiveNow(now time.Time) error {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if m.retired || m.HistoryPath == "" {
		return errors.New("history monitor is unavailable")
	}
	if err := m.Engine.SaveDailyArchive(m.HistoryPath, now.UnixMilli()); err != nil {
		return err
	}
	m.archiveRetry, m.archiveError = time.Time{}, ""
	return nil
}

func (m *Monitor) saveArchiveIfDue(now time.Time) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if m.retired || m.HistoryPath == "" || m.archiveClock.IsZero() || now.Before(m.archiveRetry) {
		return
	}
	y, mo, d := now.Date()
	// Compare wall-clock minutes. A skipped hour due to daylight saving
	// still gets a write on the first tick after the requested time.
	due := 60*m.archiveClock.Hour() + m.archiveClock.Minute()
	if 60*now.Hour()+now.Minute() < due {
		return
	}
	midnight := time.Date(y, mo, d, 0, 0, 0, 0, now.Location())
	// A manual save earlier today must not suppress the scheduled write.
	saved := time.UnixMilli(m.Engine.CheckpointTime()).In(now.Location())
	if !saved.Before(midnight) && 60*saved.Hour()+saved.Minute() >= due {
		return
	}
	if err := m.Engine.SaveDailyArchive(m.HistoryPath, now.UnixMilli()); err != nil {
		m.archiveError = err.Error()
		m.archiveRetry = now.Add(time.Minute)
		log.Printf("daily usage archive: %v", err)
		return
	}
	m.archiveRetry, m.archiveError = time.Time{}, ""
}

// LoadHistory reads the history file, before Seed.
func (m *Monitor) LoadHistory(path string) {
	m.HistoryPath = path
	m.Engine.TrackOpenUsage(time.Now())
	var polled []usage.Source
	for _, p := range m.pollers {
		// a poller beside log files reads limits only (Claude Code's)
		if !m.hasFiles(p.src) {
			polled = append(polled, p.src)
		}
	}
	m.Engine.TrackReads(polled)
	if err := m.Engine.LoadHistory(path); err != nil {
		log.Printf("history: %v", err)
	}
	if path != "" {
		if err := m.Engine.LoadQuotaHistory(filepath.Join(filepath.Dir(path), "quota-history.json")); err != nil {
			log.Printf("quota history: %v", err)
		}
	}
}

// polled is one source read by a Poller, every so often.
type polled struct {
	src     usage.Source
	p       source.Poller
	every   time.Duration
	next    time.Time
	running atomic.Bool
}

// New returns a monitor for every registered agent that enabled lets
// through (nil: the local ones).
func New(e *engine.Engine, enabled source.Enabled) *Monitor {
	if enabled == nil {
		enabled = source.DefaultEnabled
	}
	pollers := map[usage.Source]source.Poller{}
	every := map[usage.Source]time.Duration{}
	active := []usage.Source{}
	for _, s := range source.Specs() {
		if enabled(s.Source) {
			active = append(active, s.Source)
		}
		if s.Poller != nil && enabled(s.Source) {
			pollers[s.Source] = s.Poller()
			every[s.Source] = s.Every
		}
	}
	e.SetSources(active)
	m := NewWith(e, source.Roots(enabled), pollers)
	for _, p := range m.pollers {
		if d := every[p.src]; d > 0 {
			p.every = d
		}
	}
	return m
}

// NewWith returns a monitor for the given roots and pollers.
func NewWith(e *engine.Engine, roots []source.Root, pollers map[usage.Source]source.Poller) *Monitor {
	m := &Monitor{Engine: e, roots: roots, dedup: source.NewDedup(), tails: map[string]*source.Tail{}}
	for src, p := range pollers {
		m.pollers = append(m.pollers, &polled{src: src, p: p, every: 5 * time.Second})
	}
	return m
}

// historyStart is local midnight of the first day of the week view, the
// least that is read even with a history file.
func historyStart(now time.Time) time.Time {
	y, m, d := now.AddDate(0, 0, -(engine.HistoryDays - 1)).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
}

// Seed reads every log changed within the kept days. Files are read in
// parallel, oldest first: a response copied into another file (a resumed
// or forked session) still counts once, through the shared dedup set,
// though which of the two files it is credited to may vary.
func (m *Monitor) Seed(now time.Time) int { return m.SeedContext(context.Background(), now) }

// SeedContext is Seed, given up when ctx ends: the days it didn't get to
// stay open for the next start.
func (m *Monitor) SeedContext(ctx context.Context, now time.Time) int {
	var srcs []usage.Source
	for _, r := range m.roots {
		srcs = append(srcs, r.Source)
	}
	count := m.seed(ctx, m.Engine.SeedSince(srcs...), now)
	if ctx.Err() != nil {
		return count
	}
	m.SaveHistory(now)
	// The history's lines are garbage now. Give the memory back to the OS.
	debug.FreeOSMemory()
	return count
}

// FillOldDays looks up what an older version didn't count on the days it
// sealed, the messages and the parts of the cost, in the logs that are
// still there. Once per history; it reads them all.
func (m *Monitor) FillOldDays(ctx context.Context) {
	since, sources, ok := m.Engine.OldDaysMissing()
	if !ok {
		return
	}
	now := time.Now()
	replay := m.Engine.NewReplay(since, sources)
	if err := m.ReplayHistory(ctx, replay, sources, since, now); err != nil {
		return // quitting: the next start tries again
	}
	n := m.Engine.FillOldDays(replay)
	log.Printf("history: completed %d earlier days", n)
	m.SaveHistory(now)
	debug.FreeOSMemory()
}

// ReplayHistory feeds a separate engine from the same enabled inputs that
// have archived usage, leaving the running monitor's offsets untouched.
func (m *Monitor) ReplayHistory(ctx context.Context, e *engine.Engine, sources map[usage.Source]bool, since, now time.Time) error {
	return m.replayHistory(ctx, e, sources, since, now, false)
}

// ReplaySessionHistory uses the session search walk, including logs first
// created before the selected range that were later resumed within it.
func (m *Monitor) ReplaySessionHistory(ctx context.Context, e *engine.Engine, sources map[usage.Source]bool, since, now time.Time) error {
	return m.replayHistory(ctx, e, sources, since, now, true)
}

func (m *Monitor) replayHistory(ctx context.Context, e *engine.Engine, sources map[usage.Source]bool, since, now time.Time, includeResumed bool) error {
	var roots []source.Root
	for _, root := range m.roots {
		if sources[root.Source] {
			roots = append(roots, root)
		}
	}
	pollers := map[usage.Source]source.Poller{}
	for _, p := range m.pollers {
		if sources[p.src] {
			if spec, ok := source.Lookup(p.src); ok && spec.Poller != nil {
				pollers[p.src] = spec.Poller()
			}
		}
	}
	replay := NewWith(e, roots, pollers)
	if includeResumed {
		replay.seedFiles(ctx, source.DiscoverSessionLogs(ctx, roots, since), since, now)
	} else {
		replay.seed(ctx, since, now)
	}
	return ctx.Err()
}

func (m *Monitor) seed(ctx context.Context, since, now time.Time) int {
	if ctx.Err() != nil {
		return 0
	}
	found := source.DiscoverForCollection(ctx, m.roots, since, m.recordScan)
	return m.seedFiles(ctx, found, since, now)
}

func (m *Monitor) seedFiles(ctx context.Context, found []source.Found, since, now time.Time) int {
	m.seedTotal.Store(int64(len(found)))
	m.seedDone.Store(0)
	sort.Slice(found, func(i, j int) bool { return found[i].ModTime.Before(found[j].ModTime) })
	m.mu.Lock()
	defer m.mu.Unlock()
	work := make(chan *source.Tail)
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), seedWorkers) {
		wg.Go(func() {
			for t := range work {
				if ctx.Err() != nil {
					return
				}
				m.readTail(t, true)
				m.seedDone.Add(1)
			}
		})
	}
queue:
	for _, f := range found {
		if _, ok := m.tails[f.Path]; ok {
			continue
		}
		t := source.NewTail(f, m.dedup, m.Engine)
		m.tails[f.Path] = t
		select {
		case work <- t:
		case <-ctx.Done():
			break queue
		}
	}
	close(work)
	wg.Wait()
	if ctx.Err() == nil {
		m.Engine.MarkFilesRead(now)
	}
	for _, p := range m.pollers {
		if ctx.Err() != nil {
			break
		}
		p.next = now.Add(p.every)
		m.poll(ctx, p, now, m.pollSince(p, since))
	}
	return len(found)
}

func (m *Monitor) hasFiles(src usage.Source) bool {
	return slices.ContainsFunc(m.roots, func(r source.Root) bool { return r.Source == src })
}

// pollSince is where a poll reads from: a running monitor's agents each
// from their own first open day, a replay's all from the same day.
func (m *Monitor) pollSince(p *polled, since time.Time) time.Time {
	if m.HistoryPath == "" {
		return since
	}
	return m.Engine.SeedSince(p.src)
}

// follow starts or continues reading one file. Called with mu held.
func (m *Monitor) follow(f source.Found) {
	t, ok := m.tails[f.Path]
	if !ok {
		t = source.NewTail(f, m.dedup, m.Engine)
		m.tails[f.Path] = t
	} else if t.ModTime.Equal(f.ModTime) && t.Size == f.Size {
		return
	}
	m.readTail(t, true)
}

// poll runs one poller, unless its last run is still going.
func (m *Monitor) poll(ctx context.Context, p *polled, now, since time.Time) {
	if !p.running.CompareAndSwap(false, true) {
		return
	}
	defer p.running.Store(false)
	sink := &pollObservation{Sink: m.Engine}
	err := p.p.Poll(ctx, since, now, m.dedup, sink)
	if ctx.Err() == nil {
		m.recordPoll(p.src, sink, err)
		// A poll that failed after some replies counts as read: they are
		// kept, as the agent may prune them before it works again.
		if err == nil || sink.usage {
			m.Engine.MarkPolled(p.src, now)
		}
	}
	if err != nil {
		log.Printf("%s: %v", p.src, err)
	}
}

// Poll reads the files changed recently.
func (m *Monitor) Poll(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tails {
		if now.Sub(t.ModTime) > hotFor {
			continue
		}
		m.readTail(t, false)
	}
}

// Rediscover finds new and newly changed files, and forgets the ones no
// longer in the kept days.
func (m *Monitor) Rediscover(now time.Time) {
	found := source.DiscoverForCollection(context.Background(), m.roots, now.Add(-48*time.Hour), m.recordScan)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range found {
		m.follow(f)
	}
	m.Engine.MarkFilesRead(now)
	for p, t := range m.tails {
		if now.Sub(t.ModTime) > forgetAfter {
			delete(m.tails, p)
		}
	}
}

// Run follows the logs until ctx ends. Seed first.
func (m *Monitor) Run(ctx context.Context) {
	if ctx.Err() == nil {
		now := time.Now()
		m.saveArchiveIfDue(now)
		m.retainArchiveIfDue(ctx, now)
	}
	hot := time.NewTicker(hotPoll)
	disc := time.NewTicker(discover)
	save := time.NewTicker(saveEvery)
	defer save.Stop()
	defer hot.Stop()
	defer disc.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-hot.C:
			m.Poll(now)
			for _, p := range m.pollers {
				if !now.Before(p.next) {
					p.next = now.Add(p.every)
					go m.poll(ctx, p, now, m.Engine.SeedSince(p.src))
				}
			}
		case now := <-save.C:
			m.SaveHistory(now)
		case now := <-disc.C:
			m.Rediscover(now)
			now = time.Now()
			m.saveArchiveIfDue(now)
			m.retainArchiveIfDue(ctx, now)
		}
	}
}

// Files is how many logs are followed.
func (m *Monitor) Files() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.tails)
}
