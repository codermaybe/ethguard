package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodGetLogs is the JSON-RPC method spelling this file owns: the filter
// read, and the read plan the logs subscription Pull reuses.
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
	var (
		fromBlock any
		toBlock   any
		hasFrom   bool
		hasTo     bool
	)
	for _, key := range []string{"fromBlock", "toBlock"} {
		value, present := filter[key]
		if !present {
			continue
		}
		if key == "fromBlock" {
			fromBlock, hasFrom = value, true
		} else {
			toBlock, hasTo = value, true
		}
		if pendingTag(value) {
			return fmt.Errorf("%w: eth_getLogs %s=pending has no stable corroboration semantics", rpc.ErrInvalidRequest, key)
		}
		if err := validateLogBound(key, value); err != nil {
			return err
		}
	}
	// Numeric ranges have an unambiguous ordering and an inverted range is a
	// request error. Moving tags (latest/safe/finalized) deliberately stay
	// incomparable here; the reference preparation phase owns their pinning.
	if hasFrom && hasTo {
		from, fromNumeric := logBoundQuantity(fromBlock)
		to, toNumeric := logBoundQuantity(toBlock)
		if fromNumeric && toNumeric && from > to {
			return fmt.Errorf("%w: eth_getLogs fromBlock is greater than toBlock", rpc.ErrInvalidRequest)
		}
	}
	if value, present := filter["blockHash"]; present && pendingTag(value) {
		return fmt.Errorf("%w: eth_getLogs blockHash=pending has no stable corroboration semantics", rpc.ErrInvalidRequest)
	}
	if _, hasHash := filter["blockHash"]; hasHash {
		if _, hasFrom := filter["fromBlock"]; hasFrom {
			return fmt.Errorf("%w: eth_getLogs blockHash conflicts with fromBlock", rpc.ErrInvalidRequest)
		}
		if _, hasTo := filter["toBlock"]; hasTo {
			return fmt.Errorf("%w: eth_getLogs blockHash conflicts with toBlock", rpc.ErrInvalidRequest)
		}
	}
	return nil
}

// logBoundQuantity extracts a numeric block bound without changing the
// accepted moving-tag grammar. It is intentionally best-effort: tags are
// incomparable and continue through the anchor rewrite, while malformed
// values are reported by validateLogBound.
func logBoundQuantity(value any) (uint64, bool) {
	switch typed := value.(type) {
	case string:
		if len(typed) < 2 || (typed[:2] != "0x" && typed[:2] != "0X") {
			return 0, false
		}
		quantity, err := rpc.ParseHexQuantity(typed)
		return quantity, err == nil
	default:
		return 0, false
	}
}

// pendingTag reports spellings that mean the pending tag. It delegates to
// the rpc package's single pending-grammar authority so request validation
// and the plan layers can never drift apart on what counts as pending.
func pendingTag(value any) bool {
	return rpc.IsPendingReference(value)
}

// validateLogBound rejects empty and wrong-typed range fields locally.
// Recognized non-pending tags and quantities pass through for anchoring.
func validateLogBound(key string, value any) error {
	switch typed := value.(type) {
	case nil:
		return fmt.Errorf("%w: eth_getLogs %s is empty", rpc.ErrInvalidRequest, key)
	case string:
		if strings.TrimSpace(typed) == "" {
			return fmt.Errorf("%w: eth_getLogs %s is empty", rpc.ErrInvalidRequest, key)
		}
		return nil
	default:
		return fmt.Errorf("%w: eth_getLogs %s has an unsupported type", rpc.ErrInvalidRequest, key)
	}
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
