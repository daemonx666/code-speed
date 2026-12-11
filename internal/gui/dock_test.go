package gui

import "testing"

func TestDockSticksToTheNearerEdge(t *testing.T) {
	work := box{0, 25, 1440, 875} // a 13-inch screen under its menu bar
	edge, y := dockSpot(work, box{1300, 400, dockW, dockH})
	if edge != "right" || y != 462 {
		t.Fatalf("dropped right: %s %d", edge, y)
	}
	if b := dockBox(work, edge, y, false); b.X != 1418 || b.W != 22 || b.Y != 400 {
		t.Fatalf("closed %+v", b)
	}
	// open, it grows inwards from the same edge
	if b := dockBox(work, edge, y, true); b.X != 1270 || b.W != 170 {
		t.Fatalf("open %+v", b)
	}
	if edge, _ := dockSpot(work, box{200, 400, dockW, dockH}); edge != "left" {
		t.Fatalf("dropped left: %s", edge)
	}
	// a screen half as tall keeps the same share of the way down
	if b := dockBox(box{0, 25, 1440, 437}, "right", y, false); b.Y != 25+172 {
		t.Fatalf("smaller screen %+v", b)
	}
	// dragged above the top: the top
	if _, y := dockSpot(work, box{1300, -50, dockW, dockH}); y != 0 {
		t.Fatalf("above %d", y)
	}
	// read back, every height stays put
	for y := 25; y <= 25+875-dockH; y++ {
		e, p := dockSpot(work, box{1418, y, dockW, dockH})
		if b := dockBox(work, e, p, false); b.Y != y {
			t.Fatalf("y %d comes back as %d", y, b.Y)
		}
	}
}
