package wstest

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
)

// Frame is a decoded observation of a scripted peer's wire traffic.
// This fixture is not a WebSocket protocol validator.
type Frame struct {
	FIN     bool
	Opcode  byte
	Payload []byte
}

type FrameReader struct {
	reader *bufio.Reader
	limit  int64
}

func NewFrameReader(reader *bufio.Reader, limit int64) *FrameReader {
	return &FrameReader{reader: reader, limit: limit}
}

func (r *FrameReader) ReadFrame() (Frame, error) {
	var header [2]byte
	if _, err := io.ReadFull(r.reader, header[:]); err != nil {
		return Frame{}, err
	}
	n := uint64(header[1] & 127)
	if n == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r.reader, ext[:]); err != nil {
			return Frame{}, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	} else if n == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(r.reader, ext[:]); err != nil {
			return Frame{}, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > uint64(r.limit) {
		return Frame{}, fmt.Errorf("wstest: observed frame too large: %d", n)
	}
	var mask [4]byte
	if header[1]&128 != 0 {
		if _, err := io.ReadFull(r.reader, mask[:]); err != nil {
			return Frame{}, err
		}
	}
	body := make([]byte, int(n))
	if _, err := io.ReadFull(r.reader, body); err != nil {
		return Frame{}, err
	}
	if header[1]&128 != 0 {
		for i := range body {
			body[i] ^= mask[i%4]
		}
	}
	return Frame{FIN: header[0]&128 != 0, Opcode: header[0] & 15, Payload: body}, nil
}

func (r *FrameReader) ReadMessage() (byte, []byte, error) {
	var body []byte
	var kind byte
	for {
		frame, err := r.ReadFrame()
		if err != nil {
			return 0, nil, err
		}
		if kind == 0 {
			kind = frame.Opcode
		}
		body = append(body, frame.Payload...)
		if frame.FIN {
			return kind, body, nil
		}
	}
}

// ServerFrame builds deliberately valid or invalid scripted server traffic.
func ServerFrame(fin bool, opcode byte, body []byte) []byte {
	return frameBytes(fin, opcode, body, nil)
}

func ClientFrame(fin bool, opcode byte, body []byte, mask [4]byte) []byte {
	return frameBytes(fin, opcode, body, &mask)
}

func frameBytes(fin bool, opcode byte, body []byte, mask *[4]byte) []byte {
	first := opcode
	if fin {
		first |= 128
	}
	wire := make([]byte, 0, 14+len(body))
	wire = append(wire, first)
	masked := byte(0)
	if mask != nil {
		masked = 128
	}
	switch {
	case len(body) < 126:
		wire = append(wire, masked|byte(len(body)))
	case len(body) <= 65535:
		wire = append(wire, masked|126)
		wire = binary.BigEndian.AppendUint16(wire, uint16(len(body)))
	default:
		wire = append(wire, masked|127)
		wire = binary.BigEndian.AppendUint64(wire, uint64(len(body)))
	}
	if mask != nil {
		wire = append(wire, mask[:]...)
	}
	start := len(wire)
	wire = append(wire, body...)
	if mask != nil {
		for i := range body {
			wire[start+i] ^= mask[i%4]
		}
	}
	return wire
}

// PipeUpgrade completes a real client library's HTTP opening handshake.
func PipeUpgrade(peer net.Conn) error {
	request, err := http.ReadRequest(bufio.NewReader(peer))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(peer, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", Accept(request.Header.Get("Sec-WebSocket-Key")))
	return err
}

// ReadData retains the message kind so scripted RPC peers can reject binary
// requests just as the original library-backed fixtures did.
func (c *ServerConn) ReadData(ctx context.Context) (byte, []byte, error) {
	stop := context.AfterFunc(ctx, func() { _ = c.conn.Close() })
	defer stop()
	var body []byte
	var kind byte
	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch opcode {
		case 0, 1, 2:
			if kind == 0 {
				kind = opcode
			}
			body = append(body, payload...)
			if fin {
				return kind, body, nil
			}
		case 8:
			return 0, nil, errClosed
		case 9:
			if err := c.writeFrame(10, payload); err != nil {
				return 0, nil, err
			}
		}
	}
}

func (c *ServerConn) WriteTextContext(ctx context.Context, body []byte) error {
	stop := context.AfterFunc(ctx, func() { _ = c.conn.Close() })
	defer stop()
	return c.WriteText(body)
}

func (c *ServerConn) WriteClose(ctx context.Context, code uint16, reason string) error {
	stop := context.AfterFunc(ctx, func() { _ = c.conn.Close() })
	defer stop()
	body := binary.BigEndian.AppendUint16(nil, code)
	body = append(body, reason...)
	if err := c.writeFrame(8, body); err != nil {
		return err
	}
	_, _, err := c.ReadData(ctx)
	if errors.Is(err, errClosed) {
		return nil
	}
	return err
}
