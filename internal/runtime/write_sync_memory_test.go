package runtime

import (
	"errors"
	"math"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestSyncMemoryRetentionAmountsAndOverflow(t *testing.T) {
	const fixed = uint64(64 << 10)
	amount, err := transactionSyncRetainedBytes(2, 3)
	if err != nil || amount != fixed+6+30 {
		t.Fatalf("retained generations: %d / %v", amount, err)
	}
	for _, pair := range [][2]uint64{{0, 1}, {1, 0}, {math.MaxUint64/3 + 1, 1}, {1, math.MaxUint64/10 + 1}, {math.MaxUint64 / 3, math.MaxUint64 / 10}, {(math.MaxUint64-fixed-10)/3 + 1, 1}} {
		if amount, err := transactionSyncRetainedBytes(pair[0], pair[1]); amount != 0 || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid retained amount %v: %d / %v", pair, amount, err)
		}
	}
	boundary := (uint64(math.MaxUint64) - fixed - 10) / 3
	if amount, err := transactionSyncRetainedBytes(boundary, 1); err != nil || amount != 3*boundary+10+fixed {
		t.Fatalf("valid upper boundary: %d / %v", amount, err)
	}
	for _, pair := range [][2]uint64{{3, 3}, {2, 4}} {
		if grown, err := transactionSyncRetainedBytes(pair[0], pair[1]); err != nil || grown <= amount {
			t.Fatalf("retention omitted a complete workset: %d / %v", grown, err)
		}
	}
}

func TestSyncMemoryAmountsFollowCompletePlansAndDiagnostics(t *testing.T) {
	for _, full := range []bool{false, true} {
		for _, receiptLarger := range []bool{false, true} {
			name := "broadcast"
			if receiptLarger {
				name = "receipt"
			}
			if full {
				name += "/full"
			}
			t.Run(name, func(t *testing.T) {
				policy := writeMemoryPolicy(t, 3)
				policy.BaselineBytes, policy.MaxResidents = 1<<20, 1
				if receiptLarger {
					policy.Dynamic.FixedBytes = 2 * fullMemoryAmount(t, policy.Heavy, 3)
				}
				if full {
					for _, work := range []*Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
						work.Limits.FieldAggregation = fullMemoryLimits()
					}
				}
				writeAmount := fullMemoryAmount(t, policy.Heavy, 3)
				receiptAmount := fullMemoryAmount(t, policy.Dynamic, 3)
				retained, err := transactionSyncRetainedBytes(writeAmount, receiptAmount)
				if err != nil {
					t.Fatal(err)
				}
				maximum := max(writeAmount, receiptAmount)
				policy.CapacityBytes = policy.BaselineBytes + retained + maximum
				in := callMemoryComposition(3, &policy)
				in.FullCoreDiagnostics = full
				r, err := Compose(in)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				writePlan, _, err := r.entryWorkset(CallEntryBroadcast, methods.MethodSendRawTransaction)
				if err != nil {
					t.Fatal(err)
				}
				receiptPlan, _, err := r.entryWorkset(CallEntryNativeRead, methods.MethodGetTransactionReceipt)
				if err != nil || fullMemoryAmount(t, writePlan, 3) != writeAmount || fullMemoryAmount(t, receiptPlan, 3) != receiptAmount {
					t.Fatal("fixture no longer describes the actual complete plans", err)
				}
				root, _, err := r.BeginCallEntry(t.Context(), CallEntryTransactionSync, methods.MethodSendRawTransaction)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Release()
				if root.lease.requested != maximum || root.session.retained != retained || r.CallMemoryUsage().ReservedBytes != 0 {
					t.Fatal("Sync did not freeze its complete maximum before admission")
				}
				if _, err := root.AwaitAdmission(t.Context()); err != nil {
					t.Fatal(err)
				}
				if usage := r.CallMemoryUsage(); usage.ReservedBytes != maximum || usage.ResidentReservedBytes != retained || usage.TotalReservedBytes != policy.CapacityBytes {
					t.Fatalf("exact complete plans did not fit: %+v", usage)
				}
				root.Release()
				residentAssertIdle(t, r, policy.BaselineBytes+policy.EvidenceBytes)
			})
		}
	}
}
