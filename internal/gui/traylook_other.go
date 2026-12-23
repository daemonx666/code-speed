//go:build !darwin && !nogui

package gui

// Only macOS drops icons without a trace: elsewhere they go to a tray's
// overflow, where the user finds them.
func lookAtTray() trayLook { return trayLook{} }

func moveTrayIntoSight() bool { return false }
