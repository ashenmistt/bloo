package server

import "sync"

// RingBuffer is a fixed-capacity byte ring buffer. Write never blocks and
// never fails: once full, it overwrites the oldest bytes. This backs the
// per-pane output history that gets replayed to a newly attached client.
type RingBuffer struct {
	mu       sync.Mutex
	data     []byte
	capacity int
	start    int // index of the oldest valid byte
	length   int // number of valid bytes currently stored
}

func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = 1
	}
	return &RingBuffer{data: make([]byte, capacity), capacity: capacity}
}

// Write appends p, dropping the oldest bytes first if p would overflow
// the buffer's capacity.
func (r *RingBuffer) Write(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(p) >= r.capacity {
		// p alone fills (or exceeds) the whole buffer: keep only its tail.
		tail := p[len(p)-r.capacity:]
		copy(r.data, tail)
		r.start = 0
		r.length = r.capacity
		return
	}

	spaceLeft := r.capacity - r.length
	if len(p) > spaceLeft {
		overflow := len(p) - spaceLeft
		r.start = (r.start + overflow) % r.capacity
		r.length -= overflow
	}

	writePos := (r.start + r.length) % r.capacity
	n := copy(r.data[writePos:], p)
	if n < len(p) {
		copy(r.data, p[n:])
	}
	r.length += len(p)
}

// Snapshot returns a copy of the currently buffered bytes, oldest first.
func (r *RingBuffer) Snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]byte, r.length)
	if r.length == 0 {
		return out
	}
	firstPart := min(r.capacity-r.start, r.length)
	n := copy(out, r.data[r.start:r.start+firstPart])
	if n < r.length {
		copy(out[n:], r.data[:r.length-n])
	}
	return out
}

func (r *RingBuffer) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.length
}
