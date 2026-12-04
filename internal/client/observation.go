package client

import (
	"math"
	"sync"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
)

// operationTracking records ownership only. It has no admission, processing,
// cancellation or transport capability.
type operationTracking struct {
	runtime                   *runtime.Runtime
	root, broadcast, evidence *runtime.MemoryObservation
	transaction               *runtime.TransactionObservation
	generations               uint8
	adapter                   *adapterObservation
}

func newOperationTracking(c *Client, entry runtime.CallEntry, method string, output runtime.AdapterOutput, incomplete bool) *operationTracking {
	if c == nil || c.owner == nil || c.runtime == nil || c.runtime.CallMemoryEnabled() {
		return nil
	}
	p := c.runtime.ObservationPlan(entry, method, output)
	spec := runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: p.ActiveBytes, Incomplete: p.Incomplete || incomplete, Overflow: p.Overflow, Root: true}
	if entry == runtime.CallEntryTransactionSync {
		spec.Class, spec.Bytes = runtime.ObservationResident, p.ResidentBytes
	}
	root := c.runtime.BeginObservation(spec)
	if root == nil {
		return nil
	}
	t := &operationTracking{runtime: c.runtime, root: root, generations: 3}
	if output != 0 {
		t.generations = 4
	}
	if entry == runtime.CallEntryTransactionSync {
		t.broadcast = c.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationActive, Bytes: p.BroadcastBytes, Incomplete: p.Incomplete || incomplete, Overflow: p.Overflow})
		t.transaction = &runtime.TransactionObservation{Broadcast: t.broadcast, ReceiptBytes: p.ReceiptBytes, Incomplete: p.Incomplete || incomplete, Overflow: p.Overflow}
	}
	return t
}
func (t *operationTracking) retain() func() {
	if t == nil {
		return func() {}
	}
	return t.root.Retain()
}
func (t *operationTracking) collect(cfg sourcecapture.Config) {
	if t == nil || t.evidence != nil {
		return
	}
	n, err := sourcecapture.ControlledWorksetBytesForGenerations(cfg, t.generations)
	if err != nil {
		n = math.MaxUint64
	}
	t.evidence = t.runtime.BeginObservation(runtime.ObservationSpec{Class: runtime.ObservationEvidence, Bytes: n, Incomplete: err != nil, Overflow: err != nil})
}
func (t *operationTracking) release() {
	if t == nil {
		return
	}
	t.evidence.Release()
	t.broadcast.Release()
	t.root.Release()
}
func (t *operationTracking) done() {
	if t == nil {
		return
	}
	if t.adapter != nil {
		t.adapter.finishNative()
		return
	}
	t.release()
}
func (t *operationTracking) transactionObservation() *runtime.TransactionObservation {
	if t == nil {
		return nil
	}
	return t.transaction
}

type adapterObservation struct {
	mu                      sync.Mutex
	view                    *Client
	owner                   *owner
	declaration             adapterbridge.Declaration
	entry                   runtime.CallEntry
	tracking                *operationTracking
	claimed, active, sealed bool
}

// ObserveAdapterOperation wraps the original ordinary body. The view can lend
// this ownership once to the matching native invocation; no business rules or
// capture publication are moved to the wrapper.
func (c *Client) ObserveAdapterOperation(declaration adapterbridge.Declaration, work func(*Client)) {
	if work == nil {
		return
	}
	if c == nil || c.owner == nil || c.runtime == nil || c.runtime.CallMemoryEnabled() {
		work(c)
		return
	}
	entry, output, err := adapterDeclaration(declaration)
	tracking := newOperationTracking(c, entry, declaration.Method, output, err != nil)
	if tracking == nil {
		work(c)
		return
	}
	a := &adapterObservation{owner: c.owner, declaration: declaration, entry: entry, tracking: tracking}
	a.view = &Client{owner: c.owner, observation: a}
	defer a.seal()
	work(a.view)
}
func (a *adapterObservation) claim(c *Client, entry runtime.CallEntry, method string, output adapterbridge.OutputKind) *operationTracking {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sealed || a.claimed || c != a.view || c.owner != a.owner || entry != a.entry || method != a.declaration.Method || output != a.declaration.Output {
		return nil
	}
	a.claimed, a.active = true, true
	a.tracking.adapter = a
	return a.tracking
}
func (a *adapterObservation) seal() {
	a.mu.Lock()
	a.sealed = true
	release := !a.active
	a.mu.Unlock()
	if release {
		a.tracking.release()
	}
}
func (a *adapterObservation) finishNative() {
	a.mu.Lock()
	a.active = false
	release := a.sealed
	a.mu.Unlock()
	if release {
		a.tracking.release()
	}
}
