package pool

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestHeadAndParentLookupShareSourceBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &budgetPeer{entered: make(chan string, 4), release: make(chan struct{})}
		pool, err := NewWithMembers(1, []Member{{
			Name:   "provider",
			URL:    "https://provider.example",
			Dialer: &contractDialer{transport: peer},
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		members := pool.VotingMembers()
		source := members[0]
		opts := CollectOptions{Sources: members}

		completed := make(chan error, 2)
		go func() {
			err := pool.CallSourceWithLimits(ctx, source, "eth_getBlockByHash", []any{"0xabc", false}, 0, 0).Err()
			completed <- err
		}()
		go func() {
			_, err := pool.drainReadStream(ctx, "eth_getBlockByNumber", []any{"latest", false}, opts)
			completed <- err
		}()
		for range 2 {
			select {
			case <-peer.entered:
			case <-ctx.Done():
				t.Fatal("head and parent calls did not occupy both slots")
			}
		}

		// Both slots are held. A third read must wait for its deadline, not send.
		waitCtx, stop := context.WithTimeout(ctx, 40*time.Millisecond)
		defer stop()
		emissions, err := pool.drainReadStream(waitCtx, "eth_getBalance", nil, opts)
		if !errors.Is(err, context.DeadlineExceeded) || len(emissions) != 1 || emissions[0].Src != source || emissions[0].Attempted || !errors.Is(emissions[0].Response.Err(), context.DeadlineExceeded) {
			t.Fatalf("queued read: %+v, err=%v", emissions, err)
		}
		if got := peer.calls.Load(); got != 2 {
			t.Fatalf("budget wait bypassed the source slots: calls = %d, want 2", got)
		}
		if health := source.Health(); health.Successes != 0 || health.Failures != 0 || health.RequestInFlight != 2 {
			t.Fatalf("local wait changed health or capacity: %+v", health)
		}

		close(peer.release)
		for range 2 {
			select {
			case err := <-completed:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("held calls did not finish")
			}
		}

		emissions, err = pool.drainReadStream(ctx, "eth_getBalance", nil, opts)
		if err != nil || len(emissions) != 1 || !emissions[0].Attempted || emissions[0].Response.Err() != nil {
			t.Fatalf("budget did not recover: %+v, err = %v", emissions, err)
		}
		if got := peer.calls.Load(); got != 3 {
			t.Fatalf("recovered call count = %d, want 3 (no replay)", got)
		}
		if health := source.Health(); health.Successes != 2 || health.Failures != 0 || health.RequestInFlight != 0 {
			t.Fatalf("unexpected health after recovery: %+v", health)
		}
	})
}
