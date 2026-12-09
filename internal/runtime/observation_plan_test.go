package runtime

import (
	"math"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
)

func composedObserved(t *testing.T, upstreams []config.Upstream) *Runtime {
	t.Helper()
	r, err := Compose(Composition{PublicMemory: true, Upstreams: upstreams})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestObservationPlanUsesPureAmountsWithoutCapabilities(t *testing.T) {
	r := composedObserved(t, []config.Upstream{{Endpoint: "http://localhost:18545"}})
	if r.CallMemoryEnabled() || r.callPolicy != nil || r.processing != nil || r.SubscriptionResources() != nil {
		t.Fatal("observation acquired enforcement capabilities")
	}
	declared, err := DefaultMemoryPlan(MemoryTopology{Members: 1, HTTPMembers: 1})
	if err != nil {
		t.Fatal(err)
	}
	plan := r.ObservationPlan(CallEntryNativeRead, methods.MethodChainID, 0)
	if plan.ActiveBytes != declared.SmallNative.TotalBytes-declared.SmallNative.HTTPHeaderBytes || !plan.Incomplete || plan.Overflow {
		t.Fatalf("header double charged: %+v", plan)
	}
	before := r.MemoryUsage()
	for _, entry := range []CallEntry{CallEntryRawSample, CallEntryGenericRead, CallEntryUnsupported} {
		unknown := r.ObservationPlan(entry, strings.Repeat("x", 2<<20), 0)
		if unknown.ActiveBytes == 0 || !unknown.Incomplete {
			t.Fatalf("unknown lost nominal declaration: %+v", unknown)
		}
	}
	if after := r.MemoryUsage(); after != before {
		t.Fatalf("selector mutated ledger: %+v", after)
	}
	lease := r.observeHTTPHeader(10 << 20)
	if r.MemoryUsage().ActiveBytes == 0 || r.MemoryUsage().ObservedRoots != 0 {
		t.Fatal("header lifetime was not separate non-root A")
	}
	lease.Release()
	if r.MemoryUsage().ActiveBytes != 0 {
		t.Fatal("header did not retire")
	}
}

func TestObservationPlansSyncAdapterAndOverflow(t *testing.T) {
	r := composedObserved(t, []config.Upstream{{Endpoint: "ws://localhost:18546"}})
	native := r.ObservationPlan(CallEntryTransactionSync, methods.MethodSendRawTransaction, 0)
	adapted := r.ObservationPlan(CallEntryTransactionSync, methods.MethodSendRawTransaction, AdapterReceipt)
	if native.ActiveBytes != 0 || native.BroadcastBytes == 0 || native.ReceiptBytes == 0 || native.ResidentBytes == 0 || adapted.BroadcastBytes <= native.BroadcastBytes || adapted.ReceiptBytes <= native.ReceiptBytes || adapted.ResidentBytes <= native.ResidentBytes {
		t.Fatalf("Sync amounts: %+v %+v", native, adapted)
	}
	sub := r.SubscriptionObservationPlan()
	if sub.SetupBytes == 0 || sub.RecoveryBytes == 0 || sub.BridgeBytes != adapterSubscriptionResidentBytes {
		t.Fatalf("subscription declarations: %+v", sub)
	}
	r.observationPolicy.Heavy.FixedBytes = math.MaxUint64
	if got := r.ObservationPlan(CallEntryRawSample, "anything", 0); !got.Overflow || got.ActiveBytes != math.MaxUint64 {
		t.Fatalf("overflow: %+v", got)
	}
}

func TestObservationDuplexUsesActualDefaultsAndMixedMembership(t *testing.T) {
	r := composedObserved(t, []config.Upstream{{Endpoint: "http://localhost:18545"}, {Endpoint: "ws://localhost:18546"}, {Endpoint: "ws://localhost:18547"}})
	sources, sourceErr := r.SubscriptionSources()
	if sourceErr != nil || len(sources) != 2 {
		t.Fatal("mixed subscription membership changed")
	}
	lease := r.observeDuplexConnection()
	minimum, err := minimumDuplexResident(DuplexMemoryPolicy{ReadLimit: 32 << 20, PendingMessages: 256, PendingBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	amount := 2*(minimum-3*(32<<20)) + 4*(32<<20) + (256 << 10)
	if got := r.MemoryUsage(); got.ResidentBytes != amount || got.ResidentOwners != 1 {
		t.Fatalf("ordinary used bounded defaults: %+v", got)
	}
	second := r.observeDuplexConnection()
	lease.Release()
	if got := r.MemoryUsage(); got.PeakResidentBytes != 2*amount || got.ResidentBytes != amount {
		t.Fatalf("generations do not overlap: %+v", got)
	}
	second.Release()
}

func TestObservedTransactionForeignHandleDoesNotChangeAuthority(t *testing.T) {
	a := composedObserved(t, []config.Upstream{{Endpoint: "http://localhost:18545"}})
	b := composedObserved(t, []config.Upstream{{Endpoint: "http://localhost:18546"}})
	foreign := a.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: 7})
	observation := b.transactionObservation(&TransactionObservation{Broadcast: foreign, ReceiptBytes: 1})
	if observation.Broadcast == foreign || b.MemoryUsage().ActiveBytes == 0 || a.MemoryUsage().ActiveBytes != 7 {
		t.Fatal("foreign observation borrowed or mutated")
	}
	observation.Broadcast.Release()
	foreign.Release()
}

func TestObservedTransactionCopiedStaleAndDisabledIsolation(t *testing.T) {
	r := composedObserved(t, []config.Upstream{{Endpoint: "http://localhost:18545"}})
	original := r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: 7})
	copied := *original
	for _, candidate := range []*MemoryObservation{&copied, nil} {
		got := r.transactionObservation(&TransactionObservation{Broadcast: candidate})
		if got.Broadcast == candidate || r.MemoryUsage().ActiveBytes <= 7 {
			t.Fatal("copied observation reused")
		}
		got.Broadcast.Release()
	}
	original.Release()
	stale := r.transactionObservation(&TransactionObservation{Broadcast: original})
	if stale.Broadcast == original {
		t.Fatal("stale observation reused")
	}
	stale.Broadcast.Release()
	live := r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: 9})
	disabled := &Runtime{}
	if disabled.transactionObservation(&TransactionObservation{Broadcast: live}) != nil || r.MemoryUsage().ActiveBytes != 9 {
		t.Fatal("disabled runtime consumed foreign observation")
	}
	enforced, err := Compose(Composition{PublicMemory: true, MaxMemoryBytes: math.MaxUint64, Upstreams: []config.Upstream{{Endpoint: "http://localhost:18546"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer enforced.Close()
	if enforced.transactionObservation(&TransactionObservation{Broadcast: live}) != nil || r.MemoryUsage().ActiveBytes != 9 {
		t.Fatal("enforcing runtime consumed foreign observation")
	}
	live.Release()
}
