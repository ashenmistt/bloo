package server

import (
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/creack/pty"

	"bloo/internal/proto"
)

const (
	defaultRingCapacity = 4 << 20 // 4 MB, per spec
	coalesceMaxBytes    = 64 * 1024
	coalesceMaxDelay    = 4 * time.Millisecond
)

// Pane owns one PTY and shell process. All of its mutable state —
// the ring buffer, the pending coalescing buffer, and the currently
// attached client (target) — is guarded by one mutex so that attaching a
// new client (snapshot + retarget) is atomic with respect to the PTY
// reader goroutine appending new output. See attachTo for why this
// matters: it is what makes replay-then-live-output gapless and
// duplicate-free across a reattach.
type Pane struct {
	ID        uint32
	Workspace int
	Cwd       string

	mu         sync.Mutex
	cols, rows int
	ring       *RingBuffer
	coalBuf    []byte
	coalTimer  *time.Timer
	target     *connWriter

	ptmx *os.File

	// Input waits here for writeLoop: a program that isn't reading blocks
	// writes to its PTY, and must not hold up the connection.
	inMu    sync.Mutex
	inBuf   []byte
	inReady chan struct{} // capacity 1
	done    chan struct{} // closed once the process has exited

	cmd *exec.Cmd

	onExit func(exitCode int) // called once, after the process has exited
}

// spawnPane starts `$SHELL -l` in cwd with the given initial size.
func spawnPane(id uint32, workspace int, cwd string, cols, rows int, ringCapacity int) (*Pane, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	if cwd == "" {
		cwd = os.Getenv("HOME")
	}
	if ringCapacity <= 0 {
		ringCapacity = defaultRingCapacity
	}

	cmd := exec.Command(shell, "-l")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
	if err != nil {
		return nil, err
	}

	p := &Pane{
		ID:        id,
		Workspace: workspace,
		Cwd:       cwd,
		cols:      cols,
		rows:      rows,
		ring:      NewRingBuffer(ringCapacity),
		ptmx:      ptmx,
		cmd:       cmd,
		inReady:   make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	go p.readLoop()
	go p.writeLoop()
	return p, nil
}

func (p *Pane) Resize(cols, rows, pixelW, pixelH int) error {
	p.mu.Lock()
	p.cols, p.rows = cols, rows
	p.mu.Unlock()
	return pty.Setsize(p.ptmx, &pty.Winsize{
		Rows: uint16(rows), Cols: uint16(cols),
		X: uint16(pixelW), Y: uint16(pixelH),
	})
}

func (p *Pane) Size() (cols, rows int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows
}

// Signal sends SIGHUP to the shell (ClosePane's effect, per spec).
func (p *Pane) Signal(sig os.Signal) error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Signal(sig)
}

// Input queues raw bytes for the pty, untouched. It never blocks.
func (p *Pane) Input(raw []byte) {
	p.inMu.Lock()
	p.inBuf = append(p.inBuf, raw...)
	p.inMu.Unlock()
	select {
	case p.inReady <- struct{}{}:
	default:
	}
}

func (p *Pane) writeLoop() {
	for {
		select {
		case <-p.inReady:
		case <-p.done:
			return
		}
		p.inMu.Lock()
		buf := p.inBuf
		p.inBuf = nil
		p.inMu.Unlock()
		if _, err := p.ptmx.Write(buf); err != nil {
			return
		}
	}
}

func (p *Pane) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := p.ptmx.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			p.absorb(chunk)
		}
		if err != nil {
			p.finish()
			return
		}
	}
}

// absorb writes a chunk into the ring buffer and the pending coalescing
// buffer under one lock, so a concurrent attachTo can never observe a
// chunk as "half done" (in the ring but not yet classified against the
// old/new target, or vice versa).
func (p *Pane) absorb(chunk []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ring.Write(chunk)
	p.coalBuf = append(p.coalBuf, chunk...)
	if len(p.coalBuf) >= coalesceMaxBytes {
		if p.coalTimer != nil {
			p.coalTimer.Stop()
		}
		p.flushLocked()
	} else if p.coalTimer == nil {
		p.coalTimer = time.AfterFunc(coalesceMaxDelay, p.onCoalesceTimer)
	}
}

func (p *Pane) onCoalesceTimer() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flushLocked()
}

// flushLocked sends the coalesced output. Holding mu keeps chunks in order.
func (p *Pane) flushLocked() {
	data := p.coalBuf
	p.coalBuf, p.coalTimer = nil, nil
	if len(data) > 0 && p.target != nil {
		p.target.TryData(proto.MsgOutput, proto.EncodeData(p.ID, data))
	}
}

// attachTo atomically snapshots the ring buffer, discards any
// not-yet-flushed coalescing buffer (its bytes are already in the
// snapshot, so flushing them to anyone would duplicate them), installs
// newTarget, and enqueues the Replay frame — all under one lock. Any
// chunk absorbed before this call sees the old target; any chunk
// absorbed after sees newTarget. No chunk can be double-delivered or
// dropped across the switch.
//
// SendControl can wait on a slow client, so whoever replaces a connection
// must close it before taking any pane's mu.
func (p *Pane) attachTo(newTarget *connWriter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.coalTimer != nil {
		p.coalTimer.Stop()
		p.coalTimer = nil
	}
	p.coalBuf = nil
	snapshot := p.ring.Snapshot()
	p.target = newTarget
	newTarget.SendControl(proto.MsgReplay, proto.EncodeData(p.ID, snapshot))
}

// detach clears the target if it currently matches cw, so pane output
// stops being forwarded to a client that just disconnected.
func (p *Pane) detach(cw *connWriter) {
	p.mu.Lock()
	if p.target == cw {
		p.target = nil
	}
	p.mu.Unlock()
}

func (p *Pane) finish() {
	_ = p.cmd.Wait()
	close(p.done)
	code := 0
	if p.cmd.ProcessState != nil {
		code = p.cmd.ProcessState.ExitCode()
	}
	if p.onExit != nil {
		p.onExit(code)
	}
}
