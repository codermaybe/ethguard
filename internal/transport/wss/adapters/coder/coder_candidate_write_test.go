//go:build coder_candidate

package coder_test

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	coder "github.com/coder/websocket"
)

// Unlike TestCoderNativeWriteCanReturnNilAfterContextClosesSocket, these are
// candidate acceptance tests. They deliberately do not require the pinned
// version's nil result when cancellation wins after successful physical I/O.
func TestCoderCandidateNativeWriteCancellationWaitsForPhysicalClose(t *testing.T) {
	for _, mode := range []string{"cancel_callback_owns_close", "deadline_callback_owns_close", "explicit_close_owns_shutdown"} {
		t.Run(mode, func(t *testing.T) {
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
				p.raw.afterWrite = func(n int, err error) {
					if n == 0 && err == nil {
						err = io.ErrNoProgress
					}
					physicalErr = err
					close(transferred)
					<-releaseWrite
				}
				p.raw.beforeClose = func() { close(closing); <-releaseClose }
				var ctx context.Context
				var cancel context.CancelFunc
				want := context.Canceled
				if mode == "deadline_callback_owns_close" {
					ctx, cancel = context.WithTimeout(context.Background(), time.Second)
					want = context.DeadlineExceeded
				} else {
					ctx, cancel = context.WithCancel(context.Background())
				}
				defer cancel()
				active := make(chan coderControlCompletion, 1)
				go func() {
					err := native.Write(ctx, coder.MessageText, []byte("successful physical data before cancellation"))
					active <- coderControlCompleted(err, physicalClose)
				}()
				p.readText(t, "successful physical data before cancellation")
				<-transferred
				if physicalErr != nil {
					t.Fatalf("fixture did not transfer the complete native data frame: %v", physicalErr)
				}
				queued := startCoderControlWrite(native, context.Background(), "queued native data")
				synctest.Wait()
				var explicitClose <-chan error
				if mode == "explicit_close_owns_shutdown" {
					done := make(chan error, 1)
					explicitClose = done
					go func() { done <- native.CloseNow() }()
					<-closing // This closer owns closeMu before the timeout callback starts.
				}
				if mode == "deadline_callback_owns_close" {
					time.Sleep(time.Second)
				} else {
					cancel()
				}
				<-closing
				// The explicit closer holds closeMu while its raw Close is gated;
				// the timeout callback then waits on that mutex. Such a wait is
				// not durable in synctest. Check physical-close ordering at the
				// actual Write return instead of waiting for quiescence here.
				if explicitClose == nil {
					synctest.Wait()
				}
				unblockWrite()
				if explicitClose == nil {
					synctest.Wait()
				}
				var got coderControlCompletion
				writeSettled := false
				select {
				case got = <-active:
					writeSettled = true
				default:
				}
				unblockClose()
				synctest.Wait()
				if !writeSettled {
					got = messageContractSettled(t, active)
				}
				writeErr := got.err
				if !got.physicallyClosed {
					t.Fatalf("native write published completion before physical Close returned: %v", writeErr)
				}
				if !errors.Is(writeErr, want) {
					t.Fatalf("cancellation won physical completion but native Write returned %v, want %v", writeErr, want)
				}
				if err := messageContractSettled(t, queued); err == nil {
					t.Fatal("queued native write succeeded after active cancellation")
				}
				if explicitClose != nil {
					if err := messageContractSettled(t, explicitClose); err != nil {
						t.Fatalf("explicit close owner failed or deadlocked during timeout cleanup: %v", err)
					}
				}
				requireCoderControlRetired(t, p, native, 1)
				t.Logf("native timeout race: held_close_quiescence_observed=%t close_returned_before_write_completion=true raw_writes=1", explicitClose == nil)
			})
		})
	}
}

func TestCoderCandidateInternalControlTimeoutWaitsForPhysicalClose(t *testing.T) {
	for _, tc := range coderControlTimeoutCases() {
		t.Run(tc.name, func(t *testing.T) { testCoderControlInternalTimeoutCompletion(t, tc, true) })
	}
}

func TestCoderCandidateSuccessfulNativeWriteStopsTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, "coder", 0)
		native := p.conn.(*coderMessageConn).conn
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		first := startCoderControlWrite(native, ctx, "completed before deadline")
		p.readText(t, "completed before deadline")
		synctest.Wait()
		if err := messageContractSettled(t, first); err != nil {
			t.Fatalf("healthy native write failed: %v", err)
		}
		<-ctx.Done()
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("fixture did not expire the completed operation's context: %v", ctx.Err())
		}
		second := startCoderControlWrite(native, context.Background(), "still healthy after expired context")
		p.readText(t, "still healthy after expired context")
		synctest.Wait()
		if err := messageContractSettled(t, second); err != nil || p.raw.writes.Load() != 2 {
			t.Fatalf("completed native timeout poisoned its successor: err=%v raw_writes=%d", err, p.raw.writes.Load())
		}
	})
}
