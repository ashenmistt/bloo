package server

import (
	"net"
	"sync"

	"glide-go/internal/proto"
)

type outboundFrame struct {
	typ     proto.MsgType
	payload []byte
}

// connWriter serializes all frames sent to one client connection through
// a single writer goroutine. Control frames (SendControl) are enqueued
// with a blocking send, since they are rare and must never be dropped.
// Data frames (TryData) are enqueued non-blocking: if the channel is
// full because the client has fallen behind, the frame is dropped rather
// than stalling the caller (a PTY reader goroutine) — the ring buffer is
// what keeps the data from being lost outright.
type connWriter struct {
	conn   net.Conn
	outCh  chan outboundFrame
	closed chan struct{}
	once   sync.Once
}

func newConnWriter(conn net.Conn, chanSize int) *connWriter {
	cw := &connWriter{
		conn:   conn,
		outCh:  make(chan outboundFrame, chanSize),
		closed: make(chan struct{}),
	}
	go cw.writeLoop()
	return cw
}

func (cw *connWriter) writeLoop() {
	for {
		select {
		case f := <-cw.outCh:
			if err := proto.WriteFrame(cw.conn, f.typ, f.payload); err != nil {
				cw.Close()
				return
			}
		case <-cw.closed:
			return
		}
	}
}

// SendControl enqueues a frame, blocking until there's room or the
// connection closes. Used for AttachOk, Replay, PaneCreated, PaneExited.
func (cw *connWriter) SendControl(t proto.MsgType, payload []byte) {
	select {
	case cw.outCh <- outboundFrame{t, payload}:
	case <-cw.closed:
	}
}

// TryData enqueues a data frame without blocking; it reports whether the
// frame was accepted.
func (cw *connWriter) TryData(t proto.MsgType, payload []byte) bool {
	select {
	case cw.outCh <- outboundFrame{t, payload}:
		return true
	default:
		return false
	}
}

func (cw *connWriter) Close() {
	cw.once.Do(func() {
		close(cw.closed)
		cw.conn.Close()
	})
}
