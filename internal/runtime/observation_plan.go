package runtime

import (
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// OperationObservationPlan selects nominal amounts only. No bounds in this
// declaration authorize work or reject an ordinary operation.
type OperationObservationPlan struct {
	ActiveBytes, ResidentBytes, BroadcastBytes, ReceiptBytes uint64
	Incomplete, Overflow                                     bool
}

type SubscriptionObservationPlan struct {
	SetupBytes, RecoveryBytes, BridgeBytes uint64
	Incomplete, Overflow                   bool
}

func (r *Runtime) ObservationPlan(entry CallEntry, method string, output AdapterOutput) OperationObservationPlan {
	plan := OperationObservationPlan{Incomplete: true}
	if r == nil || r.observationPolicy == nil {
		return plan
	}
	policy := r.observationPolicy
	work := policy.Heavy
	switch entry {
	case CallEntryAnchor:
		if method == "" {
			work = policy.Small
		}
	case CallEntryNativeRead, CallEntryNativeQuantity, CallEntryGenericRead:
		if methodPlan, ok := r.plans[method]; ok {
			switch methodPlan.Workload {
			case adjudication.WorkloadQuantityNoParams, adjudication.WorkloadSmall:
				work = policy.Small
			case adjudication.WorkloadDynamic:
				work = policy.Dynamic
			}
		}
	case CallEntryBroadcast, CallEntryRawSample, CallEntryTransactionSync:
	}
	amount, err := worksetBytes(work, r.pool.Len())
	if entry == CallEntryTransactionSync {
		receiptWork := policy.Heavy
		if p, ok := r.plans[methods.MethodGetTransactionReceipt]; ok {
			switch p.Workload {
			case adjudication.WorkloadQuantityNoParams, adjudication.WorkloadSmall:
				receiptWork = policy.Small
			case adjudication.WorkloadDynamic:
				receiptWork = policy.Dynamic
			}
		}
		receipt, receiptErr := worksetBytes(receiptWork, r.pool.Len())
		if output != 0 && err == nil && receiptErr == nil {
			amount, receipt, err = adapterTransactionBytes(amount, receipt, work.Limits, receiptWork.Limits)
		}
		retained, retainedErr := transactionSyncRetainedBytes(amount, receipt)
		plan.BroadcastBytes, plan.ReceiptBytes, plan.ResidentBytes = amount, receipt, retained
		if err != nil || receiptErr != nil || retainedErr != nil {
			plan.BroadcastBytes, plan.ReceiptBytes, plan.ResidentBytes = math.MaxUint64, math.MaxUint64, math.MaxUint64
			plan.Overflow = true
		}
		return plan
	}
	if output != 0 && err == nil {
		if !validAdapterOutput(entry, method, output) {
			// Unknown declarations keep the conservative full-block conversion
			// allowance while preserving the old operation's business behavior.
			work = policy.Heavy
			amount, err = worksetBytes(work, r.pool.Len())
			output = AdapterFullBlock
		}
		if err == nil {
			amount, err = adapterCallBytes(amount, work.Limits, method, output)
		}
	}
	if err != nil {
		amount, plan.Overflow = math.MaxUint64, true
	}
	plan.ActiveBytes = amount
	return plan
}

func (r *Runtime) SubscriptionObservationPlan() SubscriptionObservationPlan {
	plan := SubscriptionObservationPlan{SetupBytes: 64 << 10, BridgeBytes: adapterSubscriptionResidentBytes, Incomplete: true}
	if r == nil || r.observationPolicy == nil {
		return plan
	}
	// Recovery excludes the reader and decode workspaces already in resident
	// ownership. These are the raw preparation/delivery terms, with the actual
	// ordinary duplex message ceiling, not the positive mode's smaller ceiling.
	a := memoryArithmetic{}
	const p, j, depth, response, identity = uint64(256), uint64(4), uint64(2), uint64(32 << 20), uint64(32 << 20)
	prepare := a.add(a.mul(a.mul(4, depth), p), a.mul(a.mul(256, depth), j))
	shells := a.add(uint64(unsafe.Sizeof(pool.Emission{})), uint64(unsafe.Sizeof(rpc.Observation{})), a.mul(2, uint64(unsafe.Sizeof(rpc.RPCError{}))))
	plan.RecoveryBytes = a.mul(2, a.add(prepare, a.mul(4, p+96), a.mul(8, a.add(response, identity)), response, shells, 64<<10))
	if a.overflow {
		plan.RecoveryBytes, plan.Overflow = math.MaxUint64, true
	}
	return plan
}

// A foreign, copied or already retired observation is metadata, not execution
// authority. Keep the call valid and record an independent incomplete round.
func (r *Runtime) transactionObservation(input *TransactionObservation) *TransactionObservation {
	if input == nil || r == nil || r.callMemory == nil || r.callMemory.mode != memoryObserve {
		return nil
	}
	valid := false
	if o := input.Broadcast; o != nil && o.budget == r.callMemory {
		o.budget.mu.Lock()
		valid = o.self == o && !o.sealed && o.refs != 0 && o.spec.Class == ObservationActive
		o.budget.mu.Unlock()
	}
	if valid {
		return input
	}
	plan := r.ObservationPlan(CallEntryTransactionSync, methods.MethodSendRawTransaction, 0)
	return &TransactionObservation{
		Broadcast:    r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: plan.BroadcastBytes, Incomplete: true, Overflow: plan.Overflow}),
		ReceiptBytes: plan.ReceiptBytes, Incomplete: true, Overflow: plan.Overflow,
	}
}
