package streamrpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func controlledSubscriptionLimits() transport.SubscriptionCallLimits {
	return transport.SubscriptionCallLimits{SetupResponseLimit: 256, CleanupResponseLimit: 64, MaxIDBytes: 256, MaxRequestBytes: 6*256 + 84}
}
func controlledNotificationPolicy() transport.NotificationPolicy {
	return transport.NotificationPolicy{Messages: 2, Bytes: 2048, MaxMessageBytes: 1024}
}

func TestControlledSubscriptionUnknownOversizedSetupRetiresConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		done := make(chan error, 1)
		go func() {
			sub, err := tr.SubscribeWithLimits(t.Context(), controlledNotificationPolicy(), controlledSubscriptionLimits(), "newHeads")
			if sub != nil {
				t.Error("failed setup returned an owned subscription")
			}
			done <- err
		}()
		request := <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"%s"}`, requestID(request), strings.Repeat("s", 300)))
		err := <-done
		if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.Is(err, transport.ErrConnectionClosed) {
			t.Fatalf("unknown server subscription survived local setup cap: %v", err)
		}
		synctest.Wait()
		<-tr.Done()
		if len(conn.requests) != 0 {
			t.Fatal("unknown subscription ID emitted teardown")
		}
	})
}

func TestControlledSubscriptionExpandedInvalidUTF8IDRetiresConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		done := make(chan error, 1)
		go func() {
			_, err := tr.SubscribeWithLimits(t.Context(), controlledNotificationPolicy(), controlledSubscriptionLimits(), "newHeads")
			done <- err
		}()
		request := <-conn.requests
		// IPC retains encoding/json's replacement of each invalid byte by the
		// three-byte replacement rune. The envelope fits but decoded ID does not.
		body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"`, requestID(request)))
		body = append(body, []byte(strings.Repeat("\xff", 100))...)
		body = append(body, '"', '}')
		if len(body) >= 256 {
			t.Fatal("fixture does not fit the setup envelope")
		}
		conn.incoming <- body
		if err := <-done; !errors.Is(err, rpc.ErrMemoryBudget) || !errors.Is(err, transport.ErrConnectionClosed) {
			t.Fatalf("expanded ID escaped resident and request bounds: %v", err)
		}
		synctest.Wait()
		<-tr.Done()
		if len(conn.requests) != 0 {
			t.Fatal("unbounded decoded ID was encoded for cleanup")
		}
	})
}

func TestControlledSubscriptionCleanupUsesItsOwnCapAndDiscardsID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		done := make(chan *Subscription, 1)
		go func() {
			sub, err := tr.SubscribeWithLimits(t.Context(), controlledNotificationPolicy(), controlledSubscriptionLimits(), "newHeads")
			if err != nil {
				t.Error(err)
				done <- nil
				return
			}
			done <- sub.(*Subscription)
		}()
		request := <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"peer-id"}`, requestID(request)))
		sub := <-done
		if sub == nil {
			t.Fatal("missing subscription")
		}
		cleaned := make(chan struct{})
		go func() { sub.Unsubscribe(); close(cleaned) }()
		request = <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":true,"extra":"%s"}`, requestID(request), strings.Repeat("x", 100)))
		<-cleaned
		if sub.id != "" || sub.stream.subscriptionID != "" || sub.transport != nil || sub.stream.policy.Reserve != nil {
			t.Fatal("teardown retained control-owned state")
		}
		call := make(chan error, 1)
		go func() { call <- tr.CallBounded(t.Context(), 64, "still-live").Err() }()
		request = <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":true}`, requestID(request)))
		if err := <-call; err != nil {
			t.Fatalf("cleanup local cap poisoned the shared connection: %v", err)
		}
	})
}

func TestControlledSubscriptionRejectsInsufficientCleanupRequestBeforeWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		limits := controlledSubscriptionLimits()
		limits.MaxRequestBytes--
		if _, err := tr.SubscribeWithLimits(t.Context(), controlledNotificationPolicy(), limits, "newHeads"); !errors.Is(err, transport.ErrBoundedReadUnsupported) || tr.pendingCount() != 0 || len(conn.requests) != 0 {
			t.Fatalf("unsupported cleanup shape emitted setup: %v", err)
		}
		limits.MaxRequestBytes = 84
		tr.unsubscribeServerWithLimits("<", limits)
		synctest.Wait()
		<-tr.Done()
		if len(conn.requests) != 0 {
			t.Fatal("oversized escaped cleanup ID was encoded or written")
		}
	})
}

func TestControlledSubscriptionCanceledKnownIDUsesResidentCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		writeReturn := make(chan struct{})
		conn.writeReturn = writeReturn
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := tr.SubscribeWithLimits(ctx, controlledNotificationPolicy(), controlledSubscriptionLimits(), "newHeads")
			done <- err
		}()
		request := <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"known"}`, requestID(request)))
		synctest.Wait()
		cancel()
		close(writeReturn)
		request = <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":true}`, requestID(request)))
		if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, transport.ErrConnectionClosed) {
			t.Fatalf("known ID cleanup lost setup cancellation facts: %v", err)
		}
	})
}
