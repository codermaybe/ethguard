//go:build coder_candidate

package native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/internal/transport"
)

// These are candidate requirements, not new expectations for the pinned wire
// matrix. Run with a temporary modfile replacing coder with the patched copy.
func TestCoderCandidateRejectsInvalidPeerFrames(t *testing.T) {
	badReason := []byte("candidate-close-reason-must-not-echo\xff")
	cases := []struct {
		name string
		wire []byte
		code int
	}{
		{
			name: "masked_server_text",
			// A zero mask keeps the text valid in the unpatched client, which
			// incorrectly delivers it rather than rejecting the mask direction.
			wire: rawClientFrame(true, opText, []byte("candidate-masked-payload-must-not-escape"), [4]byte{}),
			code: closeProtocolError,
		},
		{
			name: "invalid_close_reason",
			wire: rawServerFrame(true, opClose, append([]byte{0x03, 0xe8}, badReason...)),
			code: closeInvalidPayloadData,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				got := candidateParseExchange(t, p, tc.wire, tc.code)
				if got.body != nil || !errors.Is(got.err, transport.ErrConnectionClosed) || errors.Is(got.err, transport.ErrBodyTooLarge) {
					t.Fatalf("invalid peer frame read=(%q, %v), want no payload and terminal connection sentinel", got.body, got.err)
				}
				if bytes.Contains(got.closePayload, badReason) {
					t.Fatal("invalid close reason was echoed to the peer")
				}
				body, err := p.conn.ReadMessage()
				if body != nil || !errors.Is(err, got.err) {
					t.Fatalf("terminal read resumed: (%q, %v)", body, err)
				}
			})
		})
	}
}

func TestCoderCandidateRejectsDeclaredOversizeBeforePayload(t *testing.T) {
	cases := []struct {
		name  string
		limit int64
		wire  []byte
	}{
		{"first_frame_limit_plus_one", 16, []byte{0x81, 17}},
		{"first_frame_extended_length", 16, binary.BigEndian.AppendUint64([]byte{0x81, 127}, 65536)},
		{"continuation_remaining_plus_one", 16, append(rawServerFrame(false, opText, []byte("0123456789")), 0x80, 7)},
		{"continuation_nonfinal_remaining_plus_one", 16, append(rawServerFrame(false, opText, []byte("0123456789")), 0x00, 7)},
		{"zero_limit_nonempty", 0, []byte{0x81, 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				p.conn.(*coderMessageConn).conn.SetReadLimit(tc.limit)
				// Only the rejecting frame's header is sent. A payload-based
				// check cannot settle; neither a deadline nor EOF supplies it.
				got := candidateParseExchange(t, p, tc.wire, closeMessageTooBig)
				if got.body != nil || !errors.Is(got.err, transport.ErrBodyTooLarge) || !errors.Is(got.err, transport.ErrConnectionClosed) {
					t.Fatalf("header-only read=(%q, %v), want both fixed limit/connection sentinels", got.body, got.err)
				}
			})
		})
	}
}

func TestCoderCandidateReadLimitBoundaries(t *testing.T) {
	cases := []struct {
		name  string
		limit int64
		want  string
		wire  []byte
	}{
		{"exact_single_frame", 16, "0123456789abcdef", rawServerFrame(true, opText, []byte("0123456789abcdef"))},
		{"exact_fragmented", 16, "0123456789abcdef", append(rawServerFrame(false, opText, []byte("0123456789")), rawServerFrame(true, opContinuation, []byte("abcdef"))...)},
		{"exact_with_empty_final", 16, "0123456789abcdef", append(rawServerFrame(false, opText, []byte("0123456789abcdef")), rawServerFrame(true, opContinuation, nil)...)},
		{"zero_limit_empty", 0, "", rawServerFrame(true, opText, nil)},
		{"unlimited", -1, "0123456789abcdef0123456789abcdef0123456789abcdef", rawServerFrame(true, opText, []byte("0123456789abcdef0123456789abcdef0123456789abcdef"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 16)
				p.conn.(*coderMessageConn).conn.SetReadLimit(tc.limit)
				written := make(chan error, 1)
				go func() { _, err := p.peer.Write(tc.wire); written <- err }()
				body, err := p.conn.ReadMessage()
				if err != nil || string(body) != tc.want {
					t.Fatalf("boundary read=(%q, %v), want %q", body, err, tc.want)
				}
				synctest.Wait()
				if err := messageContractSettled(t, written); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

type candidateParseResult struct {
	body         []byte
	err          error
	closePayload []byte
}

func candidateParseExchange(t *testing.T, p *messageContractPair, wire []byte, code int) candidateParseResult {
	t.Helper()
	read := make(chan candidateParseResult, 1)
	go func() {
		body, err := p.conn.ReadMessage()
		read <- candidateParseResult{body: body, err: err}
	}()
	type peerClose struct {
		frame frame
		err   error
	}
	closed := make(chan peerClose, 1)
	go func() { f, err := p.reader.readFrame(); closed <- peerClose{f, err} }()
	written := make(chan struct{})
	go func() { _, _ = p.peer.Write(wire); close(written) }()
	synctest.Wait()
	// In the original release header-only oversize blocks here; masked text
	// instead settles with a successful body and no peer close. Neither passes.
	got := messageContractSettled(t, read)
	peer := messageContractSettled(t, closed)
	if peer.err != nil || peer.frame.opcode != opClose {
		t.Fatalf("peer did not receive a real close frame: (%#x, %v)", peer.frame.opcode, peer.err)
	}
	closeErr, err := parseCloseFrame(peer.frame.payload)
	if err != nil || closeErr.Code != code {
		t.Fatalf("peer close=(%d, %v), want valid UTF-8 close %d", closeErr.Code, err, code)
	}
	got.closePayload = peer.frame.payload
	messageContractSettled(t, written)
	return got
}
