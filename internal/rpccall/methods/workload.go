package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// CheckWorkloadInput shares one input budget between wire inputs and native
// auxiliary material. Method-specific facts never interpret auxiliary values.
func CheckWorkloadInput(method string, params []any, limits adjudication.RequestLimits, auxiliary ...any) (adjudication.WorkloadFacts, error) {
	spec, ok := SpecFor(method)
	if !ok {
		return adjudication.WorkloadFacts{}, fmt.Errorf("unknown workload method: %w", rpc.ErrInvalidRequest)
	}
	if uint64(len(params))+uint64(len(auxiliary)) > limits.MaxItems {
		return adjudication.WorkloadFacts{}, workloadShapeError()
	}
	combined := params
	if len(auxiliary) > 0 {
		combined = make([]any, 0, len(params)+len(auxiliary))
		combined = append(combined, params...)
		combined = append(combined, auxiliary...)
	}
	facts, err := adjudication.CheckRequestInput(combined, limits)
	if err != nil {
		return facts, err
	}
	if spec.RequestFacts != nil {
		extra, err := spec.RequestFacts(rpc.Request{Method: method, Params: params})
		if err != nil {
			return facts, err
		}
		if extra.Items > math.MaxUint64-facts.Items {
			return facts, workloadShapeError()
		}
		facts.Items += extra.Items
		facts.Dependencies = extra.Dependencies
		facts.FullTransactions = extra.FullTransactions
		facts.Opaque = facts.Opaque || extra.Opaque
	}
	if facts.Items > limits.MaxItems || facts.Dependencies > limits.MaxDependencies {
		return facts, workloadShapeError()
	}
	return facts, nil
}
func workloadShapeError() error {
	return fmt.Errorf("method request shape exceeds reserved limits: %w", rpc.ErrMemoryBudget)
}

// boundedValidation adapts validation-only hooks, without copying or invoking
// their logic twice. Snapshotting hooks provide their own bounded capability.
func boundedValidation(prepare func(context.Context, rpc.Request) (rpc.Request, error)) func(context.Context, rpc.Request, adjudication.RequestLimits, *adjudication.ProcessingScope) (rpc.Request, error) {
	return func(ctx context.Context, req rpc.Request, limits adjudication.RequestLimits, _ *adjudication.ProcessingScope) (rpc.Request, error) {
		if _, err := adjudication.CheckRequestInput(req.Params, limits); err != nil {
			return rpc.Request{}, err
		}
		return prepare(ctx, req)
	}
}

// requestQuantity reads bounded JSON-shaped or native unsigned quantities.
// Callers explicitly choose whether moving block tags are permitted.
func requestQuantity(value any, allowTag bool) (uint64, error) {
	switch v := value.(type) {
	case string:
		if allowTag && (strings.EqualFold(v, "latest") || strings.EqualFold(v, "safe") || strings.EqualFold(v, "finalized") || strings.EqualFold(v, "pending")) {
			return 1, nil
		}
		if len(v) < 3 || !strings.HasPrefix(v, "0x") {
			return 0, fmt.Errorf("invalid quantity")
		}
		n, ok := new(big.Int).SetString(v[2:], 16)
		if !ok || n.Sign() < 0 || !n.IsUint64() {
			return 0, fmt.Errorf("invalid quantity")
		}
		return n.Uint64(), nil
	case uint64:
		return v, nil
	case uint:
		return uint64(v), nil
	case uint32:
		return uint64(v), nil
	case uint16:
		return uint64(v), nil
	case uint8:
		return uint64(v), nil
	case int:
		if v < 0 {
			return 0, fmt.Errorf("negative quantity")
		}
		return uint64(v), nil
	case int64:
		if v < 0 {
			return 0, fmt.Errorf("negative quantity")
		}
		return uint64(v), nil
	case *big.Int:
		if v == nil || v.Sign() < 0 || !v.IsUint64() {
			return 0, fmt.Errorf("invalid quantity")
		}
		return v.Uint64(), nil
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid quantity")
		}
		return n, nil
	default:
		return 0, fmt.Errorf("unsupported quantity type %T", value)
	}
}
