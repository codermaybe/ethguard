package native

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/rpc"
)

func timedPipeConn(t *testing.T, limit int64, timeout time.Duration) (*Conn, net.Conn) {
	t.Helper()
	client, peer := net.Pipe()
	conn := newConnWithTimeout(&handshakeResult{conn: client, br: bufio.NewReader(client)}, limit, timeout)
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	return conn, peer
}

func TestMessageTimeoutBeginsAtFirstHeaderByte(t *testing.T) {
	for _, prefix := range [][]byte{{0x81}, {0x81, 126, 0}} {
		synctest.Test(t, func(t *testing.T) {
			const timeout = 10 * time.Second
			conn, peer := timedPipeConn(t, 1024, timeout)
			done := make(chan error, 1)
			go func() { _, err := conn.ReadMessage(); done <- err }()
			time.Sleep(2 * timeout)
			synctest.Wait()
			if len(done) != 0 {
				t.Fatal("idle socket was charged a message deadline")
			}
			started := time.Now()
			if _, err := peer.Write(prefix); err != nil {
				t.Fatal(err)
			}
			time.Sleep(timeout)
			synctest.Wait()
			if err := <-done; !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(started) != timeout {
				t.Fatalf("partial header escaped whole-message deadline: %v elapsed=%s", err, time.Since(started))
			}
			if _, err := conn.ReadMessage(); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("timed-out reader lost sticky failure: %v", err)
			}
		})
	}
}

func TestMessageTimeoutIsNotRefreshedByFragmentsOrPing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = 10 * time.Second
		conn, peer := timedPipeConn(t, 1024, timeout)
		done := make(chan error, 1)
		go func() { _, err := conn.ReadMessage(); done <- err }()
		started := time.Now()
		if _, err := peer.Write(rawServerFrame(false, opText, []byte("a"))); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Second)
		if _, err := peer.Write(rawServerFrame(false, opContinuation, []byte("b"))); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		if _, err := peer.Write(rawServerFrame(true, opPing, []byte("p"))); err != nil {
			t.Fatal(err)
		}
		// Drain the required pong, proving that the control frame completed.
		pong, err := newFrameReader(bufio.NewReader(peer), serverSide, 1024).readFrame()
		if err != nil || pong.opcode != opPong || string(pong.payload) != "p" {
			t.Fatalf("pong=%+v err=%v", pong, err)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if err := <-done; !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(started) != timeout {
			t.Fatalf("fragment/control progress extended the original deadline: %v elapsed=%s", err, time.Since(started))
		}
	})
}

func TestMessageTimeoutStandaloneControlDoesNotExpireIdleSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = time.Second
		conn, peer := timedPipeConn(t, 1024, timeout)
		done := make(chan error, 1)
		go func() {
			body, err := conn.ReadMessage()
			if err == nil && string(body) != "ok" {
				t.Errorf("message=%q", body)
			}
			done <- err
		}()
		if _, err := peer.Write(rawServerFrame(true, opPong, nil)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * timeout)
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("complete standalone control left a deadline on idle connection")
		}
		if _, err := peer.Write(rawServerFrame(true, opText, []byte("ok"))); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil || !conn.messageDeadline.IsZero() {
			t.Fatalf("message did not clear its deadline: %v / %v", err, conn.messageDeadline)
		}
	})
}

func TestMessageTimeoutAlsoBoundsControlWaitingForWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, peer := timedPipeConn(t, 1024, time.Second)
		conn.writeSem <- struct{}{}
		defer func() { <-conn.writeSem }()
		done := make(chan error, 1)
		go func() { _, err := conn.ReadMessage(); done <- err }()
		if _, err := peer.Write(rawServerFrame(true, opPing, nil)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("control writer wait outlived message deadline: %v", err)
		}
	})
}

func TestMessageAssemblyCapacityStaysWithinWireLimit(t *testing.T) {
	const limit = 1000
	var assembled []byte
	for _, length := range []int{333, 333, 333, 1} {
		_, next, _, err := appendFrameData(limit, assembled, frame{payload: []byte(strings.Repeat("a", length))}, opText)
		if err != nil || cap(next) > limit {
			t.Fatalf("physical growth exceeded resident ceiling: len=%d cap=%d err=%v", len(next), cap(next), err)
		}
		assembled = next
	}
	if len(assembled) != limit || cap(assembled) != limit {
		t.Fatalf("exact limit assembly: len=%d cap=%d", len(assembled), cap(assembled))
	}
}

func TestMessageAssemblyGrowthAccountsForOldCapacityOverlap(t *testing.T) {
	const limit = 4096
	_, first, _, err := appendFrameData(limit, nil, frame{payload: make([]byte, 512)}, opText)
	if err != nil {
		t.Fatal(err)
	}
	_, old, _, err := appendFrameData(limit, first, frame{payload: make([]byte, 1)}, opText)
	if err != nil || len(old) != 513 || cap(old) != 1024 {
		t.Fatalf("expected retained growth slack: len=%d cap=%d err=%v", len(old), cap(old), err)
	}
	fragment := make([]byte, 3583)
	_, next, _, err := appendFrameData(limit, old, frame{payload: fragment}, opText)
	if err != nil || len(next) != limit || cap(next) != limit || &next[0] == &old[0] {
		t.Fatalf("growth shape: len=%d cap=%d err=%v", len(next), cap(next), err)
	}
	overlap := cap(old) + cap(fragment) + cap(next)
	if overlap <= 2*limit || overlap > 3*limit {
		t.Fatalf("capacity-overlap counterexample changed: %d", overlap)
	}
}

func TestMessageReaderDoneDiscardsNativeReadBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, _ := timedPipeConn(t, 1024, time.Second)
		tr := streamrpc.New(conn, streamrpc.Options{ResponseLimit: 1024})
		tr.Close()
		synctest.Wait()
		<-tr.Done()
		if conn.reader.br != nil {
			t.Fatal("retired native connection retained its reader buffer")
		}
		if _, err := conn.ReadMessage(); err == nil {
			t.Fatal("retired reader became usable after buffer disposal")
		}
	})
}

func TestMessageWireLimitFansOutTypedCauseToAllPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, peer := timedPipeConn(t, 64, time.Second)
		tr := streamrpc.New(conn, streamrpc.Options{ResponseLimit: 64})
		defer tr.Close()
		requests := make(chan struct{})
		go func() {
			reader := newFrameReader(bufio.NewReader(peer), serverSide, 1024)
			for range 2 {
				if _, _, err := reader.readMessage(nil); err != nil {
					t.Error(err)
				}
			}
			close(requests)
		}()
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- tr.CallBounded(t.Context(), 64, "pending").Err() }()
		}
		<-requests
		// The 65-byte declaration is rejected before any payload allocation.
		if _, err := peer.Write([]byte{0x81, 65}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			err := <-done
			var limit *transport.BodyLimitError
			if !errors.As(err, &limit) || limit.Source != transport.WireLimit || limit.Limit != 64 || !errors.Is(err, transport.ErrConnectionClosed) || !errors.Is(err, transport.ErrBodyTooLarge) || errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("connection oversize did not preserve wire attribution: %v / %+v", err, limit)
			}
		}
		synctest.Wait()
		<-tr.Done()
	})
}
