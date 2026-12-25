package gui

import (
	"sync/atomic"
	"time"
)

// macOS drops the menu bar icons that don't fit, those beside a MacBook's
// notch first, and says nothing. A trayRoom watches the app's own icon: a
// dropped one first gives up its text, which is most of its width; still
// dropped, it is moved into sight once a run (trayMover); where that is off
// or fails, the user is told once, and the settings offer to move it.

// what the settings show about the icon (trayStatus.Room)
const (
	roomShort  = "short"  // shown, without its text
	roomHidden = "hidden" // not shown
)

// trayLook is one look at the menu bar in use.
type trayLook struct {
	// Bar: a menu bar with icons is on screen and the app's icon was
	// found. A full-screen app hides the bar, which says nothing.
	Bar     bool
	Screen  uint32  // the display it is on: the one in use
	Visible bool    // the icon shows
	Width   float64 // the icon's, points
	Free    float64 // points left between the icons and the notch; -1: no notch
}

const (
	roomSettle   = 5 * time.Second // a change lasts this long before it counts
	roomSpare    = 14              // points macOS leaves unused at the notch
	roomRetry    = time.Minute     // before the text is tried again, doubled when it then didn't fit
	roomRetryMax = time.Hour
	roomTrial    = 5 * time.Minute // dropped this soon after it came back, the text didn't fit
)

// trayRooms are the rooms of the displays, each with its own: an icon the
// notch hides has all the space it wants on the display beside it. macOS
// tells of the one in use, and it changes with every switch.
type trayRooms struct {
	rooms map[uint32]*trayRoom
	cur   *trayRoom
	at    uint32 // cur's display
}

// see takes a look in for the display it is of.
func (rs *trayRooms) see(l trayLook, text bool, now time.Time) {
	if !l.Bar {
		if rs.cur != nil {
			rs.cur.see(l, text, now)
		}
		return
	}
	r := rs.rooms[l.Screen]
	if r == nil {
		if rs.rooms == nil {
			rs.rooms = map[uint32]*trayRoom{}
		}
		r = &trayRoom{}
		rs.rooms[l.Screen] = r
	}
	if r != rs.cur {
		r.want = 0 // the time away doesn't count
		rs.cur, rs.at = r, l.Screen
	}
	r.see(l, text, now)
}

// again forgets what didn't fit: the user chose another text.
func (rs *trayRooms) again() { *rs = trayRooms{} }

func (rs *trayRooms) short() bool { return rs.cur != nil && rs.cur.short }

func (rs *trayRooms) state(text bool) string {
	if rs.cur == nil {
		return ""
	}
	return rs.cur.state(text)
}

type trayRoom struct {
	short  bool // the text is left out
	hidden bool

	full    float64 // the width with text
	since   time.Time
	want    int       // what since is the start of: 1 hidden, 2 room for the text
	shorted time.Time // when the text was last left out
	back    time.Time // when it last came back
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
		r.short, r.back = false, now
	case text && !r.short:
		r.full = l.Width
		if r.short, r.shorted = true, now; now.Sub(r.back) < roomTrial {
			r.retry = min(r.retry*2, roomRetryMax)
		} else {
			r.retry = roomRetry
		}
	default:
		r.hidden = true
	}
	r.want = 0
}

// fits: the text would fit beside the icon as things are. Without a notch
// the room depends on the front app's menus: only trying tells. Other
// icons that don't show say nothing: some apps hide theirs on purpose.
func (r *trayRoom) fits(l trayLook) bool {
	return l.Free < 0 || l.Free >= r.full-l.Width+roomSpare
}

func (r *trayRoom) state(text bool) string {
	switch {
	case r.hidden:
		return roomHidden
	case r.short && text:
		return roomShort
	}
	return ""
}

// trayMover moves a hidden icon into sight by itself, once a run: an app
// that tidies the menu bar, or the user, may want it hidden, and moving it
// again and again would be a fight.
type trayMover struct{ tried bool }

// due says whether to move the icon now; the caller does.
func (m *trayMover) due(on bool, l trayLook, state string) bool {
	if !on || m.tried || !l.Bar || l.Visible || state != roomHidden {
		return false
	}
	m.tried = true
	return true
}

// trayMoved: the icon was moved by itself in this run, for the settings.
var trayMoved atomic.Bool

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
