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
	win  *application.WebviewWindow
	mu   sync.Mutex
	save *time.Timer
	// placed: it stands where it should, so its moves are the user's to
	// remember (not the system centring it when first shown)
	placed bool
	// style is what it shows as now (settings.OrbBall or OrbDock), open
	// whether the dock is open into its card
	style string
	open  bool
	// shown: the orb is shown. Not the window's IsVisible, which on macOS
	// is false while another window covers it (the panel, which drops down
	// over an orb at the top right): showing it again then took the focus,
	// and the panel hid itself on every settings change.
	shown bool
}

func newOrb(app *application.App, svc *service.Service) *orb {
	o := &orb{app: app, svc: svc}
	o.win = app.Window.NewWithOptions(application.WebviewWindowOptions{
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
	clear := func() { application.InvokeAsync(func() { makeClear(o.win.NativeWindow()) }) }
	o.win.OnWindowEvent(events.Common.WindowShow, func(*application.WindowEvent) {
		clear()
		time.AfterFunc(time.Second, clear)
	})
	// remember where the user leaves it, a moment after it stops moving
	o.win.OnWindowEvent(events.Common.WindowDidMove, func(*application.WindowEvent) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.save != nil {
			o.save.Stop()
		}
		o.save = time.AfterFunc(600*time.Millisecond, o.remember)
	})
	return o
}

func (o *orb) remember() {
	o.mu.Lock()
	placed, style, open, shown := o.placed, o.style, o.open, o.shown
	o.mu.Unlock()
	if !placed || !shown {
		return
	}
	if style == settings.OrbDock {
		o.rememberDock(open)
		return
	}
	x, y := o.win.Position()
	st := o.svc.Settings()
	if !st.Orb.On || (st.Orb.Placed && st.Orb.X == x && st.Orb.Y == y) {
		return
	}
	st.Orb.X, st.Orb.Y, st.Orb.Placed = x, y, true
	_ = o.svc.UpdateSettings(st)
}

// place moves the orb to x, y (screen points from the top left of the
// main screen, as the page computed them) and remembers it there.
func (o *orb) place(x, y int) {
	o.mu.Lock()
	o.placed = true
	o.mu.Unlock()
	application.InvokeAsync(func() { o.win.SetPosition(x, y) })
	time.AfterFunc(300*time.Millisecond, o.remember)
}

// apply shows or hides the orb as the settings say.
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
		o.mu.Lock()
		restyle := o.style != st.Style
		o.style = st.Style
		o.mu.Unlock()
		if st.Style == settings.OrbDock {
			if restyle || !shown {
				o.mu.Lock()
				o.placed, o.open = true, false
				o.mu.Unlock()
				o.win.SetBounds(o.dockRect(st, false))
				o.win.Show()
			}
			return
		}
		if restyle {
			o.win.SetSize(orbW, orbH)
			if st.Placed {
				o.win.SetPosition(st.X, st.Y)
			}
		}
		if shown {
			return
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

// screen is the display a dock keeps to: the one it was left on, else
// the main one (that display unplugged).
func (o *orb) screen(id string) *application.Screen {
	if id != "" {
		if sc := o.app.Screen.GetByID(id); sc != nil {
			return sc
		}
	}
	return o.app.Screen.GetPrimary()
}

func toBox(r application.Rect) box { return box{r.X, r.Y, r.Width, r.Height} }

func (o *orb) dockRect(st settings.Orb, open bool) application.Rect {
	sc := o.screen(st.Display)
	if sc == nil {
		return application.Rect{X: 0, Y: 100, Width: dockW, Height: dockH}
	}
	b := dockBox(toBox(sc.WorkArea), st.Edge, st.DockY, open)
	return application.Rect{X: b.X, Y: b.Y, Width: b.W, Height: b.H}
}

// rememberDock sticks a moved dock to the nearer edge of the display it
// was left on, and remembers that edge, display and height.
func (o *orb) rememberDock(open bool) {
	sc, err := o.win.GetScreen()
	if err != nil || sc == nil {
		return
	}
	st := o.svc.Settings()
	if !st.Orb.On || st.Orb.Style != settings.OrbDock {
		return
	}
	edge, y := dockSpot(toBox(sc.WorkArea), toBox(o.win.Bounds()))
	st.Orb.Edge, st.Orb.DockY, st.Orb.Display = edge, y, sc.ID
	want := o.dockRect(st.Orb, open)
	application.InvokeAsync(func() {
		if o.win.Bounds() != want {
			o.win.SetBounds(want)
		}
	})
	if old := o.svc.Settings().Orb; old.Edge != edge || old.DockY != y || old.Display != sc.ID {
		_ = o.svc.UpdateSettings(st)
	}
}

// openDock opens the dock into its card, or closes it back to a strip;
// the page asks while the pointer rests on it, or has left.
func (o *orb) openDock(open bool) {
	o.mu.Lock()
	if o.style != settings.OrbDock || o.open == open {
		o.mu.Unlock()
		return
	}
	o.open = open
	o.mu.Unlock()
	st := o.svc.Settings().Orb
	application.InvokeAsync(func() { o.win.SetBounds(o.dockRect(st, open)) })
}
