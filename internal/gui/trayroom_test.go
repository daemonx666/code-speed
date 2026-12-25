package gui

import (
	"testing"
	"time"
)

func TestTrayRoom(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	var r trayRoom
	// look for a while, a look every 2 seconds
	look := func(l trayLook, text bool, d time.Duration) {
		for end := now.Add(d); now.Before(end); now = now.Add(2 * time.Second) {
			r.see(l, text, now)
		}
	}
	expect := func(when, want string) {
		t.Helper()
		if got := r.state(true); got != want {
			t.Fatalf("%s: %q, want %q", when, got, want)
		}
	}
	shown := trayLook{Bar: true, Visible: true, Width: 145, Free: 40}
	dropped := trayLook{Bar: true, Width: 145}
	small := trayLook{Bar: true, Visible: true, Width: 38, Free: 20}

	look(shown, true, time.Minute)
	expect("shown", "")
	look(dropped, true, 3*time.Second)
	look(shown, true, 10*time.Second)
	expect("a moment behind an app's long menu", "")
	look(trayLook{Width: 145}, true, time.Hour)
	expect("a full-screen app", "")

	look(dropped, true, 8*time.Second)
	if !r.short || r.hidden {
		t.Fatalf("dropped: %+v", r)
	}
	look(small, true, time.Hour)
	expect("no room for the text", roomShort)
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125}, true, 10*time.Second)
	expect("room again", "")

	// it didn't fit after all: the next try comes later
	look(dropped, true, 8*time.Second)
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125}, true, 90*time.Second)
	expect("tried again too soon", roomShort)
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125}, true, time.Minute)
	expect("tried again", "")

	// dropped even as an icon alone
	r = trayRoom{}
	look(dropped, true, 8*time.Second)
	look(trayLook{Bar: true, Width: 38}, true, 8*time.Second)
	expect("dropped without text", roomHidden)
	look(small, true, 2*time.Second)
	expect("moved into sight", roomShort)
	r = trayRoom{}
	look(trayLook{Bar: true, Width: 38}, false, 8*time.Second)
	expect("an icon that never had text", roomHidden)
	if r.short {
		t.Fatal("no text was left out")
	}
}

// A MacBook with a display beside it: the notch hides the icon on one, the
// other has room. Switching between them settles nothing anew.
func TestTrayRoomIsEachDisplaysOwn(t *testing.T) {
	now := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
	var rs trayRooms
	at := func(l trayLook, d time.Duration) {
		for end := now.Add(d); now.Before(end); now = now.Add(2 * time.Second) {
			rs.see(l, true, now)
		}
	}
	notch := trayLook{Bar: true, Screen: 1, Width: 145, Free: 30}
	beside := trayLook{Bar: true, Screen: 3, Visible: true, Width: 145, Free: -1}
	at(notch, 20*time.Second)
	if s := rs.state(true); s != roomHidden {
		t.Fatalf("on the notch's display: %q", s)
	}
	for i := range 50 {
		at(beside, 2*time.Second)
		if s := rs.state(true); s != "" || rs.short() {
			t.Fatalf("switch %d, the display beside: %q", i, s)
		}
		at(notch, 2*time.Second)
		if s := rs.state(true); s != roomHidden || !rs.short() {
			t.Fatalf("switch %d, back at the notch: %q", i, s)
		}
	}
	// the time spent elsewhere doesn't make a moment's drop last
	late := beside
	late.Visible = false
	at(late, 2*time.Second)
	at(notch, time.Minute)
	at(late, 2*time.Second)
	if rs.short() {
		t.Fatal("a moment behind a long menu, twice")
	}
	at(trayLook{}, time.Minute) // full screen
	if s := rs.state(true); s != "" {
		t.Fatalf("full screen: %q", s)
	}
}

func TestTrayMoverMovesOnce(t *testing.T) {
	hidden := trayLook{Bar: true}
	var m trayMover
	for name, no := range map[string]bool{
		"off":            m.due(false, hidden, roomHidden),
		"text left out":  m.due(true, hidden, roomShort),
		"bar hidden":     m.due(true, trayLook{}, roomHidden),
		"shown just now": m.due(true, trayLook{Bar: true, Visible: true}, roomHidden),
	} {
		if no {
			t.Errorf("%s: moved", name)
		}
	}
	if !m.due(true, hidden, roomHidden) {
		t.Fatal("a hidden icon wasn't moved")
	}
	if m.due(true, hidden, roomHidden) {
		t.Fatal("moved twice")
	}
}
