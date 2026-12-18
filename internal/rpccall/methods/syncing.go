package methods

import (
	"encoding/json"
	"fmt"

	syncingobject "github.com/codermaybe/ethguard/internal/ethobject/syncing"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodSyncing is the JSON-RPC method spelling this file owns: the node
// sync-state read behind SyncProgress.
const MethodSyncing = "eth_syncing"

// syncingSpec is the method's execution contract: canonical JSON comparison
// over the local resolver; the value is node-local, so sources are sampled
// without clustering. No whole-key compatibility correction applies to this
// method.
func syncingSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodSyncing,
		Workload: adjudication.WorkloadDynamic, Engine: adjudication.NewCheckedLocalEngine(processSyncing, adjudication.RuleCompareObject), Normalize: normalizeSyncing,
	}
}

func syncingDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "SyncProgress",
		Alignment: "v1.17.10",
	}
}

// normalizeSyncing admits the two wire shapes the method defines: false for a
// fully synced node, or a progress object. JSON null, booleans other than
// false, and scalars are malformed answers, not local truth.
func normalizeSyncing(value json.RawMessage) (string, error) {
	return checkedResult(processSyncing)(value)
}

func processSyncing(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	canonical, err := syncingobject.CanonicalChecked(view)
	if err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: syncing: %w", rpc.ErrMalformedResponse, err)
	}
	key, err := jsonsafe.EncodeCanonicalJSON(view)
	if err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: syncing: %w", rpc.ErrMalformedResponse, err)
	}
	return adjudication.ProcessedValue{Key: string(key), Canonical: canonical}, nil
}
