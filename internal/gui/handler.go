package gui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/appdir"
	"github.com/daemonx666/code-speed/internal/claudebridge"
	"github.com/daemonx666/code-speed/internal/cli"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/library"
	"github.com/daemonx666/code-speed/internal/monitor"
	"github.com/daemonx666/code-speed/internal/plugin"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/status"
	"github.com/daemonx666/code-speed/internal/update"
	"github.com/daemonx666/code-speed/internal/usage"
)

// The panel's page and its API. Nothing here needs the webview, so the
// terminal build can serve the same page to a browser (build/devui).

//go:embed assets
var assets embed.FS

// view is what the panel polls every second.
type view struct {
	Ready         bool                  `json:"ready"`
	Version       string                `json:"version"`
	Files         int                   `json:"files"`
	SeedDone      int64                 `json:"seedDone"`
	SeedTotal     int64                 `json:"seedTotal"`
	HistoryEnd    string                `json:"historyEnd,omitempty"` // last day in the history file
	ArchiveStatus monitor.ArchiveStatus `json:"archiveStatus"`
	MenuBar       *trayStatus           `json:"menuBar,omitempty"`
	// Title names the live speed's tier, when the user turned titles on
	Title string `json:"title,omitempty"`
	engine.Snapshot
	Sources []engine.SourceInfo `json:"sources"` // labels and colours of every agent
}

// OpenPanel opens the panel (the app sets it; the orb's button calls it).
var OpenPanel func()

// PlaceOrb moves the orb (the app sets it; the orb's page calls it once,
// to put itself in the top right corner of its screen).
var PlaceOrb func(x, y int)

// liveView is what the orb polls: the live rate and today's cost, ready
// to show.
type liveView struct {
	Ready   bool       `json:"ready"`
	Live    float64    `json:"live"`
	Speed   string     `json:"speed"` // "84.2"
	Cost    string     `json:"cost"`  // today's, in the user's currency
	Parts   []livePart `json:"parts"` // each agent's share of the live rate
	Theme   string     `json:"theme"`
	Status  string     `json:"status,omitempty"` // the worst provider indicator, when one is off
	Pending int        `json:"pending,omitempty"`
	Placed  bool       `json:"placed"`          // the orb has a remembered place
	Title   string     `json:"title,omitempty"` // the live speed's tier, when titles are on
}

type livePart struct {
	Color string  `json:"color"`
	Share float64 `json:"share"`
}

// worst is the most severe indicator of the shown providers' states.
func worst(ps []service.ProviderStatus) string {
	rank := map[string]int{"minor": 1, "maintenance": 1, "major": 2, "critical": 3}
	out := ""
	for _, p := range ps {
		if rank[p.Indicator] > rank[out] {
			out = p.Indicator
		}
	}
	return out
}

// sourceView is one agent on the Settings page.
type sourceView struct {
	ID       usage.Source `json:"id"`
	Label    string       `json:"label"`
	Color    string       `json:"color"`
	Online   bool         `json:"online"`
	Enabled  bool         `json:"enabled"`
	Detected bool         `json:"detected"`
	Plugin   bool         `json:"plugin"`
	RunsCode bool         `json:"runsCode"` // a command plugin
	// Logs: the agent writes log folders, so more can be added (Paths)
	Logs bool `json:"logs"`
	// Roots are the log folders read now
	Roots []string `json:"roots,omitempty"`
}

// priceTable is the price table in use and its daily sync.
type priceTable struct {
	Version int               `json:"version"`
	Updated string            `json:"updated"`
	Bundled int               `json:"bundled"`
	Sync    pricing.SyncState `json:"sync"`
}

type settingsView struct {
	Settings        settings.Settings `json:"settings"`
	ICloudSupported bool              `json:"iCloudSupported"`
	MenuBarMoves    bool              `json:"menuBarMoves"` // MenuBarMove does something here
	Sources         []sourceView      `json:"sources"`
	DataDir         string            `json:"dataDir"`
	// ClaudeBridge is the status-line bridge's state (claudebridge.Status*)
	ClaudeBridge string `json:"claudeBridge"`
	// CanBridge: this build can install the bridge
	CanBridge bool `json:"canBridge"`
	// the user's plugins and custom prices
	PluginDir   string          `json:"pluginDir"`
	Plugins     []plugin.Loaded `json:"plugins"`
	PricesPath  string          `json:"pricesPath"`
	PricesCount int             `json:"pricesCount"`
	PricesMults int             `json:"pricesMults"`
	PricesMode  string          `json:"pricesMode,omitempty"`
	PricesError string          `json:"pricesError,omitempty"`
	// the newest release, when update checks are on
	Latest      *update.Release     `json:"latest,omitempty"`
	UpdateState service.UpdateState `json:"updateState"`
	UpdateError string              `json:"updateError,omitempty"`
	Currencies  map[string]string   `json:"currencies"`
	PriceTable  priceTable          `json:"priceTable"`
	// WSL: this system has WSL to look into (Windows)
	WSL     bool   `json:"wsl"`
	Version string `json:"version"`
	Error   string `json:"error,omitempty"`
}

func allSources() []engine.SourceInfo {
	var out []engine.SourceInfo
	for _, s := range source.Specs() {
		out = append(out, engine.SourceInfo{ID: s.Source, Label: s.Label, Color: s.Color})
	}
	return out
}

func settingsOf(s *service.Service) settingsView {
	st := s.Settings()
	v := settingsView{Settings: st, ICloudSupported: settings.ICloudSupported(), MenuBarMoves: runtime.GOOS == "darwin", DataDir: appdir.Dir(), Version: s.Version,
		ClaudeBridge: claudebridge.Status(), CanBridge: s.HelperPath != "",
		PluginDir: plugin.Dir(), Plugins: s.Plugins, PricesPath: appdir.CustomPrices(), PricesCount: s.PricesCount,
		PricesMults: s.PricesMults, PricesMode: s.PricesMode}
	if s.PricesError != nil {
		v.PricesError = s.PricesError.Error()
	}
	v.Latest, v.UpdateError = s.Update()
	v.UpdateState = s.UpdateState()
	v.Currencies = settings.Currencies
	v.PriceTable.Version, v.PriceTable.Updated, v.PriceTable.Sync = s.PriceSync()
	v.PriceTable.Bundled = pricing.Bundled.Version
	v.WSL = runtime.GOOS == "windows"
	roots := s.RootsOf()
	if s.SettingsError != nil {
		v.Error = s.SettingsError.Error()
	}
	for _, sp := range source.Specs() {
		v.Sources = append(v.Sources, sourceView{ID: sp.Source, Label: sp.Label, Color: sp.Color,
			Online: sp.Online, Enabled: st.Enabled(sp.Source), Detected: sp.Detected(),
			Plugin: sp.Plugin, RunsCode: sp.Plugin && sp.Poller != nil,
			Logs: sp.Roots != nil, Roots: roots[sp.Source]})
	}
	return v
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// writeSettings answers with the settings, which privacy leaves alone: the
// page saves back what it was given, and would save the masks over them.
func writeSettings(w http.ResponseWriter, v any) {
	w.Header().Set(settingsAnswer, "1")
	writeJSON(w, v)
}

// Handler serves the panel and its API:
//
//	GET  /api/snapshot           live speed, today, quotas, sessions
//	GET  /api/period?p=week[&focus=2026-11-12]  usage of a period in every dimension, rows narrowed to a bar
//	GET  /api/period?p=week&attribution=1        include the change in cost by project, model, and tool
//	GET  /api/sessions[?since=week] today's (or the week's) sessions with their totals
//	GET  /api/session?id=…       one session, request by request
//	GET  /api/activity           the last 53 weeks, day by day, with streaks
//	GET  /api/settings           settings and the agents that can be read
//	GET  /api/prices/diagnosis    pricing group counts for an inclusive date range
//	POST /api/prices/sync        fetch a newer price table now
//	POST /api/prices/reprice/preview  diagnose unpriced requests and review cost changes
//	POST /api/prices/reprice          apply the confirmed review
//	GET  /api/bills[?id=…]       the imported bills, or one reconciled with local usage
//	POST /api/bills?name=…       import a bill CSV (the body), reconciled
//	DELETE /api/bills?id=…       forget an imported bill
//	POST /api/settings           save settings (JSON body)
//	POST /api/locale             the page's own language, for "auto"
//	POST /api/quit               quit the app
//	/api/library/…               the skill and MCP library (library_api.go)
func Handler(s *service.Service, quit func(), locale func(string)) http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(assets, "assets")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/snapshot", func(w http.ResponseWriter, r *http.Request) {
		m := s.Monitor()
		v := view{Ready: s.Ready(), Version: s.Version, Files: m.Files(), Sources: allSources()}
		v.SeedDone, v.SeedTotal = m.SeedProgress()
		v.HistoryEnd = m.Engine.Closed()
		v.ArchiveStatus = m.ArchiveStatus()
		if v.Ready {
			v.Snapshot = m.Engine.Snapshot(time.Now().UnixMilli())
			st := s.Settings()
			language := Lang(st, r.Header.Get("Accept-Language"))
			v.MenuBar = new(trayStatusOf(v.Snapshot, st, language))
			v.MenuBar.Room, v.MenuBar.Moved = trayRoomState(), trayMoved.Load()
			if st.SpeedTitles && v.Snapshot.Live >= 0.5 {
				v.Title = engine.Title(v.Snapshot.Live, language)
			}
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("/api/period", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("attribution") == "1" {
			writeJSON(w, s.AttributionPeriod(r.Context(), q.Get("p"), q.Get("focus")))
			return
		}
		writeJSON(w, s.Monitor().Engine.Period(time.Now().UnixMilli(), q.Get("p"), q.Get("focus")))
	})
	mux.HandleFunc("/api/live", func(w http.ResponseWriter, r *http.Request) {
		st := s.Settings()
		v := liveView{Ready: s.Ready(), Theme: st.Theme, Speed: "—", Cost: st.Currency.Format(0), Placed: st.Orb.Placed}
		if v.Ready {
			snap := s.Monitor().Engine.Snapshot(time.Now().UnixMilli())
			v.Live, v.Cost, v.Pending = snap.Live, st.Currency.Format(snap.Today.CostMicro), snap.Pending

			if snap.Live >= 0.5 {
				v.Speed = strings.TrimSuffix(cli.Speed(snap.Live), " tok/s")
				if st.SpeedTitles {
					v.Title = engine.Title(snap.Live, Lang(st, r.Header.Get("Accept-Language")))
				}
			}
			for src, rate := range snap.LiveBySource {
				if snap.Live > 0 {
					v.Parts = append(v.Parts, livePart{Color: src.Color(), Share: rate / snap.Live})
				}
			}
			sort.Slice(v.Parts, func(i, j int) bool { return v.Parts[i].Share > v.Parts[j].Share })
		}
		if st.StatusCheck {
			v.Status = worst(s.Status())
		}
		if st.Privacy {
			v.Cost = "" // the orb shows speed alone
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /api/tray/move", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"shown": MoveTray != nil && MoveTray()})
	})
	mux.HandleFunc("/api/panel", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if OpenPanel != nil {
			OpenPanel()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/orb/place", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct{ X, Y int }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if PlaceOrb != nil && body.X > -100000 && body.X < 100000 && body.Y > -100000 && body.Y < 100000 {
			PlaceOrb(body.X, body.Y)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			s.CheckStatus(r.Context(), true)
		}
		writeJSON(w, map[string]any{"check": s.Settings().StatusCheck, "providers": s.Status(), "all": status.Providers})
	})
	mux.HandleFunc("GET /api/quota-history", func(w http.ResponseWriter, _ *http.Request) {
		st := s.Settings()
		windows := s.Monitor().Engine.QuotaHistory(time.Now().UnixMilli())
		windows = slices.DeleteFunc(windows, func(q engine.QuotaHistoryView) bool {
			return !st.Enabled(q.Source) || slices.Contains(st.Hidden, q.Source)
		})
		writeJSON(w, windows)
	})
	mux.HandleFunc("/api/activity", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Monitor().Engine.Activity(time.Now().UnixMilli()))
	})
	mux.HandleFunc("/api/sessions", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		since := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		if r.URL.Query().Get("since") == "week" {
			since = since.AddDate(0, 0, -6)
		}
		writeJSON(w, s.Monitor().Engine.Sessions(since.UnixMilli()))
	})
	sessionAPI(mux, s)
	shareAPI(mux, s)
	archiveAPI(mux, s)
	icloudAPI(mux, s)
	mux.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) {
		d, ok := s.Session(r.Context(), r.URL.Query().Get("id"))
		if !ok {
			http.Error(w, "no such session", http.StatusNotFound)
			return
		}
		writeJSON(w, d)
	})
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			if err != nil {
				http.Error(w, "bad settings: "+err.Error(), http.StatusBadRequest)
				return
			}
			var bad error
			err = s.EditSettings(func(st *settings.Settings) error {
				var next settings.Settings
				if r.URL.Query().Get("patch") == "1" {
					next, bad = st.Patched(body)
				} else {
					bad = json.Unmarshal(body, &next)
				}
				if bad != nil {
					return bad
				}
				// where the orb sits is the app's to keep, not the page's
				cur := st.Orb
				next.Orb.X, next.Orb.Y, next.Orb.Placed = cur.X, cur.Y, cur.Placed
				*st = next
				return nil
			})
			if bad != nil {
				http.Error(w, "bad settings: "+bad.Error(), http.StatusBadRequest)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		default:
			http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
			return
		}
		writeSettings(w, settingsOf(s))
	})
	post := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return false
		}
		if v != nil {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
				http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
				return false
			}
		}
		return true
	}
	registerCollectionRoutes(mux, s, post)
	libraryRoutes(mux, library.New(appdir.Dir()), post)
	billError := func(w http.ResponseWriter, err error) {
		code := http.StatusBadRequest
		if errors.Is(err, service.ErrNoBill) {
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
	}
	mux.HandleFunc("/api/bills", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if id := r.URL.Query().Get("id"); id != "" {
				rep, err := s.Bill(id)
				if err != nil {
					billError(w, err)
					return
				}
				writeJSON(w, rep)
				return
			}
			writeJSON(w, s.Bills())
		case http.MethodPost:
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, service.BillLimit))
			if err != nil {
				http.Error(w, "bill too large", http.StatusRequestEntityTooLarge)
				return
			}
			rep, err := s.ImportBill(r.URL.Query().Get("name"), data)
			if err != nil {
				billError(w, err)
				return
			}
			writeJSON(w, rep)
		case http.MethodDelete:
			if err := s.DeleteBill(r.URL.Query().Get("id")); err != nil {
				billError(w, err)
				return
			}
			writeJSON(w, s.Bills())
		default:
			http.Error(w, "GET, POST or DELETE", http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/alerts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Alerts().Recent())
	})
	mux.HandleFunc("/api/export", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Period, Format string }
		if !post(w, r, &body) {
			return
		}
		path, err := s.Export(body.Period, body.Format)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	})
	mux.HandleFunc("/api/open", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Target string }
		if !post(w, r, &body) {
			return
		}
		if err := s.Open(body.Target); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/prices", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var c pricing.Custom
			if !post(w, r, &c) {
				return
			}
			if err := s.SaveCustomPrices(&c); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		c, err := s.CustomPrices()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, c)
	})
	mux.HandleFunc("/api/prices/sync", func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r, nil) {
			return
		}
		changed, err := s.SyncPrices(r.Context(), true)
		v := struct {
			settingsView
			Changed bool   `json:"changed"`
			SyncErr string `json:"syncError,omitempty"`
		}{settingsView: settingsOf(s), Changed: changed}
		if err != nil {
			v.SyncErr = err.Error()
		}
		writeSettings(w, v)
	})
	mux.HandleFunc("GET /api/prices/diagnosis", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		months := 1
		if raw := q.Get("months"); raw != "" {
			var err error
			months, err = strconv.Atoi(raw)
			if err != nil {
				http.Error(w, service.ErrRepriceMonths.Error(), http.StatusBadRequest)
				return
			}
		}
		result, err := s.PricingDiagnosis(r.Context(), months, engine.DiagnosisRange{From: q.Get("from"), Through: q.Get("through")})
		switch {
		case errors.Is(err, service.ErrRepriceMonths), errors.Is(err, service.ErrDiagnosisDates):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, engine.ErrStaleReprice):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			writeJSON(w, result)
		}
	})
	mux.HandleFunc("/api/prices/reprice/preview", func(w http.ResponseWriter, r *http.Request) {
		body := struct {
			Months    int                   `json:"months"`
			Diagnosis engine.DiagnosisRange `json:"diagnosis"`
		}{Months: 1}
		if !post(w, r, &body) {
			return
		}
		result, err := s.PreviewReprice(r.Context(), body.Months, body.Diagnosis)
		switch {
		case errors.Is(err, service.ErrRepriceMonths), errors.Is(err, service.ErrDiagnosisDates):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, engine.ErrStaleReprice):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			writeJSON(w, result)
		}
	})
	mux.HandleFunc("/api/prices/reprice", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID string `json:"id"`
		}
		if !post(w, r, &body) {
			return
		}
		result, err := s.ConfirmReprice(r.Context(), body.ID)
		switch {
		case errors.Is(err, engine.ErrStaleReprice):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			writeJSON(w, result)
		}
	})
	mux.HandleFunc("/api/update/install", func(w http.ResponseWriter, r *http.Request) {
		if !post(w, r, nil) {
			return
		}
		// it quits the app when done, so it runs on its own
		go func() { _ = s.InstallUpdate(context.Background()) }()
		time.Sleep(100 * time.Millisecond) // long enough to show "downloading"
		writeSettings(w, settingsOf(s))
	})
	mux.HandleFunc("/api/update", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			s.CheckUpdate(r.Context())
		}
		writeSettings(w, settingsOf(s))
	})
	mux.HandleFunc("/api/reload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		s.Reload()
		writeSettings(w, settingsOf(s))
	})
	mux.HandleFunc("/api/locale", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Lang string `json:"lang"`
		}
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body)
		if locale != nil {
			locale(body.Lang)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		if quit != nil {
			go quit()
		}
	})
	return withPrivacy(s, mux)
}

// Lang resolves the language setting: "auto" follows the page's own
// language (or the system's, before the page said).
func Lang(st settings.Settings, page string) string {
	switch st.Language {
	case settings.LangZH, settings.LangEN:
		return st.Language
	}
	if strings.HasPrefix(strings.ToLower(page), "zh") {
		return settings.LangZH
	}
	return settings.LangEN
}

// TrayText is what the menu bar shows beside the icon.
func TrayText(mode string, s engine.Snapshot, speed func(float64) string, usd func(int64) string) string {
	live := ""
	if s.Live >= 0.5 {
		live = speed(s.Live)
	}
	switch mode {
	case settings.MenuIcon:
		return ""
	case settings.MenuCost:
		return usd(s.Today.CostMicro)
	case settings.MenuSpeedCost:
		if live == "" {
			return usd(s.Today.CostMicro)
		}
		return live + " · " + usd(s.Today.CostMicro)
	}
	return live
}
