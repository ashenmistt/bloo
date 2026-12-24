package client

import (
	"slices"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
)

// keyRepeater repeats the last key pressed while it is held. Ebitengine
// reports the OS's own repeats for text only, not for Backspace, arrows or
// Ctrl combinations.
type keyRepeater struct {
	key      ebiten.Key
	active   bool
	next     time.Time
	interval time.Duration
}

// poll returns the keys to send this frame, given those just pressed.
func (r *keyRepeater) poll(now time.Time, pressed []ebiten.Key, held func(ebiten.Key) bool, rate func() (delay, interval time.Duration)) []ebiten.Key {
	if len(pressed) > 0 {
		slices.Sort(pressed) // they come from a map
		delay, interval := rate()
		*r = keyRepeater{key: pressed[len(pressed)-1], active: true, next: now.Add(delay), interval: interval}
		return pressed
	}
	if !r.active {
		return nil
	}
	if !held(r.key) {
		r.stop()
		return nil
	}
	if now.Before(r.next) {
		return nil
	}
	if r.next = r.next.Add(r.interval); r.next.Before(now) {
		r.next = now.Add(r.interval) // don't catch up after a stall
	}
	return []ebiten.Key{r.key}
}

func (r *keyRepeater) stop() { r.active = false }
