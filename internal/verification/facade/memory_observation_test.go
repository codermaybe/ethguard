package ethguard_test

import (
	"context"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestPublicOrdinaryAdapterObservationPreservesNativeCapture(t *testing.T) {
	node := rpctest.NewNode(1)
	defer node.Close()
	core, err := ethguard.Open(ethguard.Config{Endpoints: []string{node.URL()}, ChainID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	ctx, capture := ethguard.WithResult(context.Background())
	ctx, err = ethguard.WithSourceEvidence(ctx, 4096)
	if err != nil {
		t.Fatal(err)
	}
	audits := 0
	adapter := ethadapter.New(core, ethadapter.WithAudit(func(_ context.Context, event ethadapter.AuditEvent) {
		audits++
		status := core.Status().Memory
		if status.Enforcing || !status.Nominal || status.ObservedRoots != 1 || status.Entries != 0 || status.ActiveBytes == 0 || status.EvidenceActiveBytes == 0 {
			t.Errorf("ordinary audit ownership: %+v", status)
		}
		if _, published, err := capture.Result(); !published || err != nil {
			t.Errorf("native capture not published before adapter audit: %v / %v", published, err)
		}
		if event.CoreErr != nil || event.AdapterErr != nil {
			t.Errorf("audit failed: %+v", event)
		}
	}))
	chainID, err := adapter.ChainID(ctx)
	if err != nil || chainID == nil || chainID.Uint64() != 1 || audits != 1 {
		t.Fatalf("ChainID = %v / %v, audits=%d", chainID, err, audits)
	}
	status := core.Status().Memory
	if status.ObservedRoots != 0 || status.ActiveBytes != 0 || status.EvidenceActiveBytes != 0 || status.PeakObservedRoots != 1 || status.RejectedCapacity != 0 || status.WaitCount != 0 {
		t.Fatalf("public observation not settled: %+v", status)
	}
}
