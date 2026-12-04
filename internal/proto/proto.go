// Package proto implements Glide's wire protocol: length-prefixed frames
// over a Unix socket. Control messages are msgpack-encoded structs; data
// messages (Input/Output/Replay) carry a pane id header followed by raw
// bytes that are never re-encoded.
package proto

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/vmihailenco/msgpack/v5"
)

type MsgType uint8

const (
	MsgHello MsgType = iota + 1
	MsgAttach
	MsgAttachOk
	MsgReplay
	MsgCreatePane
	MsgPaneCreated
	MsgInput
	MsgOutput
	MsgResize
	MsgClosePane
	MsgPaneExited
	MsgSaveLayout
	MsgDetach
)

func (t MsgType) String() string {
	switch t {
	case MsgHello:
		return "Hello"
	case MsgAttach:
		return "Attach"
	case MsgAttachOk:
		return "AttachOk"
	case MsgReplay:
		return "Replay"
	case MsgCreatePane:
		return "CreatePane"
	case MsgPaneCreated:
		return "PaneCreated"
	case MsgInput:
		return "Input"
	case MsgOutput:
		return "Output"
	case MsgResize:
		return "Resize"
	case MsgClosePane:
		return "ClosePane"
	case MsgPaneExited:
		return "PaneExited"
	case MsgSaveLayout:
		return "SaveLayout"
	case MsgDetach:
		return "Detach"
	default:
		return fmt.Sprintf("MsgType(%d)", uint8(t))
	}
}

// ProtocolVersion is bumped whenever the wire format changes incompatibly.
const ProtocolVersion = 1

// MaxFrameLen guards against a corrupt/hostile peer claiming an absurd
// frame length and exhausting memory.
const MaxFrameLen = 256 << 20 // 256 MiB

var ErrFrameTooLarge = errors.New("proto: frame exceeds MaxFrameLen")

// ---- control payloads (msgpack) ----

type Hello struct {
	Version    int    `msgpack:"version"`
	ClientName string `msgpack:"client_name"`
}

type Attach struct {
	Session string `msgpack:"session"`
}

type PaneInfo struct {
	ID        uint32 `msgpack:"id"`
	Workspace int    `msgpack:"workspace"`
	Cols      int    `msgpack:"cols"`
	Rows      int    `msgpack:"rows"`
	Cwd       string `msgpack:"cwd"`
}

type AttachOk struct {
	Panes      []PaneInfo `msgpack:"panes"`
	LayoutBlob []byte     `msgpack:"layout_blob"`
}

// Replay is a data message: pane id header + raw buffered bytes. It is
// encoded manually (see EncodeData/DecodeData), not via msgpack, because
// Output bytes must never be re-encoded.

type CreatePane struct {
	Workspace int    `msgpack:"workspace"`
	Cwd       string `msgpack:"cwd"`
	Cols      int    `msgpack:"cols"`
	Rows      int    `msgpack:"rows"`
	SplitFrom uint32 `msgpack:"split_from"` // 0 = no split parent
}

type PaneCreated struct {
	ID uint32 `msgpack:"id"`
}

type Resize struct {
	PaneID uint32 `msgpack:"pane_id"`
	Cols   int    `msgpack:"cols"`
	Rows   int    `msgpack:"rows"`
	PixelW int    `msgpack:"pixel_w"`
	PixelH int    `msgpack:"pixel_h"`
}

type ClosePane struct {
	PaneID uint32 `msgpack:"pane_id"`
}

type PaneExited struct {
	PaneID   uint32 `msgpack:"pane_id"`
	ExitCode int    `msgpack:"exit_code"`
}

type SaveLayout struct {
	LayoutBlob []byte `msgpack:"layout_blob"`
}

// Detach has no payload.

// ---- data message header (pane id + raw bytes) ----

// DataHeader is the fixed header prefixed to Input/Output/Replay payloads.
// Layout: u32 pane id (big-endian), followed immediately by raw bytes.
const dataHeaderLen = 4

// EncodeData builds the payload for a data message: pane id + raw bytes,
// with zero re-encoding of the raw bytes themselves.
func EncodeData(paneID uint32, raw []byte) []byte {
	buf := make([]byte, dataHeaderLen+len(raw))
	binary.BigEndian.PutUint32(buf[0:4], paneID)
	copy(buf[dataHeaderLen:], raw)
	return buf
}

// DecodeData splits a data message payload back into pane id and raw bytes.
// The returned slice aliases payload; callers must not mutate payload
// afterward if they intend to use the raw bytes beyond that point.
func DecodeData(payload []byte) (paneID uint32, raw []byte, err error) {
	if len(payload) < dataHeaderLen {
		return 0, nil, fmt.Errorf("proto: data payload too short (%d bytes)", len(payload))
	}
	paneID = binary.BigEndian.Uint32(payload[0:4])
	raw = payload[dataHeaderLen:]
	return paneID, raw, nil
}

// ---- framing ----

// WriteFrame writes one length-prefixed frame: u32 length (of type+payload,
// big-endian) | u8 type | payload.
func WriteFrame(w io.Writer, t MsgType, payload []byte) error {
	length := uint32(1 + len(payload))
	hdr := make([]byte, 5)
	binary.BigEndian.PutUint32(hdr[0:4], length)
	hdr[4] = byte(t)
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// Marshal msgpack-encodes a control payload. Exposed so callers that
// need to enqueue a frame asynchronously (e.g. onto a buffered channel)
// can encode first and write later.
func Marshal(v any) ([]byte, error) {
	return msgpack.Marshal(v)
}

// WriteControl msgpack-encodes v and writes it as a control frame.
func WriteControl(w io.Writer, t MsgType, v any) error {
	payload, err := Marshal(v)
	if err != nil {
		return err
	}
	return WriteFrame(w, t, payload)
}

// ReadFrame reads the next length-prefixed frame from r. r should be
// buffered (e.g. *bufio.Reader) for reasonable performance.
func ReadFrame(r io.Reader) (MsgType, []byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(hdr[:])
	if length == 0 {
		return 0, nil, fmt.Errorf("proto: zero-length frame")
	}
	if length > MaxFrameLen {
		return 0, nil, ErrFrameTooLarge
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return MsgType(body[0]), body[1:], nil
}

// DecodeControl msgpack-decodes payload into v.
func DecodeControl(payload []byte, v any) error {
	return msgpack.Unmarshal(payload, v)
}

// FrameReader is a small convenience wrapper pairing a buffered reader
// with ReadFrame, so callers don't have to remember to buffer.
type FrameReader struct {
	br *bufio.Reader
}

func NewFrameReader(r io.Reader) *FrameReader {
	return &FrameReader{br: bufio.NewReaderSize(r, 64*1024)}
}

func (f *FrameReader) ReadFrame() (MsgType, []byte, error) {
	return ReadFrame(f.br)
}
