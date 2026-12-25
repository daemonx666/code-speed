//go:build !nogui

// Package gui is the desktop app: a tray icon (on macOS with the live
// speed or today's cost beside it) and a panel that drops down from it.
// The panel is plain HTML in the system webview (Wails v3).
package gui

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/daemonx666/code-speed/internal/alerts"
	"github.com/daemonx666/code-speed/internal/autostart"
	"github.com/daemonx666/code-speed/internal/cli"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/status"
	"github.com/daemonx666/code-speed/internal/update"
)

//go:embed tray.png
var trayTemplate []byte // black glyph; macOS tints it for the menu bar

//go:embed tray-color.png
var trayColor []byte // Linux

// trayColorICO is the same disc drawn at each size Windows asks a tray
// icon for (16px at 100% scaling up to 64): Wails picks the one it needs,
// where one PNG was scaled down by the system and blurred.
//
//go:embed tray-color.ico
var trayColorICO []byte

//go:embed icon.png
var appIcon []byte

// the tray menu's words
var menuText = map[string][5]string{
	settings.LangEN: {"Open Code Speed", "Quit", "Floating speed orb", "Skills & MCP…", "Privacy mode"},
	settings.LangZH: {"打开 Code Speed", "退出", "悬浮球", "Skill 与 MCP…", "隐私模式"},
}

// togglePrivacy turns privacy mode on or off and saves it.
func togglePrivacy(svc *service.Service) {
	if err := svc.EditSettings(func(st *settings.Settings) error { st.Privacy = !st.Privacy; return nil }); err != nil {
		log.Println("privacy:", err)
	}
}

const panelW = 400

// instanceID is the single instance lock's id.
const instanceID = "io.github.daemonx666.code-speed"

// Run starts the app and blocks until it quits.
func Run(version string) error {
	svc := service.New(version)
	ns := notifications.New()

	var (
		app      *application.App
		tray     *application.SystemTray
		openItem *application.MenuItem
		quitItem *application.MenuItem
		orbItem  *application.MenuItem
		privItem *application.MenuItem
		libItem  *application.MenuItem
		mu       sync.Mutex
		pageLang = os.Getenv("LANG") // until the panel tells its own
		// showPanel opens the panel under the icon, or in the screen's
		// corner while the icon doesn't show. Main thread.
		showPanel func()
	)
	if pageLang == "" {
		pageLang = sysLang() // Windows sets no LANG
	}
	lang := func() string {
		mu.Lock()
		defer mu.Unlock()
		return Lang(svc.Settings(), pageLang)
	}
	relabel := func() {
		t := menuText[lang()]
		application.InvokeAsync(func() {
			openItem.SetLabel(t[0])
			orbItem.SetLabel(t[2])
			privItem.SetLabel(t[4])
			libItem.SetLabel(t[3])
			quitItem.SetLabel(t[1])
		})
	}

	// a start right after another waits for its WebView2 to let go
	webView2Prepare(instanceID)
	app = application.New(application.Options{
		Name:        "code-speed",
		Description: "Live token speed, usage, cost and quotas of your coding agents",
		Icon:        appIcon,
		Assets: application.AssetOptions{Handler: Handler(svc, func() { app.Quit() }, func(l string) {
			mu.Lock()
			pageLang = l
			mu.Unlock()
			relabel()
		})},
		Mac:     application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		Windows: windowsOptions(),
		// Wails exits on some webview errors; say why before it does, and
		// on Windows try a start that failed again
		ErrorHandler: func(err error) { webView2Failed(app, lang(), err) },
		Services:     []application.Service{application.NewService(ns)},
		// a second launch (the app opened again, or the login item firing
		// while it runs) opens this one's panel and quits, before it has
		// read a log or written a file
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: instanceID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				application.InvokeAsync(func() {
					if showPanel != nil {
						showPanel()
					}
				})
			},
		},
	})

	// Windows without the WebView2 runtime can make no window: Wails would
	// exit on the first, with nothing on screen to say why. A box of
	// Windows' own says so instead, and the launch ends.
	if !webView2Check(app, lang()) {
		return nil
	}

	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		svc.HelperPath = exe
		update.CleanOld(exe) // what a portable Windows update left
		if err := svc.RepairBridge(); err != nil {
			log.Println("claude status line:", err)
		}
		// the app moved or was updated: point the login item at it again
		// (this also drops a login item of the project's old name)
		if svc.Settings().LaunchAtLogin {
			if err := autostart.Set(true, exe); err != nil {
				log.Println("start at login:", err)
			}
		} else if autostart.HadOld() {
			_ = autostart.Set(false, "")
		}
	}
	dropOldBundleData()
	svc.Start()
	defer svc.Stop()

	tray = app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(trayTemplate)
	} else if runtime.GOOS == "windows" {
		tray.SetIcon(trayColorICO)
	} else {
		tray.SetIcon(trayColor)
	}
	tray.SetTooltip("Code Speed")

	// WebView2's failed processes are mended (Windows), including windows
	// that are first created after startup.
	md := newMender(app)
	md.redrawOnWake()
	var panel *application.WebviewWindow // accessed on the main thread
	ensurePanel := func() {
		if panel != nil {
			return
		}
		panel = app.Window.NewWithOptions(application.WebviewWindowOptions{
			Name:            "panel",
			Title:           "Code Speed",
			Width:           panelW,
			Height:          660,
			Frameless:       true,
			Hidden:          true,
			AlwaysOnTop:     true,
			DisableResize:   true,
			HideOnEscape:    true,
			HideOnFocusLost: true,
			URL:             "/",
			Windows:         application.WindowsWindow{HiddenOnTaskbar: true},
		})
		tray.AttachWindow(panel).WindowOffset(6)
		md.watch(panel)
	}
	tray.OnClick(func() {
		application.InvokeAsync(func() {
			ensurePanel()
			tray.ToggleWindow()
		})
	})
	showPanel = func() {
		ensurePanel()
		l := lookAtTray()
		screen := app.Screen.GetPrimary()
		if shown := l.Visible || !l.Bar && trayRoomState() != roomHidden; screen == nil || shown {
			tray.ShowWindow()
			return
		}
		a := screen.WorkArea
		panel.SetPosition(a.X+a.Width-panelW-8, a.Y+6)
		panel.Show().Focus()
	}
	// the app opened again (Finder, Launchpad, Spotlight): Wails would show
	// every window, the orb and the library too
	app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
		e.Cancel()
		application.InvokeAsync(showPanel)
	})
	ns.OnNotificationResponse(func(result notifications.NotificationResult) {
		r := result.Response
		if result.Error != nil || r.ActionIdentifier != notifications.DefaultActionIdentifier {
			return
		}
		hash := ""
		switch {
		case strings.HasPrefix(r.ID, "cost-jump:"):
			hash = "cost-jump"
		case r.ID == alerts.TrayHiddenKey:
			hash = "menu-bar"
		default:
			return
		}
		application.InvokeAsync(func() {
			showPanel()
			panel.ExecJS("location.hash = '" + hash + "'")
		})
	})

	t := menuText[Lang(svc.Settings(), pageLang)]
	menu := app.NewMenu()
	openItem = menu.Add(t[0]).OnClick(func(*application.Context) { application.InvokeAsync(showPanel) })
	OpenPanel = func() { application.InvokeAsync(showPanel) }
	MoveTray = moveTrayIntoSight
	ob := newOrb(app, svc, md)
	PlaceOrb = ob.place
	orbItem = menu.AddCheckbox(t[2], svc.Settings().Orb.On).OnClick(func(*application.Context) {
		go func() {
			if err := svc.EditSettings(func(st *settings.Settings) error { st.Orb.On = !st.Orb.On; return nil }); err != nil {
				log.Println("orb:", err)
			}
		}()
	})
	privItem = menu.AddCheckbox(t[4], svc.Settings().Privacy).OnClick(func(*application.Context) { go togglePrivacy(svc) })
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		ob.apply(svc.Settings().Orb)
	})
	// an update: start the command that waits for this process to quit
	// and opens the new copy, then quit
	svc.Restart = func(cmd *exec.Cmd) {
		if err := cmd.Start(); err != nil {
			log.Println("update:", err)
			return
		}
		app.Quit()
	}
	lib := newLibraryWindow(app, md)
	OpenLibrary = func() { go lib.open() }
	// Off the main thread (an API request's goroutine): the dialog shows
	// itself on the main thread and its answer comes back from there, so
	// waiting for it on the main thread would never end.
	PickFolder = func(title string) string {
		d := app.Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(false).SetTitle(title)
		if w := lib.window(); w != nil {
			d = d.AttachToWindow(w)
		}
		path, _ := d.PromptForSingleSelection()
		return path
	}
	libItem = menu.Add(t[3]).OnClick(func(*application.Context) { lib.open() })
	menu.AddSeparator()
	quitItem = menu.Add(t[1]).OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	// the global shortcut opens and closes the panel
	var shortcut string
	bindShortcut := func(st settings.Settings) {
		if shortcut == st.Shortcut {
			return
		}
		if shortcut != "" {
			app.GlobalShortcut.Unregister(shortcut)
		}
		shortcut = ""
		if st.Shortcut != "" {
			if err := app.GlobalShortcut.Register(st.Shortcut, func() {
				application.InvokeAsync(func() {
					if panel != nil && panel.IsVisible() {
						panel.Hide()
					} else {
						showPanel()
					}
				})
			}); err != nil {
				log.Println("shortcut:", err)
				return
			}
			shortcut = st.Shortcut
		}
	}
	bindShortcut(svc.Settings())
	// and the privacy one turns privacy mode on and off
	var privacyKey string
	bindPrivacy := func(st settings.Settings) {
		if privacyKey == st.PrivacyShortcut {
			return
		}
		if privacyKey != "" {
			app.GlobalShortcut.Unregister(privacyKey)
		}
		privacyKey = ""
		if st.PrivacyShortcut != "" {
			if err := app.GlobalShortcut.Register(st.PrivacyShortcut, func() { go togglePrivacy(svc) }); err != nil {
				log.Println("privacy shortcut:", err)
				return
			}
			privacyKey = st.PrivacyShortcut
		}
	}
	bindPrivacy(svc.Settings())
	lastStatusCheck := svc.Settings().StatusCheck
	svc.OnSettings = func(st settings.Settings) {
		ob.apply(st.Orb)
		application.InvokeAsync(func() { orbItem.SetChecked(st.Orb.On); privItem.SetChecked(st.Privacy) })
		if st.StatusCheck && !lastStatusCheck {
			go svc.CheckStatus(context.Background(), true)
		}
		lastStatusCheck = st.StatusCheck
		relabel()
		bindShortcut(st)
		bindPrivacy(st)
		go svc.CheckUpdate(context.Background())
		if st.PriceSync && svc.PriceSyncDue(time.Now()) {
			go svc.SyncPrices(context.Background(), false)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// update checks: at start and once a day, when the user allowed them
	go func() {
		for {
			svc.CheckUpdate(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(24 * time.Hour):
			}
		}
	}()
	// the price table, at its times of day, when the user allowed it; the
	// first look a minute after start makes up for one missed
	go func() {
		wait := time.Minute
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = 30 * time.Second
			if svc.Settings().PriceSync && svc.PriceSyncDue(time.Now()) {
				if _, err := svc.SyncPrices(ctx, false); err != nil {
					log.Println("prices:", err)
				}
			}
		}
	}()
	// the providers' status pages: every 10 minutes, when allowed; a
	// provider that fails waits longer (status.Checker backs off)
	go func() {
		wait := 5 * time.Second
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = status.Every
			svc.CheckStatus(ctx, false)
		}
	}()
	notifyOK := false
	go func() {
		ok, err := ns.RequestNotificationAuthorization()
		if err != nil {
			log.Println("notifications:", err)
		}
		mu.Lock()
		notifyOK = ok
		mu.Unlock()
	}()
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		last := ""
		var room trayRooms
		var mover trayMover
		var looked time.Time
		chosen := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			if !svc.Ready() {
				continue
			}
			s := svc.Monitor().Engine.Snapshot(time.Now().UnixMilli())
			st := svc.Settings()
			language := lang()
			label := trayStatusOf(s, st, language).text(st)
			// see trayRoom: the text goes when the icon doesn't fit
			hasText := label != ""
			if c := fmt.Sprint(st.MenuBar, st.MenuItems, st.MenuQuotaSource); c != chosen {
				chosen = c
				room.again()
			}
			if now := time.Now(); runtime.GOOS == "darwin" && now.Sub(looked) >= 2*time.Second {
				looked = now
				look := lookAtTray()
				room.see(look, hasText, now)
				if mover.due(st.MenuBarMove, look, room.state(hasText)) {
					ok := moveTrayIntoSight()
					log.Printf("menu bar icon on display %d: moved into sight: %v", room.at, ok)
					trayMoved.Store(ok)
					if ok {
						room.see(lookAtTray(), hasText, time.Now()) // no longer hidden
					}
				}
			}
			if state := room.state(hasText); state != trayRoomState() {
				log.Printf("menu bar icon on display %d: %s", room.at, cmp.Or(state, "shown"))
				trayRoomNow.Store(state)
			}
			if room.short() {
				label = ""
			}
			// SetLabel goes through the main thread; only when it changes
			if label != last {
				tray.SetLabel(label) // macOS only; a no-op elsewhere
				last = label
			}
			tooltip := cli.Line(s)
			if label != "" && runtime.GOOS != "darwin" {
				tooltip = label + "\n" + tooltip
			}
			if st.Privacy {
				tooltip = "Code Speed"
			}
			tray.SetTooltip(tooltip)

			mu.Lock()
			canNotify := notifyOK
			mu.Unlock()
			due := svc.Alerts().Check(s, st, language)
			if canNotify && room.state(hasText) == roomHidden {
				due = append(due, svc.Alerts().TrayHidden(s.NowMs, language)...)
			}
			for _, a := range due {
				if !canNotify {
					continue // still in the panel's list
				}
				if err := ns.SendNotification(notifications.NotificationOptions{ID: a.Key, Title: a.Title, Body: a.Body}); err != nil {
					log.Println("notify:", err)
				}
			}
		}
	}()

	return app.Run()
}

// oldBundleIDs are the macOS bundle ids of earlier builds, from before the
// project was renamed.
var oldBundleIDs = []string{"io.github.felix-xqs.code-speed"}

// dropOldBundleData removes what macOS kept for the app under an old
// bundle id: the webview's storage and caches, under 1 MB, nothing the
// new id can read.
func dropOldBundleData() {
	if runtime.GOOS != "darwin" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	for _, id := range oldBundleIDs {
		for _, dir := range []string{"WebKit", "Caches", "HTTPStorages"} {
			_ = os.RemoveAll(filepath.Join(home, "Library", dir, id))
		}
	}
}
