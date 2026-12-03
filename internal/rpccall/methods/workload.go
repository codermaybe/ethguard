package methods

import (
	"context"
	"fmt"
	"math"
	"reflect"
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

func requestFactsFor(method string) func(rpc.Request) (adjudication.WorkloadFacts, error) {
	return func(req rpc.Request) (adjudication.WorkloadFacts, error) {
		var facts adjudication.WorkloadFacts
		switch method {
		case MethodGetBlockByHash, MethodGetBlockByNumber:
			facts.FullTransactions = len(req.Params) > 1 && isTrueParam(req.Params[1])
			if facts.FullTransactions {
				facts.Dependencies = 2
			}
		case MethodGetTransactionByHash, MethodGetTransactionReceipt:
			facts.Dependencies = 1
		case MethodFeeHistory:
			if len(req.Params) > 0 {
				count, err := requestQuantity(req.Params[0], false)
				if err != nil {
					return facts, err
				}
				columns := uint64(2)
				if len(req.Params) > 2 {
					v := reflect.ValueOf(req.Params[2])
					if v.IsValid() && (v.Kind() == reflect.Array || v.Kind() == reflect.Slice) {
						columns += uint64(v.Len())
					}
				}
				if columns > 0 && count > math.MaxUint64/columns {
					return facts, workloadShapeError()
				}
				facts.Items = count * columns
				facts.Dependencies = count
			}
		case MethodGetLogs:
			if len(req.Params) > 0 {
				from, fromOK := workloadNamedQuantity(reflect.ValueOf(req.Params[0]), "fromblock")
				to, toOK := workloadNamedQuantity(reflect.ValueOf(req.Params[0]), "toblock")
				if fromOK && toOK && to >= from {
					if to-from == math.MaxUint64 || to-from+1 > math.MaxUint64/2 {
						return facts, workloadShapeError()
					}
					facts.Dependencies = (to - from + 1) * 2
				}
			}
		}
		return facts, nil
	}
}

// Workload facts consume already bounded native structs or wire maps. Moving
// tags intentionally yield unknown span; the profile reserves its maximum and
// the frozen numeric range is checked again before business collection.
func workloadNamedQuantity(v reflect.Value, name string) (uint64, bool) {
	return workloadNamedQuantityDepth(v, name, 0)
}
func workloadNamedQuantityDepth(v reflect.Value, name string, depth int) (uint64, bool) {
	if depth > 32 {
		return 0, false
	}
	if !v.IsValid() {
		return 0, false
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return 0, false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return 0, false
		}
		key := reflect.ValueOf(map[string]string{"fromblock": "fromBlock", "toblock": "toBlock"}[name]).Convert(v.Type().Key())
		value := v.MapIndex(key)
		if value.IsValid() {
			return workloadQuantityValueDepth(value, depth+1)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if field.PkgPath != "" {
				continue
			}
			if strings.ToLower(field.Name) == name {
				return workloadQuantityValueDepth(v.Field(i), depth+1)
			}
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath == "" {
				if n, ok := workloadNamedQuantityDepth(v.Field(i), name, depth+1); ok {
					return n, true
				}
			}
		}
	}
	return 0, false
}
func workloadQuantityValue(v reflect.Value) (uint64, bool) { return workloadQuantityValueDepth(v, 0) }
func workloadQuantityValueDepth(v reflect.Value, depth int) (uint64, bool) {
	if depth > 32 {
		return 0, false
	}
	if !v.IsValid() {
		return 0, false
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return 0, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct && v.CanInterface() {
		if n, err := requestQuantity(v.Interface(), false); err == nil {
			return n, true
		}
	}
	if v.Kind() == reflect.String {
		n, err := requestQuantity(v.String(), false)
		return n, err == nil
	}
	if v.Kind() == reflect.Struct {
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath == "" {
				if n, ok := workloadQuantityValueDepth(v.Field(i), depth+1); ok {
					return n, true
				}
			}
		}
	}
	return 0, false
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
