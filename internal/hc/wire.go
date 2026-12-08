package hc

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// Framed wire protocol constants matching herdr-core/src/wire.rs.
const (
	HeaderSize    = 9
	MaxPayload    = 16 << 20 // 16 MiB
	InitialWindow = 256 * 1024

	FrameData           uint8 = 0 // channel 0: JSON-RPC; other channels: stream bytes
	FrameCredit         uint8 = 1 // u32 LE: bytes consumed by receiver
	FrameClose          uint8 = 2 // channel closed (JSON reason from core, empty from client)
	FrameResize         uint8 = 3 // u16 LE cols, u16 LE rows
	FrameFocus          uint8 = 4 // 1 gained focus, 0 lost focus
	FrameFacts          uint8 = 5 // JSON Display facts
	FrameAutomaticInput uint8 = 6 // terminal-generated reply bytes, not human activity
)

// Frame is a single decoded wire frame.
type Frame struct {
	Channel uint32
	Kind    uint8
	Payload []byte
}

// EncodeFrame encodes a single framed message into a byte slice.
func EncodeFrame(channel uint32, kind uint8, payload []byte) []byte {
	n := len(payload)
	if n < 0 || n > math.MaxUint32 {
		panic(fmt.Sprintf("hc wire: payload length %d exceeds uint32 frame header", n))
	}
	buf := make([]byte, HeaderSize+n)
	binary.LittleEndian.PutUint32(buf[0:4], channel)
	buf[4] = kind
	binary.LittleEndian.PutUint32(buf[5:9], uint32(n))
	copy(buf[HeaderSize:], payload)
	return buf
}

// ReadFrame reads a single framed message from r. Returns io.EOF on clean end between frames.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	ch := binary.LittleEndian.Uint32(hdr[0:4])
	kind := hdr[4]
	length := binary.LittleEndian.Uint32(hdr[5:9])
	if length > MaxPayload {
		return Frame{}, fmt.Errorf("hc wire: frame of %d bytes exceeds max %d", length, MaxPayload)
	}
	var payload []byte
	if length > 0 {
		payload = make([]byte, length)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Channel: ch, Kind: kind, Payload: payload}, nil
}

// EncodeResizePayload encodes cols and rows as two little-endian uint16 values.
func EncodeResizePayload(cols, rows uint16) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint16(b[0:2], cols)
	binary.LittleEndian.PutUint16(b[2:4], rows)
	return b[:]
}

// DecodeResizePayload decodes a 4-byte RESIZE payload.
func DecodeResizePayload(payload []byte) (cols, rows uint16, err error) {
	if len(payload) != 4 {
		return 0, 0, fmt.Errorf("hc wire: invalid resize payload length %d", len(payload))
	}
	return binary.LittleEndian.Uint16(payload[0:2]), binary.LittleEndian.Uint16(payload[2:4]), nil
}

// EncodeCreditPayload encodes a consumed byte count as uint32 LE.
func EncodeCreditPayload(n uint32) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], n)
	return b[:]
}
