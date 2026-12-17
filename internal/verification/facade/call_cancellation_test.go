package ethguard_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// Exercise the public generic entry without a reference round: the business
// fan-out must retain the context class independently of a custom cause.
func TestCallCancellationClassification(t *testing.T) {
	for _, order := range []string{"caller", "caller-wrapped-cause", "deadline", "caller-before-close", "close-before-caller", "concurrent-close"} {
		t.Run(order, func(t *testing.T) {
			client, nodes := fleet(t, 2)
			started := make(chan struct{}, len(nodes))
			// Complete identity verification before blocking the business RPC.
			if _, err := client.Call(t.Context(), methods.MethodChainID); err != nil {
				t.Fatal(err)
			}
			stopped := make(chan struct{}, len(nodes))
			for _, node := range nodes {
				node.Handle(methods.MethodChainID, func(call rpctest.Call) (any, error) {
					started <- struct{}{}
					<-call.Context.Done()
					stopped <- struct{}{}
					return nil, call.Context.Err()
				})
			}
			cause := errors.New("caller stopped this read")
			if order == "caller-wrapped-cause" {
				cause = fmt.Errorf("caller stopped this read: %w", context.Canceled)
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			if order == "deadline" {
				var finish context.CancelFunc
				ctx, finish = context.WithTimeout(ctx, 500*time.Millisecond)
				defer finish()
			}
			type completion struct {
				result ethguard.CallResult
				err    error
			}
			done := make(chan completion, 1)
			go func() {
				result, err := client.Call(ctx, methods.MethodChainID)
				done <- completion{result, err}
			}()
			// Both business requests must enter before cancellation; no
			// scheduling sleep chooses the cancellation owner.
			for range nodes {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("caller deadline elapsed before both sources entered")
				}
			}
			switch order {
			case "caller", "caller-wrapped-cause":
				cancel(cause)
			case "caller-before-close":
				cancel(cause)
				for range nodes {
					<-stopped
				}
				client.Close()
			case "close-before-caller":
				client.Close()
				for range nodes {
					<-stopped
				}
				cancel(cause)
			case "concurrent-close":
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); cancel(cause) }()
				go func() { defer wg.Done(); client.Close() }()
				wg.Wait()
			}
			select {
			case got := <-done:
				want := context.Canceled
				if order == "deadline" {
					want = context.DeadlineExceeded
				}
				if !errors.Is(got.err, want) || got.result.Err != got.err { //nolint:errorlint // The result must retain the exact error returned to the caller.
					t.Fatalf("Call = %v, result.Err = %v; want %v", got.err, got.result.Err, want)
				}
				closed := errors.Is(got.err, ethguard.ErrPoolClosed)
				if order != "concurrent-close" && closed != (order == "close-before-caller") {
					t.Fatalf("wrong cancellation owner: %v", got.err)
				}
				if order != "deadline" && errors.Is(got.err, cause) == closed {
					t.Fatalf("cancellation must retain only the winning owner: %v", got.err)
				}
				if got.result.Decision == nil || len(got.result.Decision.CollectionFaults) != 1 || !errors.Is(got.result.Decision.CollectionFaults[0], want) {
					t.Fatalf("collection classification lost: %+v", got.result.Decision)
				}
				for _, source := range client.Sources() {
					if source.Health.Failures != 0 {
						t.Fatalf("caller/lifecycle cancellation penalized source: %+v", source)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Call did not join canceled fan-out")
			}
		})
	}
}

func TestCallMajorityCancellationDoesNotPenalizeMinority(t *testing.T) {
	client, nodes := fleet(t, 3)
	started := make(chan struct{})
	// A scalar read avoids reference and object-admission dependencies.
	for _, node := range nodes[:2] {
		node.Handle(methods.MethodGetTransactionCount, func(rpctest.Call) (any, error) {
			<-started
			return "0x1", nil
		})
	}
	nodes[2].Handle(methods.MethodGetTransactionCount, func(call rpctest.Call) (any, error) {
		close(started)
		<-call.Context.Done()
		return nil, call.Context.Err()
	})
	result, err := client.Call(t.Context(), methods.MethodGetTransactionCount, "0x1111111111111111111111111111111111111111", "0x10")
	if err != nil || !result.IsCorroborated() || len(result.Decision.Support) != 2 || len(result.Decision.CollectionFaults) != 0 || len(result.Decision.SourceFaults) != 0 {
		t.Fatalf("majority read = %+v, %v", result, err)
	}
	minority := result.Decision.Sources[2]
	if !errors.Is(minority.Exchange.Cause, rpc.ErrDecisionComplete) {
		t.Fatalf("minority cancellation = %+v", minority)
	}
	if health := client.Sources()[2].Health; health.Failures != 0 || health.RequestInFlight != 0 {
		t.Fatalf("majority cancellation changed minority health: %+v", health)
	}
}
