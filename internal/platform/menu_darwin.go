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

import "time"

// StartClearingQuitShortcut spawns a background goroutine that removes
// the Cmd+Q key equivalent from the "Quit" item GLFW's Cocoa backend
// installs in the default app menu on every window launch. Without
// this, Cmd+Q is intercepted by that native menu item (NSApplication
// terminate:) at the OS level before Bloo's own key dispatcher
// (internal/client/keymap.go) ever sees the keystroke — even though
// keymap.go binds Cmd+Q to closing the focused pane, not quitting.
// Confirmed empirically: pressing Cmd+Q without this fix closes Bloo's
// window outright.
//
// This used to be polled once per frame from Game.Update, retrying
// until it reported success (GLFW installs its menu asynchronously, so
// an early call can run before the Quit item exists yet). That
// coupling to the render loop turned out to be a real bug, not just an
// unnecessary one: calling into Cocoa's main queue synchronously on
// every single frame during the window's first few seconds — exactly
// while GLFW is still setting up the CAMetalLayer-backed window on
// that same main thread — made [CAMetalLayer nextDrawable] start
// returning nil and never recover, leaving the window permanently
// blank. Confirmed by bisecting: building each of today's commits in
// isolation and watching system log output, the failure started at
// the commit that added this per-frame call, and disabling just this
// call (nothing else) made it go away. Spaced-out, backgrounded
// retries well clear of that startup window avoid the problem
// entirely.
func StartClearingQuitShortcut() {
	go func() {
		// Give GLFW's own window/menu setup a head start before ever
		// touching the main queue from here.
		time.Sleep(500 * time.Millisecond)
		for i := 0; i < 20; i++ {
			if bool(C.bloo_clear_quit_shortcut()) {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}
