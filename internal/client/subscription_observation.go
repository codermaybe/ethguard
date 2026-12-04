package client

import (
	"sync"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
)

// A closed subscription can remain caller-owned after its workers and source
// graph have retired. Keep only the accounting ledger in its observer.
type subscriptionMemoryObserver struct {
	begin func(runtime.ObservationSpec) *runtime.MemoryObservation
}

func (o subscriptionMemoryObserver) Active(bytes uint64, incomplete, overflow bool) sub.MemoryObservation {
	return o.begin(runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: bytes, Incomplete: incomplete, Overflow: overflow})
}
func (o subscriptionMemoryObserver) Resident(bytes uint64, incomplete, overflow bool) sub.MemoryObservation {
	return o.begin(runtime.ObservationSpec{Class: runtime.ObservationResident, Bytes: bytes, Incomplete: incomplete, Overflow: overflow})
}
func (o subscriptionMemoryObserver) Activity() sub.MemoryObservation {
	return o.begin(runtime.ObservationSpec{Class: runtime.ObservationActivityOnly})
}

func (c *Client) subscriptionObservationOptions() *sub.MemoryObservationOptions {
	if c == nil || c.owner == nil || c.runtime == nil || c.runtime.CallMemoryEnabled() {
		return nil
	}
	begin := c.runtime.ObservationFactory()
	if begin == nil {
		return nil
	}
	p := c.runtime.SubscriptionObservationPlan()
	return &sub.MemoryObservationOptions{Observer: subscriptionMemoryObserver{begin: begin}, RecoveryBytes: p.RecoveryBytes, RecoveryIncomplete: p.Incomplete, RecoveryOverflow: p.Overflow}
}
func (c *Client) observeSubscriptionSetup(kind adapterbridge.SubscriptionKind, input uint64, overflow bool) func() {
	if c == nil || c.owner == nil || c.runtime == nil || c.runtime.CallMemoryEnabled() {
		return func() {}
	}
	if a := c.subscriptionObservation; a != nil {
		if release := a.claim(c, kind); release != nil {
			return release
		}
	}
	p := c.runtime.SubscriptionObservationPlan()
	setup := c.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: p.SetupBytes, Root: true, Incomplete: p.Incomplete || c.observation != nil || c.subscriptionObservation != nil, Overflow: p.Overflow})
	var borrowed *runtime.MemoryObservation
	if input != 0 || overflow {
		borrowed = c.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: input, Incomplete: overflow, Overflow: overflow})
	}
	return func() { borrowed.Release(); setup.Release() }
}

type adapterSubscriptionObservation struct {
	mu                      sync.Mutex
	owner                   *owner
	view                    *Client
	runtime                 *runtime.Runtime
	kind                    adapterbridge.SubscriptionKind
	setup                   *runtime.MemoryObservation
	bridgeBytes             uint64
	claimed, active, sealed bool
}

func (c *Client) ObserveAdapterSubscription(declaration adapterbridge.SubscriptionDeclaration, work func(*Client, adapterbridge.SubscriptionObservation)) {
	if work == nil {
		return
	}
	if c == nil || c.owner == nil || c.runtime == nil || c.runtime.CallMemoryEnabled() {
		work(c, nil)
		return
	}
	p := c.runtime.SubscriptionObservationPlan()
	setup := c.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: p.SetupBytes, Root: true, Incomplete: p.Incomplete, Overflow: p.Overflow})
	if setup == nil {
		work(c, nil)
		return
	}
	a := &adapterSubscriptionObservation{owner: c.owner, runtime: c.runtime, kind: declaration.Kind, setup: setup, bridgeBytes: p.BridgeBytes}
	a.view = &Client{owner: c.owner, subscriptionObservation: a}
	defer a.seal()
	work(a.view, a)
}
func (a *adapterSubscriptionObservation) claim(c *Client, kind adapterbridge.SubscriptionKind) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sealed || a.claimed || a.view != c || a.owner != c.owner || a.kind != kind {
		return nil
	}
	a.claimed, a.active = true, true
	return sync.OnceFunc(func() {
		a.mu.Lock()
		a.active = false
		release := a.sealed
		a.mu.Unlock()
		if release {
			a.setup.Release()
		}
	})
}
func (a *adapterSubscriptionObservation) seal() {
	a.mu.Lock()
	a.sealed = true
	release := !a.active
	a.mu.Unlock()
	if release {
		a.setup.Release()
	}
}
func (a *adapterSubscriptionObservation) Input(bytes uint64, incomplete, overflow bool) adapterbridge.ObservationLease {
	return &adapterInputObservation{MemoryObservation: a.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: bytes, Incomplete: incomplete, Overflow: overflow}), drop: a.setup.Retain(), root: a.setup}
}
func (a *adapterSubscriptionObservation) Stream() adapterbridge.ObservationLease {
	return a.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationResident, Bytes: a.bridgeBytes})
}

// The input estimate reads only concrete lengths; validation and conversion
// retain their original positions and never run for accounting.
type subscriptionInputSize struct {
	bytes    uint64
	overflow bool
}

func (s *subscriptionInputSize) add(n uint64) {
	if n > ^uint64(0)-s.bytes {
		s.bytes = ^uint64(0)
		s.overflow = true
	} else {
		s.bytes += n
	}
}
func (s *subscriptionInputSize) text(n int) {
	if uint64(n) > (^uint64(0)-256)/64 {
		s.add(^uint64(0))
		s.overflow = true
	} else {
		s.add(uint64(n)*64 + 256)
	}
}
func observedLogsInput(q ethapi.FilterQuery) (uint64, bool) {
	s := subscriptionInputSize{bytes: 4096}
	address := func(a *ethapi.FilterAddress) {
		if a == nil {
			return
		}
		if a.Address != nil {
			s.text(len(*a.Address))
		}
		if a.Addresses != nil {
			for _, v := range *a.Addresses {
				s.text(len(v))
			}
		}
	}
	topics := func(t **[]ethapi.FilterTopic) {
		if t == nil || *t == nil {
			return
		}
		for _, v := range **t {
			s.add(256)
			if v.SingleTopicMatch != nil {
				s.text(len(*v.SingleTopicMatch))
			}
			if v.MultipleTopicMatch != nil {
				for _, h := range *v.MultipleTopicMatch {
					s.text(len(h))
				}
			}
		}
	}
	block := func(b *ethapi.FilterBlock) {
		if b == nil {
			return
		}
		if b.BlockNumber != nil {
			s.text(len(*b.BlockNumber))
		}
		if b.BlockTag != nil {
			s.text(len(*b.BlockTag))
		}
	}
	if r := q.FilterByBlockRange; r != nil {
		address(r.Address)
		topics(r.Topics)
		block(r.FromBlock)
		block(r.ToBlock)
		for k, v := range r.AdditionalProperties {
			s.text(len(k))
			s.text(len(v))
		}
	}
	if h := q.FilterByBlockHash; h != nil {
		address(h.Address)
		topics(h.Topics)
		s.text(len(h.BlockHash))
		for k, v := range h.AdditionalProperties {
			s.text(len(k))
			s.text(len(v))
		}
	}
	return s.bytes, s.overflow
}
func observedReceiptsInput(q *ethapi.TransactionReceiptsQuery) (uint64, bool) {
	s := subscriptionInputSize{bytes: 4096}
	if q != nil && q.TransactionHashes != nil {
		for _, h := range *q.TransactionHashes {
			s.text(len(h))
		}
	}
	return s.bytes, s.overflow
}

type adapterInputObservation struct {
	*runtime.MemoryObservation
	drop func()
	root *runtime.MemoryObservation
	once sync.Once
}

func (o *adapterInputObservation) Release() {
	o.once.Do(func() { o.MemoryObservation.Release(); o.drop() })
}

func (o *adapterInputObservation) Retain() func() {
	first, second := o.MemoryObservation.Retain(), o.root.Retain()
	return sync.OnceFunc(func() { first(); second() })
}
