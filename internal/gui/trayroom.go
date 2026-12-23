package gui

import (
	"sync/atomic"
	"time"
)

// macOS drops the menu bar icons that don't fit, those beside a MacBook's
// notch first, and says nothing. A trayRoom watches the app's own icon: a
// dropped one first gives up its text, which is most of its width; still
// dropped, the user is told once, and the settings offer to move it.

// what the settings show about the icon (trayStatus.Room)
const (
	roomShort  = "short"  // shown, without its text
	roomHidden = "hidden" // not shown
)

// trayLook is one look at the menu bar.
type trayLook struct {
	// Bar: a menu bar with icons is on screen and the app's icon was
	// found. A full-screen app hides the bar, which says nothing.
	Bar     bool
	Visible bool    // the icon shows
	Width   float64 // the icon's, points
	Others  bool    // other icons are dropped
	Free    float64 // points left between the icons and the notch; -1: no notch
}

const (
	roomSettle   = 5 * time.Second // a change lasts this long before it counts
	roomSpare    = 14              // points macOS leaves unused at the notch
	roomRetry    = time.Minute     // before the text is tried again, doubled each time it didn't fit
	roomRetryMax = time.Hour
)

type trayRoom struct {
	short  bool // the text is left out
	hidden bool

	full    float64 // the width with text
	since   time.Time
	want    int       // what since is the start of: 1 hidden, 2 room for the text
	shorted time.Time // when the text was last left out
	retry   time.Duration
}

// see takes a look in; text says whether the icon has text to show.
func (r *trayRoom) see(l trayLook, text bool, now time.Time) {
	if !l.Bar {
		r.want = 0
		return
	}
	want := 0
	switch {
	case !l.Visible:
		want = 1
	case r.short && r.fits(l) && now.Sub(r.shorted) >= r.retry:
		want = 2
	}
	if l.Visible {
		r.hidden = false
		if !r.short && text {
			r.full = l.Width
		}
	}
	if want != r.want {
		r.want, r.since = want, now
	}
	if want == 0 || now.Sub(r.since) < roomSettle {
		return
	}
	switch {
	case want == 2:
		r.short = false
	case text && !r.short:
		r.full = l.Width
		r.short, r.shorted = true, now
		r.retry = min(max(r.retry*2, roomRetry), roomRetryMax)
	default:
		r.hidden = true
	}
	r.want = 0
}

// fits: the text would fit beside the icon as things are. Without a notch
// the room depends on the front app's menus: only trying tells.
func (r *trayRoom) fits(l trayLook) bool {
	return !l.Others && (l.Free < 0 || l.Free >= r.full-l.Width+roomSpare)
}

// again forgets what didn't fit: the user chose another text or moved the
// icon.
func (r *trayRoom) again() { *r = trayRoom{} }

func (r *trayRoom) state(text bool) string {
	switch {
	case r.hidden:
		return roomHidden
	case r.short && text:
		return roomShort
	}
	return ""
}

// trayRoomNow is the icon's state for the settings, "" when it shows as
// chosen.
var trayRoomNow atomic.Value

func trayRoomState() string {
	s, _ := trayRoomNow.Load().(string)
	return s
}

// MoveTray moves the icon to where it shows and says whether it does (the
// app sets it, on macOS).
var MoveTray func() bool
