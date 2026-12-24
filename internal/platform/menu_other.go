//go:build !darwin

package platform

// ClearQuitShortcut is a no-op outside macOS: there's no GLFW/Cocoa
// default menu to fix up. See menu_darwin.go.
func ClearQuitShortcut() bool { return true }
