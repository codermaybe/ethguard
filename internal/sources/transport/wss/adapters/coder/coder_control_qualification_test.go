package coder_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	coder "github.com/coder/websocket"
)

// These probes call the real native connection, not the MessageConn adapter.
// A sticky bufio failure can fence subsequent raw writes without physically
// retiring the transport; the observations below keep those facts separate.
// They do not pin v1.8.15's missing callback join, so the same control probes can
// run against the isolated candidate. Candidate-only assertions live separately.
type coderControlCase struct {
	name     string
	incoming []byte
	opcode   byte
	payload  []byte
}

func coderControlCases() []coderControlCase {
	closePayload := binary.BigEndian.AppendUint16(nil, uint16(coder.StatusNormalClosure))
	closePayload = append(closePayload, "control qualification"...)
	protocolPayload := binary.BigEndian.AppendUint16(nil, uint16(coder.StatusProtocolError))
	protocolPayload = append(protocolPayload, "received header with unexpected rsv bits set: false:true:false"...)
	return []coderControlCase{
		{name: "close_reply", incoming: wstest.ServerFrame(true, opClose, closePayload), opcode: opClose, payload: closePayload},
		{name: "protocol_error_reply", incoming: []byte{0xa1, 0}, opcode: opClose, payload: protocolPayload},
	}
}

func coderControlTimeoutCases() []coderControlCase {
	return append([]coderControlCase{
		{name: "automatic_pong", incoming: wstest.ServerFrame(true, opPing, []byte("internal timeout")), opcode: opPong, payload: []byte("internal timeout")},
	}, coderControlCases()...)
}

type coderControlRead struct {
	kind coder.MessageType
	body []byte
	err  error
}

// Observe the real pipe Close return, independently of the beforeClose gate.
// Native close-reply and competing-close paths contend on closeMu; synctest
// cannot establish quiescence while a sync.Mutex waiter is intentionally held.
type coderControlCloseObserver struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *coderControlCloseObserver) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.done) })
	return err
}

func observeCoderControlClose(p *messageContractPair) <-chan struct{} {
	done := make(chan struct{})
	p.raw.Conn = &coderControlCloseObserver{Conn: p.raw.Conn, done: done}
	return done
}

type coderControlCompletion struct {
	err              error
	physicallyClosed bool
}

func coderControlCompleted(err error, closed <-chan struct{}) coderControlCompletion {
	got := coderControlCompletion{err: err}
	select {
	case <-closed:
		got.physicallyClosed = true
	default:
	}
	return got
}

func startCoderControlRead(native *coder.Conn) <-chan coderControlRead {
	done := make(chan coderControlRead, 1)
	go func() {
		kind, body, err := native.Read(context.Background())
		done <- coderControlRead{kind: kind, body: body, err: err}
	}()
	return done
}

func startCoderControlWrite(native *coder.Conn, ctx context.Context, body string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- native.Write(ctx, coder.MessageText, []byte(body)) }()
	return done
}

func requireCoderControlFrame(t *testing.T, p *messageContractPair, tc coderControlCase) {
	t.Helper()
	got, err := p.reader.ReadFrame()
	if err != nil || !got.FIN || got.Opcode != tc.opcode || !bytes.Equal(got.Payload, tc.payload) {
		t.Fatalf("control wire reply=(%#v, %v), want opcode=%#x payload=%q", got, err, tc.opcode, tc.payload)
	}
}

func requireCoderControlRetired(t *testing.T, p *messageContractPair, native *coder.Conn, writes int32) {
	t.Helper()
	late := startCoderControlWrite(native, context.Background(), "after retirement")
	synctest.Wait()
	if err := messageContractSettled(t, late); err == nil {
		t.Fatal("native connection accepted data after retirement")
	}
	if p.raw.writes.Load() != writes {
		t.Fatalf("retired connection re-entered raw: writes=%d want=%d", p.raw.writes.Load(), writes)
	}
	var one [1]byte
	if n, err := p.peer.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("transport was not physically retired: n=%d err=%v", n, err)
	}
}

func TestCoderControlCloseAndProtocolErrorWireContents(t *testing.T) {
	cases := coderControlCases()
	cases = append(cases, coderControlCase{name: "empty_close_reply", incoming: wstest.ServerFrame(true, opClose, nil), opcode: opClose})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				native := p.conn.(*coderMessageConn).conn
				read := startCoderControlRead(native)
				if _, err := p.peer.Write(tc.incoming); err != nil {
					t.Fatal(err)
				}
				requireCoderControlFrame(t, p, tc)
				synctest.Wait()
				got := messageContractSettled(t, read)
				if got.err == nil {
					t.Fatal("terminal control input returned a successful native read")
				}
				if tc.name != "protocol_error_reply" && coder.CloseStatus(got.err) != coder.StatusNormalClosure && tc.name != "empty_close_reply" {
					t.Fatalf("normal peer close lost its status: %v", got.err)
				}
				if tc.name == "empty_close_reply" && coder.CloseStatus(got.err) != coder.StatusNoStatusRcvd {
					t.Fatalf("empty peer close lost its no-status meaning: %v", got.err)
				}
				if err := native.Write(context.Background(), coder.MessageText, []byte("after close reply")); err == nil {
					t.Fatal("native connection accepted data after sending a close frame")
				}
				if p.raw.writes.Load() != 1 {
					t.Fatalf("close reply or later data produced %d physical writes, want one", p.raw.writes.Load())
				}
			})
		})
	}
}

// The data write fails while the close/protocol reply waits on native frameMu.
// Restoring the deadline before the follow-on write excludes an enduring pipe
// fault as the explanation for the no-reentry result.
func TestCoderControlDataFailureFencesCloseAndProtocolReplies(t *testing.T) {
	for _, tc := range coderControlCases() {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				native := p.conn.(*coderMessageConn).conn
				closed := make(chan struct{})
				p.raw.beforeClose = func() { close(closed) }
				active := startCoderControlWrite(native, context.Background(), "blocked native data")
				synctest.Wait()
				read := startCoderControlRead(native)
				if _, err := p.peer.Write(tc.incoming); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if p.raw.writes.Load() != 1 {
					t.Fatalf("control was not queued behind the active physical write: %d writes", p.raw.writes.Load())
				}
				if err := p.raw.SetWriteDeadline(time.Now()); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if err := messageContractSettled(t, active); !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("native data did not fail at the physical deadline: %v", err)
				}
				if got := messageContractSettled(t, read); got.err == nil {
					t.Fatal("failed close/protocol reply did not terminate the native read")
				}
				_ = p.raw.SetWriteDeadline(time.Time{}) // A peer close may already have retired it.
				late := startCoderControlWrite(native, context.Background(), "after physical failure")
				synctest.Wait()
				if err := messageContractSettled(t, late); err == nil {
					t.Fatal("native write succeeded after the physical failure")
				}
				if p.raw.writes.Load() != 1 {
					t.Fatalf("control or data re-entered raw after the first failure: %d writes", p.raw.writes.Load())
				}
				retired := false
				select {
				case <-closed:
					retired = true
				default:
				}
				t.Logf("native data failure: raw_writes=1 later_write_failed=true transport_close_started=%t", retired)
			})
		})
	}
}

func TestCoderControlCloseAndProtocolFailureFenceQueuedData(t *testing.T) {
	for _, tc := range coderControlCases() {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				native := p.conn.(*coderMessageConn).conn
				failed, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				var physicalErr error
				var first sync.Once
				p.raw.afterWrite = func(_ int, err error) {
					first.Do(func() {
						physicalErr = err
						close(failed)
						<-release
					})
				}
				if err := p.raw.SetWriteDeadline(time.Now()); err != nil {
					t.Fatal(err)
				}
				read := startCoderControlRead(native)
				if _, err := p.peer.Write(tc.incoming); err != nil {
					t.Fatal(err)
				}
				<-failed
				if !errors.Is(physicalErr, os.ErrDeadlineExceeded) {
					t.Fatalf("native control did not fail at the physical deadline: %v", physicalErr)
				}
				if err := p.raw.SetWriteDeadline(time.Time{}); err != nil {
					t.Fatal(err)
				}
				queued := startCoderControlWrite(native, context.Background(), "queued native data")
				synctest.Wait()
				unblock()
				synctest.Wait()
				if err := messageContractSettled(t, queued); err == nil {
					t.Fatal("queued native data succeeded after the control's physical failure")
				}
				if got := messageContractSettled(t, read); got.err == nil {
					t.Fatal("failed control did not terminate the native read")
				}
				late := startCoderControlWrite(native, context.Background(), "late native data")
				synctest.Wait()
				if err := messageContractSettled(t, late); err == nil || p.raw.writes.Load() != 1 {
					t.Fatalf("native failure fence lost: late_err=%v raw_writes=%d", err, p.raw.writes.Load())
				}
			})
		})
	}
}

// A successful physical control frame is held inside the actual raw Write.
// Advancing the bubble expires the library's own 5s control context. The raw
// Close is independently held, allowing observation of whether native Read can
// publish completion before physical shutdown finishes. No adapter Close runs.
func testCoderControlInternalTimeoutCompletion(t *testing.T, tc coderControlCase, requirePhysicalJoin bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, "coder", 0)
		native := p.conn.(*coderMessageConn).conn
		physicalClose := observeCoderControlClose(p)
		transferred, releaseWrite := make(chan struct{}), make(chan struct{})
		closing, releaseClose := make(chan struct{}), make(chan struct{})
		unblockWrite := sync.OnceFunc(func() { close(releaseWrite) })
		unblockClose := sync.OnceFunc(func() { close(releaseClose) })
		defer unblockClose()
		defer unblockWrite()
		var physicalErr error
		var first sync.Once
		p.raw.afterWrite = func(n int, err error) {
			first.Do(func() {
				if n == 0 && err == nil {
					err = io.ErrNoProgress
				}
				physicalErr = err
				close(transferred)
				<-releaseWrite
			})
		}
		p.raw.beforeClose = func() { close(closing); <-releaseClose }
		started := time.Now()
		read := make(chan coderControlCompletion, 1)
		go func() {
			_, _, err := native.Read(context.Background())
			read <- coderControlCompleted(err, physicalClose)
		}()
		if _, err := p.peer.Write(tc.incoming); err != nil {
			t.Fatal(err)
		}
		requireCoderControlFrame(t, p, tc)
		<-transferred
		if physicalErr != nil {
			t.Fatalf("fixture did not physically transfer the complete control reply: %v", physicalErr)
		}
		queued := startCoderControlWrite(native, context.Background(), "queued behind internal control")
		synctest.Wait()
		time.Sleep(5 * time.Second)
		<-closing
		if time.Since(started) != 5*time.Second {
			t.Fatalf("native internal control timeout was not 5s: %v", time.Since(started))
		}
		unblockWrite()
		var got coderControlCompletion
		readSettled := false
		if tc.name != "close_reply" {
			synctest.Wait()
			select {
			case got = <-read:
				readSettled = true
			default:
			}
		}
		// A close reply synchronously calls c.close after releasing frameMu.
		// It must contend with the timer's closeMu owner. Do not call Wait
		// with that mutex intentionally held: it is not a durable block.
		// This case checks return-time Close ordering, not held-gate blocking.
		// Release both hooks even when the candidate assertion fails, so a
		// diagnostic cannot strand c.close's buffer cleanup in the bubble.
		unblockClose()
		synctest.Wait()
		if !readSettled {
			got = messageContractSettled(t, read)
		}
		returnedBeforePhysicalClose := !got.physicallyClosed
		if got.err == nil {
			t.Fatal("internal control deadline returned a successful native read")
		}
		if err := messageContractSettled(t, queued); err == nil {
			t.Fatal("queued native data succeeded after internal control timeout")
		}
		requireCoderControlRetired(t, p, native, 1)
		t.Logf("native internal 5s control race: complete_frame_transferred=true held_close_quiescence_observed=%t read_returned_before_physical_close=%t raw_writes=1 transport_retired=true", tc.name != "close_reply", returnedBeforePhysicalClose)
		if requirePhysicalJoin && returnedBeforePhysicalClose {
			t.Fatal("candidate native read published completion before its control timeout physically closed the transport")
		}
	})
}

func TestCoderControlInternalTimeoutCompletionObservation(t *testing.T) {
	for _, tc := range coderControlTimeoutCases() {
		t.Run(tc.name, func(t *testing.T) { testCoderControlInternalTimeoutCompletion(t, tc, false) })
	}
}

func TestCoderControlInternalDeadlineAbortsBlockedPhysicalWrite(t *testing.T) {
	for _, tc := range coderControlTimeoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				native := p.conn.(*coderMessageConn).conn
				started := time.Now()
				read := startCoderControlRead(native)
				if _, err := p.peer.Write(tc.incoming); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if p.raw.writes.Load() != 1 {
					t.Fatalf("control did not attempt physical I/O: %d writes", p.raw.writes.Load())
				}
				got := <-read // No peer reader: only the actual internal timer can unblock it.
				if got.err == nil || time.Since(started) != 5*time.Second {
					t.Fatalf("internal control write bound lost: elapsed=%v err=%v", time.Since(started), got.err)
				}
				synctest.Wait()
				requireCoderControlRetired(t, p, native, 1)
			})
		})
	}
}

func TestCoderControlSuccessfulPongStopsInternalTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, "coder", 0)
		native := p.conn.(*coderMessageConn).conn
		read := startCoderControlRead(native)
		ping := coderControlTimeoutCases()[0]
		if _, err := p.peer.Write(ping.incoming); err != nil {
			t.Fatal(err)
		}
		requireCoderControlFrame(t, p, ping)
		if _, err := p.peer.Write(wstest.ServerFrame(true, opText, []byte("after pong"))); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		got := messageContractSettled(t, read)
		if got.err != nil || got.kind != coder.MessageText || string(got.body) != "after pong" {
			t.Fatalf("successful pong did not preserve native read: %#v", got)
		}
		time.Sleep(5 * time.Second)
		write := startCoderControlWrite(native, context.Background(), "healthy after internal deadline")
		p.readText(t, "healthy after internal deadline")
		synctest.Wait()
		if err := messageContractSettled(t, write); err != nil {
			t.Fatalf("stopped control timeout later poisoned the connection: %v", err)
		}
		if p.raw.writes.Load() != 2 {
			t.Fatalf("healthy control/data sequence performed %d physical writes, want two", p.raw.writes.Load())
		}
	})
}
