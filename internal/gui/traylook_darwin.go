//go:build darwin && !nogui

package gui

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit -framework CoreGraphics
#import <AppKit/AppKit.h>

typedef struct {
	bool bar, visible;
	unsigned int screen;
	double width, free;
	double x, right; // the icon's left edge, its screen's right one
	double room;     // points for icons right of the notch, or half the screen
} trayInfo;

static NSWindow* trayWindow(void) {
	for (NSWindow* w in [NSApp windows])
		if ([NSStringFromClass([w class]) isEqualToString:@"NSStatusBarWindow"]) return w;
	return nil;
}

// screenInUse: behind the lock screen, or with the display asleep, no icon
// shows, which says nothing about the room.
static bool screenInUse(NSScreen* screen) {
	if (CGDisplayIsAsleep([screen.deviceDescription[@"NSScreenNumber"] unsignedIntValue])) return false;
	NSDictionary* session = [(NSDictionary*)CGSessionCopyCurrentDictionary() autorelease];
	return session != nil && ![session[@"CGSSessionScreenIsLocked"] boolValue] &&
		[session[(id)kCGSessionOnConsoleKey] boolValue];
}

// lookAtTray tells whether the app's menu bar icon shows, and how the
// others in its row do. The window list gives places only; it needs no
// permission.
static trayInfo lookAtTray(void) {
	trayInfo t = {0};
	NSWindow* mine = trayWindow();
	NSScreen* screen = mine.screen;
	if (mine == nil || screen == nil || !screenInUse(screen)) return t;
	NSRect f = mine.frame;
	double top = NSMaxY([NSScreen screens].firstObject.frame) - NSMaxY(f);
	double edge = -1;
	if (@available(macOS 12.0, *)) {
		if (screen.safeAreaInsets.top > 0) edge = NSMinX(screen.auxiliaryTopRightArea);
	}
	t.visible = (mine.occlusionState & NSWindowOcclusionStateVisible) != 0;
	t.screen = [screen.deviceDescription[@"NSScreenNumber"] unsignedIntValue];
	t.width = f.size.width;
	t.x = f.origin.x;
	t.right = NSMaxX(screen.frame);
	t.room = edge >= 0 ? t.right - edge : screen.frame.size.width / 2;
	double first = t.visible ? NSMinX(f) : t.right;
	int shown = 0;
	CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionAll, kCGNullWindowID);
	for (NSDictionary* w in (NSArray*)list) {
		if ([w[(id)kCGWindowLayer] intValue] != kCGStatusWindowLevel) continue;
		CGRect r;
		if (!CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)w[(id)kCGWindowBounds], &r)) continue;
		if (r.size.height > 60 || fabs(r.origin.y - top) > 5 || r.origin.x < NSMinX(screen.frame) || r.origin.x > t.right) continue;
		if (fabs(r.origin.x - f.origin.x) < 1.5 && fabs(r.size.width - f.size.width) < 1.5) continue; // this one
		if ([w[(id)kCGWindowIsOnscreen] boolValue]) {
			shown++;
			first = MIN(first, r.origin.x);
		}
	}
	if (list) CFRelease(list);
	t.bar = shown > 0 || t.visible;
	t.free = edge >= 0 ? first - edge : -1;
	return t;
}

// moveTray gives the icon a place, in points from the screen's right edge,
// as if the user had dragged it there: macOS keeps it under the item's
// autosave name and reads it when the name is set. Negative: no place of
// its own. It returns the place the icon had.
static double moveTray(double fromRight) {
	NSWindow* w = trayWindow();
	NSStatusItem* item = nil;
	@try { item = [w valueForKey:@"statusItem"]; } @catch (NSException* e) {}
	if (![item isKindOfClass:[NSStatusItem class]]) return -1;
	NSString* name = [[item.autosaveName copy] autorelease];
	if (name.length == 0) return -1;
	NSUserDefaults* defaults = [NSUserDefaults standardUserDefaults];
	NSString* key = [@"NSStatusItem Preferred Position " stringByAppendingString:name];
	double before = [defaults objectForKey:key] != nil ? [defaults doubleForKey:key] : -1;
	item.autosaveName = [name stringByAppendingString:@"-moving"];
	if (fromRight < 0) [defaults removeObjectForKey:key];
	else [defaults setDouble:fromRight forKey:key];
	item.autosaveName = name;
	for (NSString* k in @[@"Preferred Position", @"Visible", @"VisibleCC"])
		[defaults removeObjectForKey:[NSString stringWithFormat:@"NSStatusItem %@ %@-moving", k, name]];
	return before;
}
*/
import "C"

import (
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func trayInfo() (t C.trayInfo) {
	application.InvokeSync(func() { t = C.lookAtTray() })
	return t
}

func lookAtTray() trayLook {
	t := trayInfo()
	return trayLook{Bar: bool(t.bar), Visible: bool(t.visible), Screen: uint32(t.screen),
		Width: float64(t.width), Free: float64(t.free)}
}

var trayMoving sync.Mutex

// moveTrayIntoSight puts the icon as far left as shows, so it pushes out
// as few others as it can; where it shows nowhere, it goes back. Not on
// the main thread.
func moveTrayIntoSight() bool {
	trayMoving.Lock()
	defer trayMoving.Unlock()
	t := trayInfo()
	if t.visible {
		return true
	}
	room, width := float64(t.room), float64(t.width)
	move := func(at float64) (before float64) {
		application.InvokeSync(func() { before = float64(C.moveTray(C.double(at))) })
		return before
	}
	var before float64
	for i, at := range []float64{room - width - 50, room * 0.6, room * 0.3} {
		if was := move(max(at, 60)); i == 0 {
			before = was
		}
		for range 6 {
			time.Sleep(250 * time.Millisecond)
			if trayInfo().visible {
				return true
			}
		}
	}
	move(before)
	return false
}
