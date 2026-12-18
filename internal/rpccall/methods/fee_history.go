package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/codermaybe/ethguard/internal/ethobject/feehistory"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodFeeHistory is the JSON-RPC method spelling this file owns: the fee
// history range read.
const MethodFeeHistory = "eth_feeHistory"

// feeHistorySpec is the method's execution contract: canonical fee-history
// comparison over the strict resolver, a moving reference riding the newest
// block, pending observed, and the request/response validators. No whole-key
// compatibility correction applies to this method.
func feeHistorySpec() adjudication.ReadPlan {
	spec := adjudication.ReadPlan{
		Method:       MethodFeeHistory,
		Workload:     adjudication.WorkloadHeavy,
		RequestFacts: feeHistoryRequestFacts, Engine: adjudication.NewCanonicalEngine(processFeeHistory, adjudication.RuleCompareMethodSpecific), Normalize: normalizeFeeHistory,

		Reference: ReferenceSpec{Kind: ReferenceShapeHeightAt, Positions: []int{1}},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 1},
		ValidateRequest: func(_ context.Context, view adjudication.RequestView) error {
			_, err := validateFeeHistoryRequest(view.Request())
			return err
		},
		Bind: bindFeeHistory,
	}
	return spec
}

func feeHistoryDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Alignment: "v1.17.10",
	}
}

func processFeeHistory(_ context.Context, req rpc.Request, value jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	rewardColumns, err := validateFeeHistoryRequest(req)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	canonical, err := feehistory.PrepareResponseDocumentChecked(req, value, rewardColumns)
	if err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
	}
	return adjudication.NewCanonicalResultDocument(canonical, nil)
}

// validateFeeHistoryRequest checks the complete frozen request and returns the
// reward width in the same pass. Independent processors need the full check too.
func validateFeeHistoryRequest(req rpc.Request) (int, error) {
	if len(req.Params) != 3 {
		return 0, fmt.Errorf("%w: eth_feeHistory expects blockCount, newestBlock, rewardPercentiles", rpc.ErrInvalidRequest)
	}
	if count, err := requestQuantity(req.Params[0], false); err != nil || count == 0 {
		return 0, fmt.Errorf("%w: eth_feeHistory blockCount must be positive", rpc.ErrInvalidRequest)
	}
	if _, err := requestQuantity(req.Params[1], true); err != nil {
		return 0, fmt.Errorf("%w: eth_feeHistory newestBlock is invalid", rpc.ErrInvalidRequest)
	}
	return requestPercentiles(req.Params[2])
}

// requestPercentiles validates frozen JSON numbers without allocating a second
// representation of the percentile array.
func requestPercentiles(value any) (int, error) {
	if value == nil {
		return 0, nil
	}
	values, ok := value.([]any)
	if !ok {
		return 0, fmt.Errorf("%w: eth_feeHistory rewardPercentiles must be an array", rpc.ErrInvalidRequest)
	}
	last := -1.0
	for _, item := range values {
		number, ok := item.(json.Number)
		if !ok {
			return 0, fmt.Errorf("%w: eth_feeHistory rewardPercentiles must be an array of numbers", rpc.ErrInvalidRequest)
		}
		percentile, err := strconv.ParseFloat(string(number), 64)
		if err != nil || math.IsNaN(percentile) || math.IsInf(percentile, 0) || percentile < 0 || percentile > 100 || percentile < last {
			return 0, fmt.Errorf("%w: eth_feeHistory reward percentiles must be sorted in [0,100]", rpc.ErrInvalidRequest)
		}
		last = percentile
	}
	return len(values), nil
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
		return facts, fmt.Errorf("%w: eth_feeHistory blockCount must be positive", rpc.ErrInvalidRequest)
	}
	columns := uint64(2)
	if len(req.Params) > 2 {
		if values, ok := req.Params[2].([]any); ok {
			columns += uint64(len(values))
		}
	}
	if count > math.MaxUint64/columns {
		return facts, workloadShapeError()
	}
	facts.Items, facts.Dependencies = count*columns, count
	return facts, nil
}
