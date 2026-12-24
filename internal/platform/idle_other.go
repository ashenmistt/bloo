//go:build !darwin

package platform

import "time"

// IdleUntilEvent and CancelIdle only do something on macOS; elsewhere
// the game loop keeps polling at the refresh rate.
func IdleUntilEvent(time.Duration) {}

func CancelIdle() {}
