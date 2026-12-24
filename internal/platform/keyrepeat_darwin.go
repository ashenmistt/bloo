//go:build darwin

package platform

/*
#cgo LDFLAGS: -framework Cocoa
double bloo_key_repeat_delay(void);
double bloo_key_repeat_interval(void);
*/
import "C"

import "time"

// KeyRepeat is the user's key repeat rate from System Settings.
func KeyRepeat() (delay, interval time.Duration) {
	return seconds(float64(C.bloo_key_repeat_delay())), seconds(float64(C.bloo_key_repeat_interval()))
}

// seconds clamps: with repeat turned off macOS reports a huge delay.
func seconds(s float64) time.Duration {
	return time.Duration(min(max(s, 0.005), 3600) * float64(time.Second))
}
