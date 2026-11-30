package native

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
)

// scriptedPeer exercises the native wire through its private server codec.
type scriptedPeer struct {
	t        testing.TB
	conn     net.Conn
	frames   *serverFrames
	requests <-chan []byte
}

func newScriptedPeer(t testing.TB, serve func(peer *scriptedPeer)) string {
	t.Helper()
	requests := make(chan []byte, 32)
	srv := startRawServer(t, func(t testing.TB, r *http.Request, rw *bufio.ReadWriter, conn net.Conn) {
		writeUpgradeAccept(t, rw, r)
		frames := &serverFrames{t: t, conn: conn, br: rw.Reader}
		go func() {
			defer close(requests)
			reader := newFrameReader(rw.Reader, serverSide, 1<<20)
			for {
				frame, err := reader.readFrame()
				if err != nil {
					return
				}
				switch frame.opcode {
				case opClose:
					return
				case opText, opBinary:
					requests <- append([]byte(nil), frame.payload...)
				}
			}
		}()
		serve(&scriptedPeer{t: t, conn: conn, frames: frames, requests: requests})
	})
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func (p *scriptedPeer) writeFrame(frame []byte) {
	p.t.Helper()
	p.frames.write(true, opText, frame)
}

func (p *scriptedPeer) respond(request []byte, result string) {
	p.writeFrame([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, requestID(request), result)))
}

func (p *scriptedPeer) respondError(request []byte, code int, message, data string) {
	p.writeFrame([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%q%s}}`, requestID(request), code, message, data)))
}

func requestID(request []byte) string {
	var wire struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(request, &wire)
	return string(wire.ID)
}
