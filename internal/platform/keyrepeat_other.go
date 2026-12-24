//go:build !darwin

package platform

import "time"

// KeyRepeat is a common default: 500ms, then 30 a second.
func KeyRepeat() (delay, interval time.Duration) {
	return 500 * time.Millisecond, time.Second / 30
}
