package server

import "sync"

// Session has workspaces 1-9, each holding panes; the BSP layout tree
// itself is an opaque blob the client owns — the server just stores and
// returns it on attach.
type Session struct {
	mu         sync.Mutex
	name       string
	panes      map[uint32]*Pane
	nextPaneID uint32
	layoutBlob []byte
	attached   *connWriter
}

func newSession(name string) *Session {
	return &Session{name: name, panes: make(map[uint32]*Pane)}
}

func (s *Session) allocPaneID() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextPaneID++
	return s.nextPaneID
}

func (s *Session) addPane(p *Pane) {
	s.mu.Lock()
	s.panes[p.ID] = p
	s.mu.Unlock()
}

func (s *Session) removePane(id uint32) {
	s.mu.Lock()
	delete(s.panes, id)
	s.mu.Unlock()
}

func (s *Session) pane(id uint32) (*Pane, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.panes[id]
	return p, ok
}

func (s *Session) paneCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.panes)
}

func (s *Session) setLayout(blob []byte) {
	s.mu.Lock()
	s.layoutBlob = blob
	s.mu.Unlock()
}

func (s *Session) snapshotForAttach() (panes []*Pane, layout []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	panes = make([]*Pane, 0, len(s.panes))
	for _, p := range s.panes {
		panes = append(panes, p)
	}
	return panes, s.layoutBlob
}

func (s *Session) Attached() *connWriter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attached
}

// setAttached installs cw as the session's sole attached connection,
// returning whatever was attached before (nil if none), which the
// caller must detach and close.
func (s *Session) setAttached(cw *connWriter) *connWriter {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.attached
	s.attached = cw
	return old
}

// clearAttachedIf clears the session's attached connection if it is
// currently cw (a no-op if a newer attach already replaced it).
func (s *Session) clearAttachedIf(cw *connWriter) {
	s.mu.Lock()
	if s.attached == cw {
		s.attached = nil
	}
	s.mu.Unlock()
}

func (s *Session) allPanesForDetach() []*Pane {
	s.mu.Lock()
	defer s.mu.Unlock()
	panes := make([]*Pane, 0, len(s.panes))
	for _, p := range s.panes {
		panes = append(panes, p)
	}
	return panes
}
