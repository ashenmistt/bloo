//go:build darwin

package platform

/*
#cgo LDFLAGS: -framework Cocoa
void bloo_idle_until_event(double timeout);
void bloo_cancel_idle(void);
*/
import "C"

import "time"

// IdleUntilEvent makes the main thread sleep inside GLFW's next event
// poll until any event arrives, timeout passes or CancelIdle is called.
// It never blocks the caller. This is what lets Bloo stay in
// FPSModeVsyncOn for its whole life: switching to VsyncOffMinimum when
// idle rebuilds the display link and blanks the layer on every wake.
//
// ebiten.ScheduleFrame posts an event, so it ends the sleep.
func IdleUntilEvent(timeout time.Duration) {
	C.bloo_idle_until_event(C.double(timeout.Seconds()))
}

// CancelIdle ends a sleep requested by IdleUntilEvent, started or not.
func CancelIdle() { C.bloo_cancel_idle() }
