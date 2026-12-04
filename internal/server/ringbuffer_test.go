package server

import (
	"bytes"
	"testing"
)

func TestRingBufferBasicWriteSnapshot(t *testing.T) {
	r := NewRingBuffer(16)
	r.Write([]byte("hello"))
	if got := r.Snapshot(); !bytes.Equal(got, []byte("hello")) {
		t.Fatalf("snapshot = %q", got)
	}
}

func TestRingBufferDropsOldestOnOverflow(t *testing.T) {
	r := NewRingBuffer(8)
	r.Write([]byte("ABCDEFGH")) // exactly fills
	r.Write([]byte("IJ"))       // overflow by 2: drop "AB"
	got := r.Snapshot()
	if !bytes.Equal(got, []byte("CDEFGHIJ")) {
		t.Fatalf("snapshot = %q, want %q", got, "CDEFGHIJ")
	}
}

func TestRingBufferWriteLargerThanCapacity(t *testing.T) {
	r := NewRingBuffer(4)
	r.Write([]byte("1234567890"))
	got := r.Snapshot()
	if !bytes.Equal(got, []byte("7890")) {
		t.Fatalf("snapshot = %q, want %q", got, "7890")
	}
}

func TestRingBufferManySmallWritesWrapCorrectly(t *testing.T) {
	r := NewRingBuffer(5)
	for _, b := range []byte("abcdefghij") {
		r.Write([]byte{b})
	}
	got := r.Snapshot()
	if !bytes.Equal(got, []byte("fghij")) {
		t.Fatalf("snapshot = %q, want %q", got, "fghij")
	}
}

func TestRingBufferEmptySnapshot(t *testing.T) {
	r := NewRingBuffer(16)
	if got := r.Snapshot(); len(got) != 0 {
		t.Fatalf("snapshot = %q, want empty", got)
	}
}
