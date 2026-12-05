package runtime

import (
	"errors"
	"math"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
)

func TestAdapterMemoryCompleteAmountAndOutputFamilies(t *testing.T) {
	policy := workloadMemoryPolicy()
	policy.CapacityBytes = 1 << 32
	r := callMemoryRuntime(t, 1, &policy)
	identity := []string{methods.MethodChainID, methods.MethodNetVersion, methods.MethodBlockNumber, methods.MethodPeerCount,
		methods.MethodGasPrice, methods.MethodMaxPriorityFeePerGas, methods.MethodBlobBaseFee, methods.MethodGetBalance,
		methods.MethodGetTransactionCount, methods.MethodGetStorageAt, methods.MethodGetCode, methods.MethodGetBlockTransactionCountByHash,
		methods.MethodGetBlockTransactionCountByNumber, methods.MethodGetTransactionByBlockHashAndIndex, methods.MethodCall, methods.MethodEstimateGas}
	type shape struct {
		method string
		output AdapterOutput
		to     uint64
	}
	var shapes []shape
	for _, method := range identity {
		shapes = append(shapes, shape{method, AdapterIdentity, 0})
	}
	shapes = append(shapes, []shape{
		{methods.MethodGetBlockByHash, AdapterHeader, 4096}, {methods.MethodGetBlockByNumber, AdapterHeader, 4096},
		{methods.MethodGetBlockByHash, AdapterFullBlock, 4096 + 32771}, {methods.MethodGetBlockByNumber, AdapterFullBlock, 4096 + 32771},
		{methods.MethodGetTransactionByHash, AdapterTransaction, 4096}, {methods.MethodGetTransactionByBlockHashAndIndex, AdapterTransaction, 4096},
		{methods.MethodGetTransactionReceipt, AdapterReceipt, 4096}, {methods.MethodGetBlockReceipts, AdapterBlockReceipts, 4096},
		{methods.MethodGetLogs, AdapterLogs, 1 << 20}, {methods.MethodFeeHistory, AdapterFeeHistory, 4096},
		{methods.MethodSimulateV1, AdapterSimulate, 4096}, {methods.MethodSyncing, AdapterSyncProgress, 0},
	}...)
	for _, tc := range shapes {
		t.Run(tc.method+"/"+string(rune('0'+tc.output)), func(t *testing.T) {
			work, err := r.entryWorkset(CallEntryNativeRead, tc.method)
			if err != nil {
				t.Fatal(err)
			}
			base, _ := worksetBytes(work, 1)
			from := uint64(256 * (4096 + 1024))
			if adapterNoParams(tc.method) {
				from = 0
			}
			want := 2*base + from + 256*tc.to + 65536
			root, _, err := r.BeginAdapterCallEntry(t.Context(), CallEntryNativeRead, tc.method, tc.output)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Release()
			if root.lease.requested != want || root.evidenceGenerations != 4 || r.CallMemoryUsage().ReservedBytes != 0 {
				t.Fatalf("incomplete declaration: %d want %d", root.lease.requested, want)
			}
			if _, err = root.AwaitAdmission(t.Context()); err != nil {
				t.Fatal(err)
			}
			if r.CallMemoryUsage().ReservedBytes != want {
				t.Fatal("admission changed declared amount")
			}
			root.Release()
		})
	}
	for _, tc := range []shape{{methods.MethodChainID, AdapterHeader, 0}, {methods.MethodGetBlockByHash, AdapterIdentity, 0}, {methods.MethodGetLogs, AdapterTransaction, 0}, {"eth_unknown", AdapterIdentity, 0}} {
		root, _, err := r.BeginAdapterCallEntry(t.Context(), CallEntryNativeRead, tc.method, tc.output)
		if root != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("illegal output admitted: %+v %v", tc, err)
		}
	}
	residentAssertIdle(t, r, 0)
}

func TestAdapterMemoryExactCapacityFastClassAndCheckedOverflow(t *testing.T) {
	p := workloadMemoryPolicy()
	base, _ := worksetBytes(p.Small, 1)
	amount, _ := adapterCallBytes(base, p.Small.Limits, methods.MethodChainID, AdapterIdentity)
	for _, short := range []uint64{0, 1} {
		p.CapacityBytes = amount - short
		r := callMemoryRuntime(t, 1, &p)
		root, _, err := r.BeginAdapterCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID, AdapterIdentity)
		if short != 0 {
			if root != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage().Entries != 0 {
				t.Fatal("short complete amount entered", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := root.AwaitAdmission(t.Context()); err != nil {
			t.Fatal(err)
		}
		root.Release()
	}
	p.CapacityBytes, p.FastMaxBytes, p.FastBytes = 4*amount, base, base
	p.FastEntries, p.MaxCalls = 1, 2
	r := callMemoryRuntime(t, 1, &p)
	root, _, err := r.BeginAdapterCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID, AdapterIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if root.lease.budget.isFast(root.lease.requested) {
		t.Fatal("adapter classified by native prefix")
	}
	root.Release()
	for _, check := range []func() error{
		func() error {
			_, err := adapterCallBytes(math.MaxUint64/2+1, p.Small.Limits, methods.MethodChainID, AdapterIdentity)
			return err
		},
		func() error {
			limits := p.Small.Limits
			limits.Request.MaxItems = math.MaxUint64
			_, err := adapterFromBytes(limits, methods.MethodCall)
			return err
		},
		func() error { _, err := adapterScale(math.MaxUint64); return err },
	} {
		if !errors.Is(check(), rpc.ErrMemoryBudget) {
			t.Fatal("overflow admitted")
		}
	}
}

func TestAdapterMemoryFullDiagnosticsUsesCompleteBaseTwice(t *testing.T) {
	p := workloadMemoryPolicy()
	plain, _ := worksetBytes(p.Heavy, 2)
	ordinary, _ := adapterCallBytes(plain, p.Heavy.Limits, methods.MethodGetBlockByHash, AdapterHeader)
	p.Heavy.Limits.FieldAggregation = fullMemoryLimits()
	full, err := worksetBytes(p.Heavy, 2)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := adapterCallBytes(full, p.Heavy.Limits, methods.MethodGetBlockByHash, AdapterHeader)
	if err != nil || full <= plain || adapter-ordinary != 2*(full-plain) {
		t.Fatalf("diagnostic audit omitted: %d %d %v", ordinary, adapter, err)
	}
}

func TestAdapterMemorySyncUsesOneExpandedMaximumAndResident(t *testing.T) {
	p := transactionSessionPolicy(t)
	p.MaxCalls = 1
	write, _ := worksetBytes(p.Heavy, 1)
	receipt, _ := worksetBytes(p.Dynamic, 1)
	write, receipt, err := adapterTransactionBytes(write, receipt, p.Heavy.Limits, p.Dynamic.Limits)
	if err != nil {
		t.Fatal(err)
	}
	retained, _ := transactionSyncRetainedBytes(write, receipt)
	p.CapacityBytes = p.BaselineBytes + max(write, receipt) + retained
	r := callMemoryRuntime(t, 1, &p)
	root, _, err := r.BeginAdapterCallEntry(t.Context(), CallEntryTransactionSync, methods.MethodSendRawTransaction, AdapterReceipt)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Release()
	if root.lease.requested != max(write, receipt) || root.session.retained != retained || root.evidenceGenerations != 4 {
		t.Fatal("Sync did not select expanded amounts before entry")
	}
	if _, err := root.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	transactionSessionWait(t, r, root, t.Context())
	for range 2 {
		_, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(child *CallReservation) { transactionSessionConsumeReceipt(t, r, child, t.Context()) })
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := r.CallMemoryUsage(); got.ReservedBytes != 0 || got.ResidentReservedBytes != retained || got.Entries != 1 {
		t.Fatalf("Sync refunded root: %+v", got)
	}
	release, err := root.AcquireProcessing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	root.Release()
	transactionSessionAssertIdle(t, r)
}

func TestAdapterMemoryEvidenceFourthGenerationExactAndShort(t *testing.T) {
	cfg := sourcecapture.Config{BudgetBytes: 4096}
	amount, err := sourcecapture.ControlledWorksetBytesForGenerations(cfg, 4)
	if err != nil {
		t.Fatal(err)
	}
	for _, short := range []uint64{0, 1} {
		p := workloadMemoryPolicy()
		p.BaselineBytes, p.EvidenceBytes, p.CapacityBytes = residentTestBaseline, amount-short, 1<<30
		r := callMemoryRuntime(t, 1, &p)
		root, _, err := r.BeginAdapterCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID, AdapterIdentity)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := root.AwaitAdmission(t.Context()); err != nil {
			t.Fatal(err)
		}
		sourceCapture, err := root.PrepareEvidence(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		sourceCapture.Record("response", "eth_chainId", rpc.SourceRef{ID: "node"}, []byte(`"0x1"`), "")
		snapshot := sourceCapture.Snapshot()
		if short == 0 && (r.CallMemoryUsage().EvidenceReservedBytes != amount || snapshot.Bytes == 0) {
			t.Fatal("fourth generation not retained")
		}
		if short != 0 && (r.CallMemoryUsage().EvidenceReservedBytes != 0 || snapshot.Bytes != 0 || !snapshot.Truncated) {
			t.Fatal("short E retained fourth generation")
		}
		if _, err := root.PrepareEvidence(t.Context(), cfg); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("adapter attempted E twice")
		}
		root.Release()
		residentAssertIdle(t, r, p.BaselineBytes+p.EvidenceBytes)
	}
}
