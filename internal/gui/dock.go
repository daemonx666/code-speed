package gui

// The dock: the orb's other style, a strip on a screen's left or right
// edge that opens into a card while the pointer rests on it. Pure layout
// here; orb.go moves the window.

const (
	dockW     = 22  // the window of the closed tab (the page draws 18 x 58 of it)
	dockOpenW = 170 // and of the orb slid out of the edge
	dockH     = 64
)

// box is a rectangle in screen points.
type box struct{ X, Y, W, H int }

// dockBox is where the dock stands in a screen's work area: on edge,
// permille of the way down the room it has.
func dockBox(work box, edge string, permille int, open bool) box {
	w := dockW
	if open {
		w = dockOpenW
	}
	room := max(work.H-dockH, 0)
	y := work.Y + (room*min(max(permille, 0), 1000)+500)/1000
	x := work.X
	if edge != "left" {
		x = work.X + work.W - w
	}
	return box{x, y, w, dockH}
}

// dockSpot is the edge and height a window left at win sticks to: the
// nearer edge, and how far down it is.
func dockSpot(work, win box) (edge string, permille int) {
	edge = "left"
	if win.X+win.W/2 > work.X+work.W/2 {
		edge = "right"
	}
	room := work.H - dockH
	if room <= 0 {
		return edge, 0
	}
	// rounded both ways, so a dock read back stays where it stood
	return edge, min(max(((win.Y-work.Y)*1000+room/2)/room, 0), 1000)
}
