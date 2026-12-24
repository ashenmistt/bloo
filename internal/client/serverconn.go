// Package client is the GUI client's orchestration layer: it owns the
// connection to blood, the set of panes/workspaces, keybind dispatch,
// and per-frame animation/render driving. cmd/bloo is just the window
// entry point around this.
package client

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"bloo/internal/proto"
)

// ServerConn is a connection to blood: a reader goroutine that
// dispatches incoming frames to callbacks, and synchronous send
// methods for outgoing control/data messages.
type ServerConn struct {
	conn net.Conn
	fr   *proto.FrameReader

	mu sync.Mutex // serializes writes

	OnAttachOk    func(proto.AttachOk)
	OnReplay      func(paneID uint32, data []byte)
	OnOutput      func(paneID uint32, data []byte)
	OnPaneCreated func(id uint32)
	OnPaneExited  func(paneID uint32, exitCode int)
	OnDisconnect  func() // the server went away; not called after Close

	closed atomic.Bool
	done   chan struct{}
}

// Connect dials socketPath, starting blood first if nothing is
// listening there yet (per spec: "Started automatically by the client
// if it isn't running"). Set the On* callbacks, then call Start.
func Connect(socketPath, clientName, sessionName string) (*ServerConn, error) {
	conn, err := dialWithAutoStart(socketPath)
	if err != nil {
		return nil, err
	}
	sc := &ServerConn{conn: conn, fr: proto.NewFrameReader(conn), done: make(chan struct{})}

	if err := proto.WriteControl(conn, proto.MsgHello, proto.Hello{
		Version: proto.ProtocolVersion, ClientName: clientName,
	}); err != nil {
		conn.Close()
		return nil, err
	}
	if err := proto.WriteControl(conn, proto.MsgAttach, proto.Attach{Session: sessionName}); err != nil {
		conn.Close()
		return nil, err
	}

	return sc, nil
}

// Start begins dispatching incoming frames to the callbacks.
func (sc *ServerConn) Start() { go sc.readLoop() }

func dialWithAutoStart(socketPath string) (net.Conn, error) {
	if conn, err := net.Dial("unix", socketPath); err == nil {
		return conn, nil
	}

	if err := startDaemon(socketPath); err != nil {
		return nil, err
	}

	var lastErr error
	for range 500 {
		conn, err := net.Dial("unix", socketPath)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		time.Sleep(5 * time.Millisecond)
	}
	return nil, lastErr
}

func startDaemon(socketPath string) error {
	bloodPath := "blood"
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "blood")
		if _, statErr := os.Stat(candidate); statErr == nil {
			bloodPath = candidate
		}
	}
	cmd := exec.Command(bloodPath, "-socket", socketPath)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // blood exits with its last pane; don't leave a zombie
	return nil
}

func (sc *ServerConn) readLoop() {
	defer func() {
		close(sc.done)
		if sc.OnDisconnect != nil && !sc.closed.Load() {
			sc.OnDisconnect()
		}
	}()
	for {
		typ, payload, err := sc.fr.ReadFrame()
		if err != nil {
			return
		}
		switch typ {
		case proto.MsgAttachOk:
			var ok proto.AttachOk
			if proto.DecodeControl(payload, &ok) == nil && sc.OnAttachOk != nil {
				sc.OnAttachOk(ok)
			}
		case proto.MsgReplay:
			if id, data, err := proto.DecodeData(payload); err == nil && sc.OnReplay != nil {
				sc.OnReplay(id, data)
			}
		case proto.MsgOutput:
			if id, data, err := proto.DecodeData(payload); err == nil && sc.OnOutput != nil {
				sc.OnOutput(id, data)
			}
		case proto.MsgPaneCreated:
			var pc proto.PaneCreated
			if proto.DecodeControl(payload, &pc) == nil && sc.OnPaneCreated != nil {
				sc.OnPaneCreated(pc.ID)
			}
		case proto.MsgPaneExited:
			var pe proto.PaneExited
			if proto.DecodeControl(payload, &pe) == nil && sc.OnPaneExited != nil {
				sc.OnPaneExited(pe.PaneID, pe.ExitCode)
			}
		}
	}
}

func (sc *ServerConn) Done() <-chan struct{} { return sc.done }

func (sc *ServerConn) CreatePane(workspace int, cwd string, cols, rows int) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return proto.WriteControl(sc.conn, proto.MsgCreatePane, proto.CreatePane{
		Workspace: workspace, Cwd: cwd, Cols: cols, Rows: rows,
	})
}

func (sc *ServerConn) Input(paneID uint32, raw []byte) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return proto.WriteFrame(sc.conn, proto.MsgInput, proto.EncodeData(paneID, raw))
}

func (sc *ServerConn) Resize(paneID uint32, cols, rows, pixelW, pixelH int) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return proto.WriteControl(sc.conn, proto.MsgResize, proto.Resize{
		PaneID: paneID, Cols: cols, Rows: rows, PixelW: pixelW, PixelH: pixelH,
	})
}

func (sc *ServerConn) ClosePane(paneID uint32) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return proto.WriteControl(sc.conn, proto.MsgClosePane, proto.ClosePane{PaneID: paneID})
}

func (sc *ServerConn) SaveLayout(blob []byte) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return proto.WriteControl(sc.conn, proto.MsgSaveLayout, proto.SaveLayout{LayoutBlob: blob})
}

func (sc *ServerConn) Detach() error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return proto.WriteFrame(sc.conn, proto.MsgDetach, nil)
}

func (sc *ServerConn) Close() error {
	sc.closed.Store(true)
	return sc.conn.Close()
}
