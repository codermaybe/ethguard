package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDecodeGateConcurrencyBound(t *testing.T) {
	g := newDecodeGate()
	capSlots := cap(g.slots)
	if capSlots < 1 || capSlots > 2 {
		t.Fatalf("decodeGate cap = %d, want in [1, 2]", capSlots)
	}

	var active, peak atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			rel, err := g.Acquire(t.Context())
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			cur := active.Add(1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			active.Add(-1)
			rel()
			rel() // idempotent release must not panic or double-release
		})
	}
	wg.Wait()
	if int(peak.Load()) > capSlots {
		t.Fatalf("peak concurrency %d exceeded cap %d", peak.Load(), capSlots)
	}
}

func TestDecodeGateRespectsContextCancel(t *testing.T) {
	g := &decodeGate{slots: make(chan struct{}, 1)}
	rel, err := g.Acquire(t.Context())
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	defer rel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.Acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
