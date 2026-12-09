package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"

	"github.com/codermaybe/ethguard/internal/ethobject/feehistory"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodFeeHistory is the JSON-RPC method spelling this file owns: the fee
// history range read.
const MethodFeeHistory = "eth_feeHistory"

// feeHistorySpec is the method's compiled contract: canonical fee-history
// comparison over the strict resolver, a moving reference riding the newest
// block, pending observed, and the request/response validators. No whole-key
// compatibility correction applies to this method.
func feeHistorySpec() MethodSpec {
	spec := MethodSpec{
		Method:           MethodFeeHistory,
		Workload:         adjudication.WorkloadHeavy,
		RequestFacts:     feeHistoryRequestFacts,
		Resolver:         ResolverStrict,
		Normalize:        normalizeFeeHistory,
		ProcessCanonical: processFeeHistory,
		KeySource:        adjudication.RuleKeyCanonicalBytes,
		CompareKind:      adjudication.RuleCompareMethodSpecific,
		Reference:        ReferenceSpec{Kind: ReferenceShapeHeightAt, Positions: []int{1}},
		Pending:          PendingSpec{Mode: PendingObserve, Pos: 1},
		Prepare: func(_ context.Context, req rpc.Request) (rpc.Request, error) {
			return req, validateFeeHistoryRequest(req)
		},
		Bind: bindFeeHistory,
	}
	spec.PrepareBounded = boundedValidation(spec.Prepare)
	return spec
}

func feeHistoryDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Alignment: "v1.17.10",
	}
}

func processFeeHistory(_ context.Context, req rpc.Request, value jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	if err := validateFeeHistoryRequest(req); err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %v", rpc.ErrInvalidRequest, err)
	}
	percentiles, _ := requestPercentiles(req.Params[2])
	canonical, err := feehistory.PrepareResponseDocumentChecked(req, value, len(percentiles))
	if err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
	}
	return adjudication.NewCanonicalResultDocument(canonical, nil)
}

func validateFeeHistoryRequest(req rpc.Request) error {
	if len(req.Params) != 3 {
		return fmt.Errorf("%w: eth_feeHistory expects blockCount, newestBlock, rewardPercentiles", rpc.ErrInvalidRequest)
	}
	if count, err := requestQuantity(req.Params[0], false); err != nil || count == 0 {
		return fmt.Errorf("%w: eth_feeHistory blockCount must be positive", rpc.ErrInvalidRequest)
	}
	if _, err := requestQuantity(req.Params[1], true); err != nil {
		return fmt.Errorf("%w: eth_feeHistory newestBlock is invalid", rpc.ErrInvalidRequest)
	}
	percentiles, err := requestPercentiles(req.Params[2])
	if err != nil {
		return fmt.Errorf("%w: eth_feeHistory rewardPercentiles must be an array", rpc.ErrInvalidRequest)
	}
	last := -1.0
	for _, percentile := range percentiles {
		if math.IsNaN(percentile) || math.IsInf(percentile, 0) || percentile < 0 || percentile > 100 || percentile < last {
			return fmt.Errorf("%w: eth_feeHistory reward percentiles must be sorted in [0,100]", rpc.ErrInvalidRequest)
		}
		last = percentile
	}
	return nil
}

func requestPercentiles(value any) ([]float64, error) {
	if value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case []float64:
		return v, nil
	case []any:
		out := make([]float64, len(v))
		for i, item := range v {
			switch n := item.(type) {
			case float64:
				out[i] = n
			case float32:
				out[i] = float64(n)
			case json.Number:
				parsed, err := strconv.ParseFloat(string(n), 64)
				if err != nil {
					return nil, err
				}
				out[i] = parsed
			default:
				return nil, fmt.Errorf("unsupported percentile type %T", item)
			}
		}
		return out, nil
	default:
		// Permit named []float64 aliases without permitting arbitrary slices.
		rv := reflect.ValueOf(value)
		if rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Float64 {
			out := make([]float64, rv.Len())
			for i := range out {
				out[i] = rv.Index(i).Float()
			}
			return out, nil
		}
		return nil, fmt.Errorf("unsupported percentile type %T", value)
	}
}

func normalizeFeeHistory(value json.RawMessage) (string, error) {
	return feehistory.Normalize(value)
}

// feeHistoryRequestFacts bounds the response matrix and the same-source
// reference walk implied by the requested block count.
func feeHistoryRequestFacts(req rpc.Request) (adjudication.WorkloadFacts, error) {
	var facts adjudication.WorkloadFacts
	if len(req.Params) == 0 {
		return facts, nil
	}
	count, err := requestQuantity(req.Params[0], false)
	if err != nil {
		return facts, err
	}
	columns := uint64(2)
	if len(req.Params) > 2 {
		value := reflect.ValueOf(req.Params[2])
		if value.IsValid() && (value.Kind() == reflect.Array || value.Kind() == reflect.Slice) {
			columns += uint64(value.Len())
		}
	}
	if count > math.MaxUint64/columns {
		return facts, workloadShapeError()
	}
	facts.Items, facts.Dependencies = count*columns, count
	return facts, nil
}
