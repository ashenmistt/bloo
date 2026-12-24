package server

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"bloo/internal/proto"
)

func (c *testClient) attach() {
	c.sendControl(proto.MsgHello, proto.Hello{Version: proto.ProtocolVersion})
	c.sendControl(proto.MsgAttach, proto.Attach{Session: "s"})
	c.expect(proto.MsgAttachOk)
}

// newPane returns once the shell runs.
func (c *testClient) newPane() uint32 {
	c.t.Helper()
	c.sendControl(proto.MsgCreatePane, proto.CreatePane{Workspace: 1, Cwd: os.TempDir(), Cols: 80, Rows: 24})
	id, _, _ := proto.DecodeData(c.expect(proto.MsgReplay))
	c.typeInto(id, "echo rea''dy\n")
	c.waitOutput(id, "ready", 5*time.Second)
	return id
}

func (c *testClient) typeInto(id uint32, s string) {
	c.sendFrame(proto.MsgInput, proto.EncodeData(id, []byte(s)))
}

// waitOutput fails once the pane has been quiet for timeout: a shell can be
// slow to work through a paste, but it must not stop.
func (c *testClient) waitOutput(id uint32, want string, timeout time.Duration) {
	c.t.Helper()
	c.conn.SetReadDeadline(time.Now().Add(timeout))
	defer c.conn.SetReadDeadline(time.Time{})
	var got []byte
	for !bytes.Contains(got, []byte(want)) {
		typ, payload, err := c.fr.ReadFrame()
		if err != nil {
			c.t.Fatalf("waiting for %q from pane %d: %v; got %d bytes ending %q", want, id, err, len(got), got[max(len(got)-300, 0):])
		}
		if from, data, _ := proto.DecodeData(payload); typ == proto.MsgOutput && from == id {
			got = append(got, data...)
			c.conn.SetReadDeadline(time.Now().Add(timeout))
		}
	}
}

func TestPasteIntoBusyPaneDoesNotBlockOthers(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	_, sock := startTestServer(t)
	c := dialTestClient(t, sock)
	defer c.close()
	c.attach()
	busy, other := c.newPane(), c.newPane()

	c.typeInto(busy, "sleep 3\n")
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	c.typeInto(busy, strings.Repeat(": pasted line\n", 1500)+"echo pas''ted\n")
	c.typeInto(other, "echo al''ive\n")
	c.waitOutput(other, "alive", 1500*time.Millisecond)
	t.Logf("other pane answered after %v", time.Since(start))
	c.waitOutput(busy, "pasted\r\n", 5*time.Second) // and nothing is lost
}

func TestReplayComesBeforeOutput(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	srv, sock := startTestServer(t)
	srv.RingCapacity = 4 << 20
	first := dialTestClient(t, sock)
	first.attach()
	id := first.newPane()
	first.typeInto(id, "yes 0123456789012345678901234567890123456789\n")
	go func() {
		for {
			if _, _, err := first.fr.ReadFrame(); err != nil {
				return
			}
		}
	}()
	time.Sleep(time.Second)
	for i := range 200 {
		c := dialTestClient(t, sock)
		c.attach()
		if typ, _, err := c.fr.ReadFrame(); err != nil || typ != proto.MsgReplay {
			t.Fatalf("attach %d: first frame is %v (%v), want the replay", i, typ, err)
		}
		c.close()
	}
}

// A client that stops reading mid-attach must not lock out the next one.
func TestAttachReplacesStuckClient(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	_, sock := startTestServer(t)
	stuck := dialTestClient(t, sock)
	defer stuck.close()
	stuck.attach()
	id := stuck.newPane()
	stuck.typeInto(id, "yes\n")
	time.Sleep(time.Second) // its queue is full by now
	stuck.sendControl(proto.MsgAttach, proto.Attach{Session: "s"})
	time.Sleep(200 * time.Millisecond)

	c := dialTestClient(t, sock)
	defer c.close()
	c.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	c.attach()
	c.expect(proto.MsgReplay)
}
