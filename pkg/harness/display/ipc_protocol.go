package display

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
)

// Canonical binary IPC framing strictly matching nex-display/protocol/nex_display_ipc.h (Protocol v1):
//
// Wire header (8 bytes, little-endian):
//   [0..4] payload_len (u32 LE)
//   [4]    version     (u8 = 0x01)
//   [5]    msg_type    (u8)
//   [6..8] flags       (u16 LE)

const (
	IPCVersion       byte   = 0x01
	IPCHeaderLen            = 8
	MaxIPCPayloadLen uint32 = 32 * 1024 * 1024 // 32 MiB
)

// Runner -> Adaptor opcodes (0x01 - 0x3F).
const (
	MsgInit         byte = 0x01 // JSON
	MsgStop         byte = 0x02 // empty
	MsgResize       byte = 0x03 // JSON
	MsgSetBitrate   byte = 0x04 // u32 LE bps
	MsgForceIDR     byte = 0x05 // empty
	MsgSetFPS       byte = 0x06 // u16 LE fps
	MsgPauseStream  byte = 0x07 // u8 paused (0/1)
	MsgInputMouse   byte = 0x10 // 20B packed LE struct nex_ipc_mouse_event
	MsgInputKey     byte = 0x11 // JSON
	MsgInputText    byte = 0x12 // UTF-8 bytes
	MsgClipboardSet byte = 0x13 // UTF-8 bytes
	MsgSnapshotReq  byte = 0x20 // JSON
	MsgPing         byte = 0x30 // u64 LE ts_ns
)

// Adaptor -> Runner opcodes (0x81 - 0xBF).
const (
	MsgReady            byte = 0x81 // JSON
	MsgError            byte = 0x82 // JSON
	MsgGeometryChanged  byte = 0x83 // JSON
	MsgVideoAU          byte = 0x90 // 16B LE prefix + raw Annex-B/OBU
	MsgCursorShape      byte = 0x91 // JSON
	MsgClipboardChanged byte = 0x92 // UTF-8 bytes
	MsgSnapshotResp     byte = 0xA0 // 16B LE prefix + PNG bytes
	MsgPong             byte = 0xB0 // u64 LE ts_ns
)

// VIDEO_AU header flags bitmask.
const (
	VideoCodecMask uint16 = 0x0007
	VideoCodecH264 uint16 = 0x0001
	VideoCodecH265 uint16 = 0x0002
	VideoCodecAV1  uint16 = 0x0003
	VideoFlagIDR   uint16 = 0x0008
	VideoFlagHW    uint16 = 0x0010
)

// Mouse event types & buttons (nex_mouse_event_type / nex_mouse_button).
const (
	MouseMove  byte = 1
	MouseDown  byte = 2
	MouseUp    byte = 3
	MouseWheel byte = 4

	MouseBtnNone    byte = 0
	MouseBtnLeft    byte = 1
	MouseBtnMiddle  byte = 2
	MouseBtnRight   byte = 3
	MouseBtnBack    byte = 4
	MouseBtnForward byte = 5
)

// Modifier bitmask.
const (
	ModShift uint16 = 1 << 0
	ModCtrl  uint16 = 1 << 1
	ModAlt   uint16 = 1 << 2
	ModMeta  uint16 = 1 << 3
)

// IPCFrame represents a decoded 8-byte-header nex-display IPC message.
type IPCFrame struct {
	Version byte
	Type    byte
	Flags   uint16
	Payload []byte
}

// VideoPacket represents a decoded VIDEO_AU (0x90) frame.
type VideoPacket struct {
	Codec      string // "h264" | "h265" | "av1"
	Keyframe   bool
	Hardware   bool
	PTSUs      uint64
	DurationUs uint32
	Width      uint16
	Height     uint16
	Data       []byte
}

// MousePacket mirrors struct nex_ipc_mouse_event (20 bytes, LE).
type MousePacket struct {
	EventType byte
	Button    byte
	Modifiers uint16
	XNorm     float32
	YNorm     float32
	DeltaX    float32
	DeltaY    float32
}

func WriteIPCFrame(w io.Writer, msgType byte, flags uint16, payload []byte) error {
	if uint32(len(payload)) > MaxIPCPayloadLen {
		return fmt.Errorf("nex-display ipc: payload too large (%d bytes)", len(payload))
	}
	var hdr [IPCHeaderLen]byte
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	hdr[4] = IPCVersion
	hdr[5] = msgType
	binary.LittleEndian.PutUint16(hdr[6:8], flags)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func WriteIPCJSON(w io.Writer, msgType byte, flags uint16, v any) error {
	var raw []byte
	if v != nil {
		var err error
		raw, err = json.Marshal(v)
		if err != nil {
			return err
		}
	}
	return WriteIPCFrame(w, msgType, flags, raw)
}

func ReadIPCFrame(r io.Reader) (IPCFrame, error) {
	var hdr [IPCHeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return IPCFrame{}, err
	}
	pLen := binary.LittleEndian.Uint32(hdr[0:4])
	ver := hdr[4]
	msgType := hdr[5]
	flags := binary.LittleEndian.Uint16(hdr[6:8])
	if ver != IPCVersion {
		return IPCFrame{}, fmt.Errorf("nex-display ipc: unsupported protocol version 0x%02x", ver)
	}
	if pLen > MaxIPCPayloadLen {
		return IPCFrame{}, fmt.Errorf("nex-display ipc: payload exceeds limit (%d)", pLen)
	}
	var payload []byte
	if pLen > 0 {
		payload = make([]byte, pLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return IPCFrame{}, err
		}
	}
	return IPCFrame{Version: ver, Type: msgType, Flags: flags, Payload: payload}, nil
}

func EncodeMousePacket(m MousePacket) []byte {
	buf := make([]byte, 20)
	buf[0] = m.EventType
	buf[1] = m.Button
	binary.LittleEndian.PutUint16(buf[2:4], m.Modifiers)
	binary.LittleEndian.PutUint32(buf[4:8], math.Float32bits(m.XNorm))
	binary.LittleEndian.PutUint32(buf[8:12], math.Float32bits(m.YNorm))
	binary.LittleEndian.PutUint32(buf[12:16], math.Float32bits(m.DeltaX))
	binary.LittleEndian.PutUint32(buf[16:20], math.Float32bits(m.DeltaY))
	return buf
}

func DecodeMousePacket(payload []byte) (MousePacket, error) {
	if len(payload) < 20 {
		return MousePacket{}, errors.New("nex-display ipc: mouse packet too short")
	}
	return MousePacket{
		EventType: payload[0],
		Button:    payload[1],
		Modifiers: binary.LittleEndian.Uint16(payload[2:4]),
		XNorm:     math.Float32frombits(binary.LittleEndian.Uint32(payload[4:8])),
		YNorm:     math.Float32frombits(binary.LittleEndian.Uint32(payload[8:12])),
		DeltaX:    math.Float32frombits(binary.LittleEndian.Uint32(payload[12:16])),
		DeltaY:    math.Float32frombits(binary.LittleEndian.Uint32(payload[16:20])),
	}, nil
}

func EncodeVideoAU(p VideoPacket) (uint16, []byte) {
	var flags uint16
	switch p.Codec {
	case "h265", "hevc":
		flags |= VideoCodecH265
	case "av1":
		flags |= VideoCodecAV1
	default:
		flags |= VideoCodecH264
	}
	if p.Keyframe {
		flags |= VideoFlagIDR
	}
	if p.Hardware {
		flags |= VideoFlagHW
	}
	buf := make([]byte, 16+len(p.Data))
	binary.LittleEndian.PutUint64(buf[0:8], p.PTSUs)
	binary.LittleEndian.PutUint32(buf[8:12], p.DurationUs)
	binary.LittleEndian.PutUint16(buf[12:14], p.Width)
	binary.LittleEndian.PutUint16(buf[14:16], p.Height)
	copy(buf[16:], p.Data)
	return flags, buf
}

func DecodeVideoAU(flags uint16, payload []byte) (VideoPacket, error) {
	if len(payload) < 16 {
		return VideoPacket{}, errors.New("nex-display ipc: VIDEO_AU payload too short")
	}
	codec := "h264"
	switch flags & VideoCodecMask {
	case VideoCodecH265:
		codec = "h265"
	case VideoCodecAV1:
		codec = "av1"
	}
	return VideoPacket{
		Codec:      codec,
		Keyframe:   (flags & VideoFlagIDR) != 0,
		Hardware:   (flags & VideoFlagHW) != 0,
		PTSUs:      binary.LittleEndian.Uint64(payload[0:8]),
		DurationUs: binary.LittleEndian.Uint32(payload[8:12]),
		Width:      binary.LittleEndian.Uint16(payload[12:14]),
		Height:     binary.LittleEndian.Uint16(payload[14:16]),
		Data:       payload[16:],
	}, nil
}

func EncodeSnapshotResp(reqID uint32, res SnapshotResult) []byte {
	buf := make([]byte, 16+len(res.Data))
	binary.LittleEndian.PutUint32(buf[0:4], reqID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(res.LogicalWidth))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(res.LogicalHeight))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(res.Width))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(res.Height))
	scale := float32(res.ScaleFactor)
	if scale <= 0 {
		scale = 1.0
	}
	binary.LittleEndian.PutUint32(buf[12:16], math.Float32bits(scale))
	copy(buf[16:], res.Data)
	return buf
}

func DecodeSnapshotResp(payload []byte) (uint32, SnapshotResult, error) {
	if len(payload) < 16 {
		return 0, SnapshotResult{}, errors.New("nex-display ipc: SNAPSHOT_RESP payload too short")
	}
	reqID := binary.LittleEndian.Uint32(payload[0:4])
	lw := int(binary.LittleEndian.Uint16(payload[4:6]))
	lh := int(binary.LittleEndian.Uint16(payload[6:8]))
	iw := int(binary.LittleEndian.Uint16(payload[8:10]))
	ih := int(binary.LittleEndian.Uint16(payload[10:12]))
	scale := float64(math.Float32frombits(binary.LittleEndian.Uint32(payload[12:16])))
	if scale <= 0 {
		scale = 1.0
	}
	return reqID, SnapshotResult{
		Format:        "png",
		LogicalWidth:  lw,
		LogicalHeight: lh,
		Width:         iw,
		Height:        ih,
		ScaleFactor:   scale,
		Data:          payload[16:],
	}, nil
}
