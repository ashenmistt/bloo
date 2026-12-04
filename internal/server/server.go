// Package server implements glided: it owns PTYs and shells, keeps
// sessions alive across client disconnects, and streams raw PTY bytes
// over a length-prefixed framing protocol. It never parses terminal
// output — that's the client's job.
package server

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"glide-go/internal/proto"
)

// DefaultSocketPath returns $TMPDIR/glide-$UID/glided.sock, per spec.
func DefaultSocketPath() string {
	tmp := os.Getenv("TMPDIR")
	if tmp == "" {
		tmp = os.TempDir()
	}
	return filepath.Join(tmp, fmt.Sprintf("glide-%d", os.Getuid()), "glided.sock")
}

type Server struct {
	SocketPath   string
	RingCapacity int // 0 = use default (4 MB)

	mu        sync.Mutex
	sessions  map[string]*Session
	listener  net.Listener
	shutdownC chan struct{}
}

func New(socketPath string, ringCapacity int) *Server {
	return &Server{
		SocketPath:   socketPath,
		RingCapacity: ringCapacity,
		sessions:     make(map[string]*Session),
		shutdownC:    make(chan struct{}),
	}
}

// ListenAndServe creates the socket directory (mode 0700), removes any
// stale socket file, and accepts connections until Close is called or
// the last pane across all sessions exits.
func (s *Server) ListenAndServe() error {
	dir := filepath.Dir(s.SocketPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Remove(s.SocketPath) // stale socket from a previous crash

	ln, err := net.Listen("unix", s.SocketPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(s.SocketPath, 0o700); err != nil {
		ln.Close()
		return err
	}

	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.shutdownC:
				return nil
			default:
				return err
			}
		}
		go s.handleConn(conn)
	}
}

// Close stops accepting new connections. It does not kill running
// shells; call Shutdown for that.
func (s *Server) Close() error {
	s.mu.Lock()
	ln := s.listener
	s.mu.Unlock()
	select {
	case <-s.shutdownC:
	default:
		close(s.shutdownC)
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (s *Server) getOrCreateSession(name string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[name]
	if !ok {
		sess = newSession(name)
		s.sessions[name] = sess
	}
	return sess
}

// totalPaneCount is used to decide whether the server should exit after
// a pane closes ("Exits only on glide kill-server, or when the last pane
// exits.").
func (s *Server) totalPaneCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, sess := range s.sessions {
		total += sess.paneCount()
	}
	return total
}

func (s *Server) handleConn(conn net.Conn) {
	fr := proto.NewFrameReader(conn)
	var cw *connWriter
	var session *Session

	cleanup := func() {
		if cw == nil {
			return
		}
		cw.Close()
		if session != nil {
			session.clearAttachedIf(cw)
			for _, p := range session.allPanesForDetach() {
				p.detach(cw)
			}
		}
	}
	defer cleanup()

	for {
		typ, payload, err := fr.ReadFrame()
		if err != nil {
			return
		}

		switch typ {
		case proto.MsgHello:
			var hello proto.Hello
			if err := proto.DecodeControl(payload, &hello); err != nil {
				log.Printf("glided: bad Hello: %v", err)
				return
			}
			if hello.Version != proto.ProtocolVersion {
				log.Printf("glided: client %q speaks protocol v%d, server is v%d", hello.ClientName, hello.Version, proto.ProtocolVersion)
			}

		case proto.MsgAttach:
			var att proto.Attach
			if err := proto.DecodeControl(payload, &att); err != nil {
				log.Printf("glided: bad Attach: %v", err)
				return
			}
			session = s.getOrCreateSession(att.Session)
			cw = newConnWriter(conn, 256)

			if old := session.setAttached(cw); old != nil {
				for _, p := range session.allPanesForDetach() {
					p.detach(old)
				}
				old.Close()
			}

			panes, layout := session.snapshotForAttach()
			infos := make([]proto.PaneInfo, 0, len(panes))
			for _, p := range panes {
				cols, rows := p.Size()
				infos = append(infos, proto.PaneInfo{ID: p.ID, Workspace: p.Workspace, Cols: cols, Rows: rows, Cwd: p.Cwd})
			}
			okPayload, _ := proto.Marshal(proto.AttachOk{Panes: infos, LayoutBlob: layout})
			cw.SendControl(proto.MsgAttachOk, okPayload)

			for _, p := range panes {
				p.attachTo(cw)
			}

		case proto.MsgCreatePane:
			if session == nil || cw == nil {
				log.Printf("glided: CreatePane before Attach")
				return
			}
			var cp proto.CreatePane
			if err := proto.DecodeControl(payload, &cp); err != nil {
				log.Printf("glided: bad CreatePane: %v", err)
				continue
			}
			id := session.allocPaneID()
			pane, err := spawnPane(id, cp.Workspace, cp.Cwd, cp.Cols, cp.Rows, s.RingCapacity)
			if err != nil {
				log.Printf("glided: spawnPane: %v", err)
				continue
			}
			pane.onExit = func(exitCode int) {
				session.removePane(pane.ID)
				if attached := session.Attached(); attached != nil {
					payload, _ := proto.Marshal(proto.PaneExited{PaneID: pane.ID, ExitCode: exitCode})
					attached.SendControl(proto.MsgPaneExited, payload)
				}
				if s.totalPaneCount() == 0 {
					s.Close()
				}
			}
			session.addPane(pane)
			pane.attachTo(cw)
			payload, _ := proto.Marshal(proto.PaneCreated{ID: id})
			cw.SendControl(proto.MsgPaneCreated, payload)

		case proto.MsgInput:
			if session == nil {
				continue
			}
			paneID, raw, err := proto.DecodeData(payload)
			if err != nil {
				continue
			}
			if p, ok := session.pane(paneID); ok {
				_, _ = p.Input(raw)
			}

		case proto.MsgResize:
			if session == nil {
				continue
			}
			var rs proto.Resize
			if err := proto.DecodeControl(payload, &rs); err != nil {
				continue
			}
			if p, ok := session.pane(rs.PaneID); ok {
				_ = p.Resize(rs.Cols, rs.Rows, rs.PixelW, rs.PixelH)
			}

		case proto.MsgClosePane:
			if session == nil {
				continue
			}
			var cp proto.ClosePane
			if err := proto.DecodeControl(payload, &cp); err != nil {
				continue
			}
			if p, ok := session.pane(cp.PaneID); ok {
				_ = p.Signal(syscall.SIGHUP)
			}

		case proto.MsgSaveLayout:
			if session == nil {
				continue
			}
			var sl proto.SaveLayout
			if err := proto.DecodeControl(payload, &sl); err != nil {
				continue
			}
			session.setLayout(sl.LayoutBlob)

		case proto.MsgDetach:
			return

		default:
			log.Printf("glided: unexpected message type %v", typ)
		}
	}
}
