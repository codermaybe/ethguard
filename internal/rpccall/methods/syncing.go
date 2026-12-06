package methods

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodSyncing is the JSON-RPC method spelling this file owns: the node
// sync-state read behind SyncProgress.
const MethodSyncing = "eth_syncing"

// syncingSpec is the method's compiled contract: canonical JSON comparison
// over the local resolver; the value is node-local, so sources are sampled
// without clustering. No whole-key compatibility correction applies to this
// method.
func syncingSpec() MethodSpec {
	return MethodSpec{
		Method:         MethodSyncing,
		Workload:       adjudication.WorkloadDynamic,
		Resolver:       ResolverLocal,
		ProcessChecked: processSyncing,
		Normalize:      normalizeSyncing,
		Encode:         encodeSyncing,
		CompareKind:    adjudication.RuleCompareObject,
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

// encodeSyncing keeps only official fields while the diagnostic comparison key
// retains the complete checked source, including unknown counters.
func encodeSyncing(raw json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, err
	}
	value, err := decodeSyncingChecked(view)
	if err != nil {
		return nil, err
	}
	return codec.MarshalNoEscape(value)
}

func processSyncing(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	value, err := decodeSyncingChecked(view)
	if err != nil {
		return adjudication.ProcessedValue{}, err
	}
	key, err := jsonsafe.EncodeCanonicalJSON(view)
	if err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: syncing: %w", rpc.ErrMalformedResponse, err)
	}
	canonical, err := codec.MarshalNoEscape(value)
	return adjudication.ProcessedValue{Key: string(key), Canonical: canonical}, err
}

func decodeSyncingChecked(view jsonsafe.Value) (ethapi.SyncingStatus, error) {
	if view.Kind() != 'f' && view.Kind() != '{' {
		return ethapi.SyncingStatus{}, fmt.Errorf("%w: syncing: expected false or an object", rpc.ErrMalformedResponse)
	}
	projected, err := response.ProjectResult(MethodSyncing, view)
	if err != nil {
		return ethapi.SyncingStatus{}, fmt.Errorf("%w: syncing: invalid official progress fields: %w", rpc.ErrMalformedResponse, err)
	}
	value, err := ethapi.NewSyncingResult(projected)
	if err != nil {
		return ethapi.SyncingStatus{}, fmt.Errorf("%w: syncing: invalid official progress fields: %w", rpc.ErrMalformedResponse, err)
	}
	return value, nil
}
