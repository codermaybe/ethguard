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

// Sync state is node-local. Select the first official answer without building
// a comparison key for the provider's extra counters.
func syncingSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:    MethodSyncing,
		Workload:  adjudication.WorkloadDynamic,
		Engine:    adjudication.NewCheckedLocalEngine(processSyncing, adjudication.RuleCompareObject),
		Normalize: normalizeSyncing,
	}
}

func syncingDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "SyncProgress",
		Alignment: "v1.17.10",
	}
}

func processSyncing(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	canonical, err := syncingobject.CanonicalChecked(view)
	if err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: syncing: %w", rpc.ErrMalformedResponse, err)
	}
	return adjudication.ProcessedValue{Canonical: canonical}, nil
}

// Standalone normalization compares the whole source object, including unknown
// counters that need not fit the generic JSON key's numeric representation.
func normalizeSyncing(value json.RawMessage) (string, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return "", err
	}
	if _, err := processSyncing(view); err != nil {
		return "", err
	}
	key, err := jsonsafe.EncodeCanonicalJSON(view)
	if err != nil {
		return "", fmt.Errorf("%w: syncing: %w", rpc.ErrMalformedResponse, err)
	}
	return string(key), nil
}
