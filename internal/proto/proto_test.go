package proto

import (
	"bytes"
	"testing"
)

func TestControlRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := Hello{Version: ProtocolVersion, ClientName: "glide-test"}
	if err := WriteControl(&buf, MsgHello, in); err != nil {
		t.Fatalf("WriteControl: %v", err)
	}

	typ, payload, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if typ != MsgHello {
		t.Fatalf("type = %v, want MsgHello", typ)
	}

	var out Hello
	if err := DecodeControl(payload, &out); err != nil {
		t.Fatalf("DecodeControl: %v", err)
	}
	if out != in {
		t.Fatalf("round trip mismatch: got %+v, want %+v", out, in)
	}
}

func TestAttachOkRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := AttachOk{
		Panes: []PaneInfo{
			{ID: 1, Workspace: 1, Cols: 80, Rows: 24, Cwd: "/tmp"},
			{ID: 2, Workspace: 1, Cols: 120, Rows: 40, Cwd: "/home"},
		},
		LayoutBlob: []byte{0xDE, 0xAD, 0xBE, 0xEF},
	}
	if err := WriteControl(&buf, MsgAttachOk, in); err != nil {
		t.Fatalf("WriteControl: %v", err)
	}
	typ, payload, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if typ != MsgAttachOk {
		t.Fatalf("type = %v, want MsgAttachOk", typ)
	}
	var out AttachOk
	if err := DecodeControl(payload, &out); err != nil {
		t.Fatalf("DecodeControl: %v", err)
	}
	if len(out.Panes) != 2 || out.Panes[1].Cwd != "/home" {
		t.Fatalf("got %+v", out)
	}
	if !bytes.Equal(out.LayoutBlob, in.LayoutBlob) {
		t.Fatalf("layout blob mismatch: got %x, want %x", out.LayoutBlob, in.LayoutBlob)
	}
}

func TestDataMessageRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	raw := []byte("hello from the pty\x1b[31m colors \x1b[0m")
	payload := EncodeData(42, raw)
	if err := WriteFrame(&buf, MsgOutput, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	typ, gotPayload, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if typ != MsgOutput {
		t.Fatalf("type = %v, want MsgOutput", typ)
	}
	paneID, gotRaw, err := DecodeData(gotPayload)
	if err != nil {
		t.Fatalf("DecodeData: %v", err)
	}
	if paneID != 42 {
		t.Fatalf("paneID = %d, want 42", paneID)
	}
	if !bytes.Equal(gotRaw, raw) {
		t.Fatalf("raw mismatch: got %q, want %q", gotRaw, raw)
	}
}

func TestMultipleFramesOnStream(t *testing.T) {
	var buf bytes.Buffer
	_ = WriteControl(&buf, MsgHello, Hello{Version: 1, ClientName: "a"})
	_ = WriteFrame(&buf, MsgOutput, EncodeData(1, []byte("x")))
	_ = WriteFrame(&buf, MsgDetach, nil)

	fr := NewFrameReader(&buf)

	typ, _, err := fr.ReadFrame()
	if err != nil || typ != MsgHello {
		t.Fatalf("frame1: typ=%v err=%v", typ, err)
	}
	typ, payload, err := fr.ReadFrame()
	if err != nil || typ != MsgOutput {
		t.Fatalf("frame2: typ=%v err=%v", typ, err)
	}
	if _, raw, _ := DecodeData(payload); string(raw) != "x" {
		t.Fatalf("frame2 payload = %q", raw)
	}
	typ, payload, err = fr.ReadFrame()
	if err != nil || typ != MsgDetach || len(payload) != 0 {
		t.Fatalf("frame3: typ=%v payload=%v err=%v", typ, payload, err)
	}
}

func TestDecodeDataTooShort(t *testing.T) {
	if _, _, err := DecodeData([]byte{1, 2}); err == nil {
		t.Fatal("expected error for too-short payload")
	}
}

func TestReadFrameRejectsOversized(t *testing.T) {
	var buf bytes.Buffer
	hdr := make([]byte, 4)
	// Claim a length larger than MaxFrameLen.
	big := uint32(MaxFrameLen) + 1
	hdr[0] = byte(big >> 24)
	hdr[1] = byte(big >> 16)
	hdr[2] = byte(big >> 8)
	hdr[3] = byte(big)
	buf.Write(hdr)
	if _, _, err := ReadFrame(&buf); err != ErrFrameTooLarge {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
}
