package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodGetLogs is the JSON-RPC method spelling this file owns: the filter
// read and its registered read plan.
const MethodGetLogs = "eth_getLogs"

// getLogsSpec is the method's execution contract: canonical log-list
// comparison over the strict resolver, a range reference over the filter's
// height fields, pending refused locally, and the list admission binding.
// No whole-key compatibility correction applies to this method.
func getLogsSpec() adjudication.ReadPlan {
	spec := adjudication.ReadPlan{
		Method:       MethodGetLogs,
		Workload:     adjudication.WorkloadHeavy,
		RequestFacts: logsRequestFacts, Engine: adjudication.NewCanonicalEngine(processLogs, adjudication.RuleCompareMethodSpecific), Normalize: normalizeLogs,

		Reference: ReferenceSpec{Kind: ReferenceShapeHeightFieldsAt, ParamPos: 0, Fields: []string{"fromBlock", "toBlock"}},
		Pending:   PendingSpec{Mode: PendingRefuse, Pos: 0},
		ValidateRequest: func(_ context.Context, view adjudication.RequestView) error {
			return validateLogRequest(view.Request())
		},
		Read: readLogsOnReference,
	}
	return spec
}

func getLogsDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "FilterLogs",
		Alignment: "v1.17.10",
	}
}

func processLogs(_ context.Context, req rpc.Request, value jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	canonical, err := logobject.PrepareResponseDocumentChecked(req, value)
	if err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
	}
	return adjudication.NewCanonicalResultDocument(canonical, nil)
}

// This file owns the log request and method plan. The generated response shape
// owns official members and their schema constraints; ethobject/log adds
// mined-log completeness and request binding before canonical encoding.

func validateLogRequest(req rpc.Request) error {
	if len(req.Params) != 1 {
		return fmt.Errorf("%w: eth_getLogs expects one filter", rpc.ErrInvalidRequest)
	}
	filter, ok := req.Params[0].(map[string]any)
	if !ok {
		return fmt.Errorf("%w: eth_getLogs filter must be an object", rpc.ErrInvalidRequest)
	}
	var from rpc.ReferenceRequest
	for _, key := range []string{"fromBlock", "toBlock"} {
		value, present := filter[key]
		if !present {
			continue
		}
		if rpc.IsPendingReference(value) {
			return fmt.Errorf("%w: eth_getLogs %s=pending has no stable corroboration semantics", rpc.ErrInvalidRequest, key)
		}
		bound, err := adjudication.MinedReference(value)
		if err != nil {
			return fmt.Errorf("eth_getLogs %s: %w", key, err)
		}
		if key == "fromBlock" {
			from = bound
		} else if from.Kind == rpc.ReferenceHeight && bound.Kind == rpc.ReferenceHeight && from.Height > bound.Height {
			return fmt.Errorf("%w: eth_getLogs fromBlock is greater than toBlock", rpc.ErrInvalidRequest)
		}
	}
	if hash, present := filter["blockHash"]; present {
		if rpc.IsPendingReference(hash) {
			return fmt.Errorf("%w: eth_getLogs blockHash=pending has no stable corroboration semantics", rpc.ErrInvalidRequest)
		}
		if _, hasFrom := filter["fromBlock"]; hasFrom {
			return fmt.Errorf("%w: eth_getLogs blockHash conflicts with fromBlock", rpc.ErrInvalidRequest)
		}
		if _, hasTo := filter["toBlock"]; hasTo {
			return fmt.Errorf("%w: eth_getLogs blockHash conflicts with toBlock", rpc.ErrInvalidRequest)
		}
		if _, ok := logobject.ValueHash(hash); !ok {
			return fmt.Errorf("%w: eth_getLogs blockHash must be a 32-byte hash", rpc.ErrInvalidRequest)
		}
	}
	return nil
}

// logBoundQuantity is shared by workload accounting and the same-source walk.
func logBoundQuantity(value any) (uint64, bool) {
	text, ok := value.(string)
	if !ok {
		return 0, false
	}
	bound, err := adjudication.MinedReference(text)
	return bound.Height, err == nil && bound.Kind == rpc.ReferenceHeight
}

// normalizeLogs compares the same complete official value that is delivered.
func normalizeLogs(value json.RawMessage) (string, error) {
	canonical, err := logobject.Encode(value)
	return string(canonical), err
}

// logsRequestFacts accounts for both the ancestry walk and the per-block log
// request. Moving bounds are checked after reference establishment resolves them.
func logsRequestFacts(req rpc.Request) (adjudication.WorkloadFacts, error) {
	var facts adjudication.WorkloadFacts
	if len(req.Params) == 0 {
		return facts, nil
	}
	filter, ok := req.Params[0].(map[string]any)
	if !ok {
		return facts, nil
	}
	from, fromOK := logBoundQuantity(filter["fromBlock"])
	to, toOK := logBoundQuantity(filter["toBlock"])
	if fromOK && toOK && to >= from {
		if to-from == math.MaxUint64 || to-from+1 > math.MaxUint64/2 {
			return facts, workloadShapeError()
		}
		facts.Dependencies = (to - from + 1) * 2
	}
	return facts, nil
}
