package ethadapter

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/core/types"
)

// SubscriptionAudit retains the native evidence that channel signatures cannot
// express. Phase is setup, event, or terminal. At most one event pointer is set.
// Observers retaining these immutable values own their subsequent memory use.
type SubscriptionAudit struct {
	Phase    string
	Basis    ethguard.HeadEvidenceBasis
	Head     *ethguard.HeadEvent
	Logs     *ethguard.LogsEvent
	Receipts *ethguard.ReceiptsEvent
}

type nativeSubscription[E any] interface {
	NextWithBudget(context.Context, ethguard.SubscriptionMemoryBudget) (E, func(), error)
	Basis() ethguard.HeadEvidenceBasis
	Terminated() <-chan struct{}
	TerminalError() error
	Close() error
}

const bridgeQueueCapacity = 2
const bridgeMemoryLimit = 256 << 20

type bridgeMemory struct {
	mu   sync.Mutex
	used uint64
}

func (m *bridgeMemory) Reserve(n uint64) (func(), error) {
	m.mu.Lock()
	if n > bridgeMemoryLimit || m.used > bridgeMemoryLimit-n {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: adapter subscription bytes=%d", ethguard.ErrHeadMemoryBudget, n)
	}
	m.used += n
	m.mu.Unlock()
	return sync.OnceFunc(func() { m.mu.Lock(); m.used -= n; m.mu.Unlock() }), nil
}

type deliveryBatch[T any] struct {
	values  []T
	release func()
}

type channelSubscription[T any] struct {
	delivery        *bridge.Setup
	life            context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	err             chan error
	queue           chan deliveryBatch[T]
	memory          bridgeMemory
	mu              sync.Mutex
	coreErr         error
	adapterErr      error
	terminalRelease func()
}

func newChannelSubscription[T any]() *channelSubscription[T] {
	life, cancel := context.WithCancel(context.Background())
	return &channelSubscription[T]{life: life, cancel: cancel, done: make(chan struct{}), err: make(chan error, 1), queue: make(chan deliveryBatch[T], bridgeQueueCapacity)}
}
func (s *channelSubscription[T]) Done() <-chan struct{} { return s.done }
func (s *channelSubscription[T]) Err() <-chan error     { return s.err }
func (s *channelSubscription[T]) Stop()                 { s.stop(nil, nil) }
func (s *channelSubscription[T]) Unsubscribe()          { s.Stop(); <-s.done }
func (s *channelSubscription[T]) stop(coreErr, adapterErr error) bool {
	accepted := false
	s.mu.Lock()
	if s.life.Err() == nil {
		accepted = true
		s.coreErr = coreErr
		s.adapterErr = adapterErr
		s.cancel()
	}
	s.mu.Unlock()
	return accepted
}
func (s *channelSubscription[T]) finishPayload() {
	s.delivery.Stop(s.coreErr, s.adapterErr)
	cause := s.coreErr
	if s.adapterErr != nil {
		cause = s.adapterErr
	}
	if cause != nil {
		// Enqueueing in the caller-visible buffered channel transfers ownership;
		// completion does not wait for the caller to receive or acknowledge it.
		s.err <- cause
	}
	if s.terminalRelease != nil {
		s.terminalRelease()
		s.terminalRelease = nil
	}
	s.coreErr, s.adapterErr = nil, nil
}

// Complete is called by the shared owner only after the controlled whole R has
// been refunded. Payload work and user callbacks have already finished.
func (s *channelSubscription[T]) Complete() {
	close(s.err)
	close(s.done)
}
func (s *channelSubscription[T]) complete() {
	s.finishPayload()
	s.Complete()
	s.delivery.Detach()
}
func (s *channelSubscription[T]) send(ch chan<- T) {
	for {
		select {
		case <-s.life.Done():
			return
		case batch := <-s.queue:
			func() {
				defer func() { batch.values = nil; batch.release() }()
				for i, value := range batch.values {
					if s.life.Err() != nil {
						return
					}
					select {
					case ch <- value:
						var zero T
						batch.values[i], value = zero, zero //nolint:ineffassign,wastedassign // Drop both private payload aliases before delivery accounting and the next potentially blocked send.
						s.delivery.Delivered()
					case <-s.life.Done():
						return
					}
				}
			}()
		}
	}
}

// startChannel registers before setup so Core.Close joins even a blocked setup.
// Native ownership is admitted before Next returns. Conversion gets a second
// reservation (8 times the admitted native graph plus 4 KiB) while both forms
// coexist. Only converted batches cross the two-slot handoff. Total bridge
// ownership, including sender and converter, never exceeds 256 MiB.
func startChannel[E, T any](c *Client, ctx context.Context, method string, ch chan<- T, preErr error, setup func(context.Context) (nativeSubscription[E], error), convert func(E) ([]T, ConversionReport, error), audit func(E) *SubscriptionAudit) (ethereum.Subscription, error) {
	return startChannelObserved(c, ctx, method, ch, preErr, setup, convert, audit, nil)
}
func startChannelObserved[E, T any](c *Client, ctx context.Context, method string, ch chan<- T, preErr error, setup func(context.Context) (nativeSubscription[E], error), convert func(E) ([]T, ConversionReport, error), audit func(E) *SubscriptionAudit, observation adapterbridge.SubscriptionObservation) (ethereum.Subscription, error) {
	started := time.Time{}
	if c.observing() {
		started = time.Now()
	}
	if preErr == nil && (c == nil || c.core == nil) {
		preErr = conversionError("Client", "core", "nil execution owner", nil)
	}
	if preErr == nil && ch == nil {
		preErr = fmt.Errorf("%w: nil subscription channel", ethguard.ErrInvalidRequest)
	}
	if preErr != nil {
		if c.observing() {
			c.observeSubscription(ctx, method, started, &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, nil, preErr)
		}
		return nil, preErr
	}
	var resident adapterbridge.ObservationLease
	if observation != nil {
		resident = observation.Stream()
	}
	transferred := false
	defer func() {
		if !transferred {
			releaseSubscriptionObservation(resident)
		}
	}()
	s := newChannelSubscription[T]()
	setupCtx, cancelSetup := context.WithCancel(ctx)
	setupCtx, s.delivery = bridge.WithSetup(setupCtx, s)
	var callback adapterbridge.ObservationLease
	if observation != nil {
		callback = observation.Input(512, false, false)
	}
	stopSetup := context.AfterFunc(s.life, func() { defer releaseSubscriptionObservation(callback); cancelSetup() })
	native, err := setup(setupCtx)
	if err != nil && s.life.Err() != nil {
		err = ethguard.ErrPoolClosed
	}
	if stopSetup() {
		releaseSubscriptionObservation(callback)
	}
	cancelSetup()
	if err != nil {
		s.stop(err, nil)
		s.complete()
		if c.observing() {
			c.observeSubscription(ctx, method, started, &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, err, nil)
		}
		return nil, err
	}
	basis := native.Basis()
	fixed := uint64(16384+len(basis.DomainID)) + uint64(cap(basis.Members))*16
	if c.observing() {
		fixed += uint64(len(basis.Members)) * 16 // Independent audit member backing.
	}
	for _, member := range basis.Members {
		fixed += uint64(len(member))
	}
	fixedRelease, err := s.memory.Reserve(fixed)
	if err == nil {
		if s.life.Err() != nil {
			err = ethguard.ErrPoolClosed
		}
	}
	if err != nil {
		if fixedRelease != nil {
			fixedRelease()
		}
		_ = native.Close()
		s.stop(err, nil)
		s.complete()
		if c.observing() {
			c.observeSubscription(ctx, method, started, &SubscriptionAudit{Phase: "setup", Basis: basis}, ConversionReport{}, err, nil)
		}
		return nil, err
	}
	var observationCtx context.Context
	if c.observing() {
		// Stream observations outlive setup cancellation while retaining values
		// from the caller's context. Setup observations keep the original context.
		observationCtx = context.WithoutCancel(ctx)
		c.observeSubscription(ctx, method, started, &SubscriptionAudit{Phase: "setup", Basis: basis}, ConversionReport{}, nil, nil)
	}
	stream := ordinarySubscriptionStream{memory: &s.memory}
	flow := &subscriptionFlow[E, T]{client: c, sub: s, native: native, basis: basis, stream: stream, fixed: &ordinarySubscriptionReservation{release: fixedRelease}, observationCtx: observationCtx, method: method, started: started, channel: ch, convert: convert, audit: audit, memoryObservation: resident}
	transferred = true
	go func() {
		flow.run(true)
		s.Complete()
		s.delivery.Detach()
	}()
	return s, nil
}

// SubscribeNewHead bridges atomic native changes to geth headers. Any native
// retraction terminates with ErrReorgDetected; caller channels are never closed.
func (c *Client) SubscribeNewHead(ctx context.Context, ch chan<- *types.Header) (ethereum.Subscription, error) {
	return startSubscription(c, ctx, adapterbridge.SubscriptionHeads, "eth_subscribe:newHeads", ch,
		func(adapterbridge.InputLimits) (adapterbridge.InputShape, error) {
			return adapterbridge.InputShape{}, nil
		}, emptySubscriptionInput,
		func() error { return nil }, func() {},
		func(setup context.Context, core *ethguard.Client) (nativeSubscription[ethguard.HeadEvent], error) {
			return core.SubscribeNewHead(setup, ethguard.DefaultHeadSubscriptionPolicy())
		}, func(event ethguard.HeadEvent) ([]*types.Header, ConversionReport, error) {
			out := make([]*types.Header, len(event.Path.Appended))
			var report ConversionReport
			for i, delivery := range event.Path.Appended {
				value, r, err := ToGethHeader(delivery.Header)
				report.merge(r)
				if err != nil {
					return nil, report, err
				}
				out[i] = value
			}
			return out, report, nil
		}, func(event ethguard.HeadEvent) *SubscriptionAudit { return &SubscriptionAudit{Head: &event} })
}

// SubscribeFilterLogs terminates on every native retraction, including blocks
// that contained no matching logs. Native path evidence remains in the audit.
func (c *Client) SubscribeFilterLogs(ctx context.Context, q ethereum.FilterQuery, ch chan<- types.Log) (ethereum.Subscription, error) {
	var filter ethapi.FilterQuery
	return startSubscription(c, ctx, adapterbridge.SubscriptionLogs, "eth_subscribe:logs", ch,
		func(l adapterbridge.InputLimits) (adapterbridge.InputShape, error) { return measureMemoryInput(l, q) },
		func() (uint64, bool) { return observeFilterInput(q) },
		func() error { var err error; filter, _, err = FromGethFilterQuery(q); return err },
		func() { q = ethereum.FilterQuery{}; filter = ethapi.FilterQuery{} },
		func(setup context.Context, core *ethguard.Client) (nativeSubscription[ethguard.LogsEvent], error) {
			return core.SubscribeFilterLogs(setup, filter, ethguard.DefaultLogsSubscriptionPolicy())
		}, func(event ethguard.LogsEvent) ([]types.Log, ConversionReport, error) {
			count := 0
			for _, delivery := range event.Path.Appended {
				count += len(delivery.Logs)
			}
			out := make([]types.Log, 0, count)
			var report ConversionReport
			for _, delivery := range event.Path.Appended {
				for _, log := range delivery.Logs {
					value, r, err := ToGethLog(log)
					report.merge(r)
					if err != nil {
						return nil, report, err
					}
					out = append(out, value)
				}
			}
			return out, report, nil
		}, func(event ethguard.LogsEvent) *SubscriptionAudit { return &SubscriptionAudit{Logs: &event} })
}

// SubscribeTransactionReceipts emits one complete receipt slice per appended
// block. Empty selected blocks retain an empty slice; retractions terminate.
func (c *Client) SubscribeTransactionReceipts(ctx context.Context, q *ethereum.TransactionReceiptsQuery, ch chan<- []*types.Receipt) (ethereum.Subscription, error) {
	var filter *ethapi.TransactionReceiptsQuery
	return startSubscription(c, ctx, adapterbridge.SubscriptionReceipts, "eth_subscribe:transactionReceipts", ch,
		func(l adapterbridge.InputLimits) (adapterbridge.InputShape, error) {
			if q == nil {
				return adapterbridge.InputShape{}, nil
			}
			return measureMemoryInput(l, q)
		}, func() (uint64, bool) { return observeReceiptsInput(q) },
		func() error {
			if q != nil {
				hashes := make([]ethapi.Hash, len(q.TransactionHashes))
				for i, hash := range q.TransactionHashes {
					hashes[i] = ethapi.Hash(hash.Hex())
				}
				filter = &ethapi.TransactionReceiptsQuery{TransactionHashes: &hashes}
			}
			return nil
		},
		func() { q = nil; filter = nil },
		func(setup context.Context, core *ethguard.Client) (nativeSubscription[ethguard.ReceiptsEvent], error) {
			return core.SubscribeTransactionReceipts(setup, filter, ethguard.DefaultReceiptsSubscriptionPolicy())
		}, func(event ethguard.ReceiptsEvent) ([][]*types.Receipt, ConversionReport, error) {
			out := make([][]*types.Receipt, len(event.Path.Appended))
			var report ConversionReport
			for i, delivery := range event.Path.Appended {
				values, r, err := toGethReceipts(delivery.Receipts)
				report.merge(r)
				if err != nil {
					return nil, report, err
				}
				out[i] = values
			}
			return out, report, nil
		}, func(event ethguard.ReceiptsEvent) *SubscriptionAudit { return &SubscriptionAudit{Receipts: &event} })
}

func nativeRetraction[E any](event E) bool {
	switch event := any(event).(type) {
	case ethguard.HeadEvent:
		return len(event.Path.Retracted) > 0
	case ethguard.LogsEvent:
		return len(event.Path.Retracted) > 0
	case ethguard.ReceiptsEvent:
		return len(event.Path.Retracted) > 0
	}
	return false
}
