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
	dropped := trayLook{Bar: true, Width: 145, Others: true}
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
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125, Others: true}, true, time.Hour)
	expect("others are dropped", roomShort)
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125}, true, 10*time.Second)
	expect("room again", "")

	// it didn't fit after all: the next try comes later
	look(dropped, true, 8*time.Second)
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125}, true, 90*time.Second)
	expect("tried again too soon", roomShort)
	look(trayLook{Bar: true, Visible: true, Width: 38, Free: 125}, true, time.Minute)
	expect("tried again", "")

	// dropped even as an icon alone
	r.again()
	look(dropped, true, 8*time.Second)
	look(trayLook{Bar: true, Width: 38, Others: true}, true, 8*time.Second)
	expect("dropped without text", roomHidden)
	look(small, true, 2*time.Second)
	expect("moved into sight", roomShort)
	r.again()
	look(trayLook{Bar: true, Width: 38}, false, 8*time.Second)
	expect("an icon that never had text", roomHidden)
	if r.short {
		t.Fatal("no text was left out")
	}
}
