//go:build darwin

// Package platform holds small OS-specific fixes that Ebitengine's own
// Go API has no hook for.
package platform

/*
#cgo LDFLAGS: -framework Cocoa
#include <stdbool.h>
bool bloo_clear_quit_shortcut(void);
*/
import "C"

// ClearQuitShortcut removes the Cmd+Q key equivalent from the "Quit"
// item GLFW's Cocoa backend installs in the default app menu on every
// window launch. Without this, Cmd+Q is intercepted by that native menu
// item (NSApplication terminate:) at the OS level before Bloo's own key
// dispatcher (internal/client/keymap.go) ever sees the keystroke — even
// though keymap.go binds Cmd+Q to closing the focused pane, not
// quitting. Confirmed empirically: pressing Cmd+Q without this fix
// closes Bloo's window outright.
//
// It reports whether it actually found and cleared the item. GLFW
// installs its default menu asynchronously relative to Ebitengine's own
// Update loop, so an early call (e.g. the very first frame) can run
// before that menu — or its Quit item — exists yet; the caller should
// keep calling every frame until this returns true, rather than
// assuming one call is enough. The menu item itself stays in the menu
// bar, just with no keyboard shortcut; "Quit Bloo" is still reachable
// by clicking it.
func ClearQuitShortcut() bool {
	return bool(C.bloo_clear_quit_shortcut())
}
