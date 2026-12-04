package ipc

import (
	"bufio"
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

func TestMessageTimeoutStartsAfterWhitespaceAndNeverRefreshes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = 10 * time.Second
		client, peer := net.Pipe()
		conn := newConnWithTimeout(client, 1024, timeout)
		defer func() { _ = conn.Close(); _ = peer.Close() }()
		done := make(chan error, 1)
		go func() { _, err := conn.ReadMessage(); done <- err }()
		if _, err := peer.Write([]byte(" \t\n")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * timeout)
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("idle whitespace started a whole-message deadline")
		}
		started := time.Now()
		if _, err := peer.Write([]byte("{")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(7 * time.Second)
		if _, err := peer.Write([]byte(`"id":1,`)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if err := <-done; !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(started) != timeout {
			t.Fatalf("partial JSON refreshed the original timeout: %v elapsed=%s", err, time.Since(started))
		}
		if _, err := conn.ReadMessage(); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("failed IPC scanner resumed: %v", err)
		}
	})
}

func TestMessageTimeoutClearsBetweenIndependentIPCObjects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		conn := newConnWithTimeout(client, 1024, time.Second)
		defer func() { _ = conn.Close(); _ = peer.Close() }()
		done := make(chan error, 2)
		go func() {
			for range 2 {
				body, err := conn.ReadMessage()
				if err == nil && string(body) != `{}` {
					t.Errorf("body=%q", body)
				}
				done <- err
			}
		}()
		if _, err := peer.Write([]byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("completed object deadline leaked into idle next object")
		}
		if _, err := peer.Write([]byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestMessageReaderDoneDiscardsIPCReadBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		conn := newConnWithTimeout(client, 1024, time.Second)
		tr := streamrpc.New(conn, streamrpc.Options{ResponseLimit: 1024})
		tr.Close()
		synctest.Wait()
		<-tr.Done()
		if conn.reader.reader != nil {
			t.Fatal("retired IPC connection retained its scanner buffer")
		}
		if _, err := conn.ReadMessage(); err == nil {
			t.Fatal("retired scanner became usable after buffer disposal")
		}
	})
}

func TestMessageWireLimitFansOutTypedCauseToAllPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		conn := newConnWithTimeout(client, 64, time.Second)
		tr := streamrpc.New(conn, streamrpc.Options{ResponseLimit: 64})
		defer tr.Close()
		requests := make(chan struct{})
		go func() {
			reader := bufio.NewReader(peer)
			for range 2 {
				if _, err := reader.ReadBytes('\n'); err != nil {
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
		if _, err := peer.Write([]byte(`{"value":"` + strings.Repeat("x", 65))); err != nil {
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
