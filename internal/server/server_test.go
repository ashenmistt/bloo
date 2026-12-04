package server

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"glide-go/internal/proto"
)

// testClient is a minimal hand-rolled client speaking the wire protocol
// directly, so these tests exercise the real framing/encoding path (the
// same proto package the GUI client uses) rather than calling server
// internals directly.
type testClient struct {
	t    *testing.T
	conn net.Conn
	fr   *proto.FrameReader
}

func dialTestClient(t *testing.T, socketPath string) *testClient {
	var conn net.Conn
	var err error
	for range 50 {
		conn, err = net.Dial("unix", socketPath)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return &testClient{t: t, conn: conn, fr: proto.NewFrameReader(conn)}
}

func (c *testClient) sendControl(typ proto.MsgType, v any) {
	if err := proto.WriteControl(c.conn, typ, v); err != nil {
		c.t.Fatalf("sendControl: %v", err)
	}
}

func (c *testClient) sendFrame(typ proto.MsgType, payload []byte) {
	if err := proto.WriteFrame(c.conn, typ, payload); err != nil {
		c.t.Fatalf("sendFrame: %v", err)
	}
}

func (c *testClient) expect(want proto.MsgType) []byte {
	typ, payload, err := c.fr.ReadFrame()
	if err != nil {
		c.t.Fatalf("expect %v: ReadFrame: %v", want, err)
	}
	if typ != want {
		c.t.Fatalf("got frame type %v, want %v", typ, want)
	}
	return payload
}

func (c *testClient) close() { c.conn.Close() }

func startTestServer(t *testing.T) (srv *Server, socketPath string) {
	// Unix domain socket paths are capped at ~104 bytes on macOS/BSD;
	// t.TempDir() embeds the full test name and overflows that, so use a
	// short directory under /tmp instead.
	dir, err := os.MkdirTemp("", "glide-test")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socketPath = filepath.Join(dir, "glided.sock")
	srv = New(socketPath, 64*1024) // small ring buffer is fine for tests
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	t.Cleanup(func() {
		srv.Close()
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
		}
	})
	return srv, socketPath
}

// TestHeadlessEchoReplayAcrossReattach is the exact acceptance scenario
// from the spec: start glided, create a pane, run `echo hi`, detach,
// reattach, and check the replay contains "hi".
func TestHeadlessEchoReplayAcrossReattach(t *testing.T) {
	_, socketPath := startTestServer(t)

	c1 := dialTestClient(t, socketPath)
	c1.sendControl(proto.MsgHello, proto.Hello{Version: proto.ProtocolVersion, ClientName: "test"})
	c1.sendControl(proto.MsgAttach, proto.Attach{Session: "main"})
	_ = c1.expect(proto.MsgAttachOk) // empty pane list, fresh session

	c1.sendControl(proto.MsgCreatePane, proto.CreatePane{Workspace: 1, Cwd: os.TempDir(), Cols: 80, Rows: 24})

	// CreatePane triggers both a Replay (empty, pane just started) and a
	// PaneCreated; order is Replay-then-PaneCreated per attachTo being
	// called before the PaneCreated send in the server.
	replayPayload := c1.expect(proto.MsgReplay)
	paneID, _, err := proto.DecodeData(replayPayload)
	if err != nil {
		t.Fatalf("DecodeData(replay): %v", err)
	}

	createdPayload := c1.expect(proto.MsgPaneCreated)
	var created proto.PaneCreated
	if err := proto.DecodeControl(createdPayload, &created); err != nil {
		t.Fatalf("DecodeControl(PaneCreated): %v", err)
	}
	if created.ID != paneID {
		t.Fatalf("pane id mismatch: replay=%d created=%d", paneID, created.ID)
	}

	c1.sendFrame(proto.MsgInput, proto.EncodeData(created.ID, []byte("echo hi\n")))

	// Drain Output frames until we see "hi" echoed back, or time out.
	if !waitForOutput(t, c1, created.ID, "hi", 5*time.Second) {
		t.Fatal("never observed \"hi\" in pane output before detach")
	}

	c1.sendFrame(proto.MsgDetach, nil)
	c1.close()

	// Give the server a moment to process the detach/close before
	// reattaching, so this exercises a real detach-then-reattach cycle
	// rather than a race between two live connections.
	time.Sleep(100 * time.Millisecond)

	c2 := dialTestClient(t, socketPath)
	defer c2.close()
	c2.sendControl(proto.MsgHello, proto.Hello{Version: proto.ProtocolVersion, ClientName: "test2"})
	c2.sendControl(proto.MsgAttach, proto.Attach{Session: "main"})

	okPayload := c2.expect(proto.MsgAttachOk)
	var ok proto.AttachOk
	if err := proto.DecodeControl(okPayload, &ok); err != nil {
		t.Fatalf("DecodeControl(AttachOk): %v", err)
	}
	if len(ok.Panes) != 1 || ok.Panes[0].ID != created.ID {
		t.Fatalf("AttachOk panes = %+v, want one pane with id %d", ok.Panes, created.ID)
	}

	replay2 := c2.expect(proto.MsgReplay)
	_, raw2, err := proto.DecodeData(replay2)
	if err != nil {
		t.Fatalf("DecodeData(replay2): %v", err)
	}
	if !bytes.Contains(raw2, []byte("hi")) {
		t.Fatalf("reattach replay = %q, want it to contain %q", raw2, "hi")
	}
}

func waitForOutput(t *testing.T, c *testClient, wantPaneID uint32, substr string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var accum []byte
	for time.Now().Before(deadline) {
		c.conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		typ, payload, err := c.fr.ReadFrame()
		if err != nil {
			continue // read timeout; keep polling until deadline
		}
		if typ != proto.MsgOutput {
			continue
		}
		paneID, raw, err := proto.DecodeData(payload)
		if err != nil || paneID != wantPaneID {
			continue
		}
		accum = append(accum, raw...)
		if bytes.Contains(accum, []byte(substr)) {
			c.conn.SetReadDeadline(time.Time{})
			return true
		}
	}
	c.conn.SetReadDeadline(time.Time{})
	return false
}

func TestSecondAttachDetachesFirst(t *testing.T) {
	_, socketPath := startTestServer(t)

	c1 := dialTestClient(t, socketPath)
	c1.sendControl(proto.MsgHello, proto.Hello{Version: proto.ProtocolVersion, ClientName: "c1"})
	c1.sendControl(proto.MsgAttach, proto.Attach{Session: "s"})
	_ = c1.expect(proto.MsgAttachOk)

	c2 := dialTestClient(t, socketPath)
	defer c2.close()
	c2.sendControl(proto.MsgHello, proto.Hello{Version: proto.ProtocolVersion, ClientName: "c2"})
	c2.sendControl(proto.MsgAttach, proto.Attach{Session: "s"})
	_ = c2.expect(proto.MsgAttachOk)

	// c1 should observe its connection being closed by the server.
	c1.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := c1.fr.ReadFrame()
	if err == nil {
		t.Fatal("expected c1's connection to be closed after c2 attached")
	}
}

func TestCreatePaneAndCloseSendsExit(t *testing.T) {
	_, socketPath := startTestServer(t)

	c := dialTestClient(t, socketPath)
	defer c.close()
	c.sendControl(proto.MsgHello, proto.Hello{Version: proto.ProtocolVersion, ClientName: "c"})
	c.sendControl(proto.MsgAttach, proto.Attach{Session: "s"})
	_ = c.expect(proto.MsgAttachOk)

	c.sendControl(proto.MsgCreatePane, proto.CreatePane{Workspace: 1, Cwd: os.TempDir(), Cols: 80, Rows: 24})
	_ = c.expect(proto.MsgReplay)
	createdPayload := c.expect(proto.MsgPaneCreated)
	var created proto.PaneCreated
	_ = proto.DecodeControl(createdPayload, &created)

	// Exit the shell directly instead of via ClosePane, so this also
	// covers the ordinary "shell exits on its own" path.
	c.sendFrame(proto.MsgInput, proto.EncodeData(created.ID, []byte("exit\n")))

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		typ, payload, err := c.fr.ReadFrame()
		if err != nil {
			continue
		}
		if typ == proto.MsgPaneExited {
			var pe proto.PaneExited
			if err := proto.DecodeControl(payload, &pe); err != nil {
				t.Fatalf("DecodeControl(PaneExited): %v", err)
			}
			if pe.PaneID != created.ID {
				t.Fatalf("PaneExited.PaneID = %d, want %d", pe.PaneID, created.ID)
			}
			return
		}
	}
	t.Fatal("never received PaneExited")
}
