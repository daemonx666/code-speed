//go:build !nogui

package gui

import (
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
)

// The orb: a small pill that floats over every window and Space with the
// live speed and today's cost. Drag it anywhere; it stays where it was
// left. Its button opens the panel.

const (
	orbW = 164
	orbH = 44
)

type orb struct {
	app  *application.App
	svc  *service.Service
	md   *mender
	win  *application.WebviewWindow // accessed on the main thread
	mu   sync.Mutex
	save *time.Timer
	// placed: it stands where it should, so its moves are the user's to
	// remember (not the system centring it when first shown)
	placed bool
	// shown: the orb is shown. Not the window's IsVisible, which on macOS
	// is false while another window covers it (the panel, which drops down
	// over an orb at the top right): showing it again then took the focus,
	// and the panel hid itself on every settings change.
	shown bool
}

func newOrb(app *application.App, svc *service.Service, md *mender) *orb {
	return &orb{app: app, svc: svc, md: md}
}

func (o *orb) createWindow() *application.WebviewWindow {
	win := o.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:           "orb",
		Title:          "Code Speed",
		Width:          orbW,
		Height:         orbH,
		Frameless:      true,
		Hidden:         true,
		AlwaysOnTop:    true,
		DisableResize:  true,
		BackgroundType: application.BackgroundTypeTransparent,
		URL:            "/orb.html",
		Mac: application.MacWindow{
			// a panel that never takes the focus: showing the orb, or a
			// click on it, leaves the panel and the user's app as they are
			WindowClass:      application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{NonActivating: true, BecomesKeyOnlyIfNeeded: true},
			Backdrop:         application.MacBackdropTransparent,
			DisableShadow:    true,
			// a true borderless window: the default keeps AppKit's frame
			// for its rounded corners, which shows as a box behind the
			// pill; the page draws the pill's own corners
			CornerType:  application.MacWindowCornerTypeSquare,
			WindowLevel: application.MacWindowLevelFloating,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary,
		},
		Windows: application.WindowsWindow{HiddenOnTaskbar: true},
	})
	// see makeClear: once the window exists, and again once its page has
	// loaded, in case loading turned the background back on
	clear := func() { application.InvokeAsync(func() { makeClear(win.NativeWindow()) }) }
	win.OnWindowEvent(events.Common.WindowShow, func(*application.WindowEvent) {
		clear()
		time.AfterFunc(time.Second, clear)
	})
	// remember where the user leaves it, a moment after it stops moving
	win.OnWindowEvent(events.Common.WindowDidMove, func(*application.WindowEvent) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.save != nil {
			o.save.Stop()
		}
		o.save = time.AfterFunc(600*time.Millisecond, func() { o.remember(win) })
	})
	o.md.watch(win)
	return win
}

func (o *orb) remember(win *application.WebviewWindow) {
	o.mu.Lock()
	placed, shown := o.placed, o.shown
	o.mu.Unlock()
	if !placed || !shown {
		return
	}
	x, y := win.Position()
	st := o.svc.Settings()
	if !st.Orb.On || (st.Orb.Placed && st.Orb.X == x && st.Orb.Y == y) {
		return
	}
	_ = o.svc.EditSettings(func(st *settings.Settings) error {
		st.Orb.X, st.Orb.Y, st.Orb.Placed = x, y, true
		return nil
	})
}

// place moves the orb to x, y (screen points from the top left of the
// main screen, as the page computed them) and remembers it there.
func (o *orb) place(x, y int) {
	application.InvokeAsync(func() {
		win := o.win
		if win == nil {
			return
		}
		o.mu.Lock()
		o.placed = true
		o.mu.Unlock()
		win.SetPosition(x, y)
		time.AfterFunc(300*time.Millisecond, func() { o.remember(win) })
	})
}

// apply creates the orb on first use and then shows or hides it.
func (o *orb) apply(st settings.Orb) {
	application.InvokeAsync(func() {
		o.mu.Lock()
		shown := o.shown
		o.shown = st.On
		o.mu.Unlock()
		if !st.On {
			if shown {
				o.win.Hide()
			}
			return
		}
		if shown {
			return
		}
		if o.win == nil {
			o.win = o.createWindow()
		}
		// where the user left it; the first time, the page moves it to the
		// top right of its screen (place), which knows that screen best
		if st.Placed {
			o.mu.Lock()
			o.placed = true
			o.mu.Unlock()
			o.win.SetPosition(st.X, st.Y)
		}
		o.win.Show()
	})
}
