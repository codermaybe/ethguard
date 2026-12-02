package wsscontract

import (
	"context"
	"errors"
	"runtime"
	"sync"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
)

// Reservations measure actual raw notification ownership (queued plus delivered
// but not released), not private queue lengths or an estimated allocation size.
type backendOwnerResources struct {
	mu                     sync.Mutex
	messages, peakMessages int
	bytes, peakBytes       uint64
	inflight, peakInflight int
}

type backendOwnerResourceSample struct {
	Phase        string `json:"phase"`
	Round        int    `json:"round"`
	Messages     int    `json:"unreleased_notifications"`
	Bytes        uint64 `json:"unreleased_notification_bytes"`
	PeakMessages int    `json:"peak_unreleased_notifications"`
	PeakBytes    uint64 `json:"peak_unreleased_notification_bytes"`
	Inflight     int    `json:"inflight_calls"`
	PeakInflight int    `json:"peak_inflight_calls"`
	Goroutines   int    `json:"process_goroutines"`
	HeapAlloc    uint64 `json:"process_heap_alloc_after_gc"`
	HeapObjects  uint64 `json:"process_heap_objects_after_gc"`
}

func (r *backendOwnerResources) reserve(bytes uint64) (func(), error) {
	r.mu.Lock()
	r.messages++
	r.bytes += bytes
	r.peakMessages = max(r.peakMessages, r.messages)
	r.peakBytes = max(r.peakBytes, r.bytes)
	r.mu.Unlock()
	return sync.OnceFunc(func() {
		r.mu.Lock()
		r.messages--
		r.bytes -= bytes
		r.mu.Unlock()
	}), nil
}

func (r *backendOwnerResources) call(delta int) {
	r.mu.Lock()
	r.inflight += delta
	r.peakInflight = max(r.peakInflight, r.inflight)
	r.mu.Unlock()
}

func (r *backendOwnerResources) sample(phase string, round int) backendOwnerResourceSample {
	// Opt-in/local evidence only; process-wide measurements are observations,
	// never environment-sensitive heap or goroutine pass/fail thresholds.
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	r.mu.Lock()
	defer r.mu.Unlock()
	return backendOwnerResourceSample{phase, round, r.messages, r.bytes, r.peakMessages, r.peakBytes,
		r.inflight, r.peakInflight, runtime.NumGoroutine(), mem.HeapAlloc, mem.HeapObjects}
}

// A second real subscription deliberately has no receiver until a unary marker
// confirms the shared reader has processed the flood. Only its queue may fail;
// the owner subscription and unary transport must remain usable.
func backendOwnerSlowConsumer(ctx context.Context, source *pool.Source, resources *backendOwnerResources) error {
	sub, err := source.SubscribeBounded(ctx, transport.NotificationPolicy{
		Messages: 2, Bytes: 1 << 20, MaxMessageBytes: 1 << 18, Reserve: resources.reserve,
	}, "soakSlow")
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	if _, err := source.CallContext(ctx, "eth_soakFlood"); err != nil {
		return err
	}
	resources.mu.Lock()
	messages, bytes := resources.messages, resources.bytes
	resources.mu.Unlock()
	if messages != 2 || bytes == 0 {
		return errors.New("slow consumer did not retain two real notifications")
	}
	for {
		select {
		case event, ok := <-sub.Events():
			if !ok {
				select {
				case err := <-sub.Err():
					if !errors.Is(err, transport.ErrNotificationBackpressure) {
						return errors.New("slow consumer did not terminate with backpressure")
					}
					resources.mu.Lock()
					messages, bytes = resources.messages, resources.bytes
					resources.mu.Unlock()
					if messages != 0 || bytes != 0 {
						return errors.New("slow consumer retained notifications after draining")
					}
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if event.Release != nil {
				event.Release()
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
