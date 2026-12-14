package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

const MethodSimulateV1 = "eth_simulateV1"

func simulateV1Spec() MethodSpec {
	return MethodSpec{
		Method:   MethodSimulateV1,
		Workload: adjudication.WorkloadHeavy, Engine: adjudication.NewCanonicalEngine(processSimulateV1Canonical, adjudication.RuleCompareObject), Normalize: normalizeSimulateV1,

		Reference:    ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true, DefaultTag: "latest"},
		Pending:      PendingSpec{Mode: PendingObserve, Pos: 1},
		PrepareParam: &adjudication.RequestParamPreparation{Position: 0, Prepare: prepareSimulatePayload},
	}
}

func simulateV1Descriptor() MethodDescriptor {
	return MethodDescriptor{Adapter: "SimulateV1", Alignment: "v1.17.10", Notes: "Native execution with generated request/result models and official block-reference forms"}
}

func prepareSimulatePayload(_ context.Context, view adjudication.RequestView) (json.RawMessage, error) {
	invalid := func(err error) (json.RawMessage, error) {
		return nil, fmt.Errorf("%w: %s: %v", rpc.ErrInvalidRequest, MethodSimulateV1, err)
	}
	params := view.Request().Params
	if len(params) != 2 {
		return invalid(fmt.Errorf("expected payload and base reference"))
	}
	payload, err := ethapi.NewSimulateV1Request(view.ParamJSON(0))
	if err != nil {
		return invalid(err)
	}
	if _, err := ethapi.NewSimulateBlockReference(view.ParamJSON(1)); err != nil {
		return invalid(err)
	}
	// The previous typed request path normalized these known scalar fields.
	// Reuse its canonical value only when a validated payload needs a change.
	if !simulatePayloadNeedsNormalization(params[0].(map[string]any)) {
		return nil, nil
	}
	raw, err := codec.MarshalNoEscape(payload)
	if err != nil {
		return invalid(err)
	}
	return raw, nil
}

func simulatePayloadNeedsNormalization(payload map[string]any) bool {
	addressNeedsNormalization := func(object map[string]any, field string) bool {
		address, _ := object[field].(string)
		return strings.ContainsAny(address, "ABCDEF")
	}
	for _, item := range payload["blockStateCalls"].([]any) {
		block := item.(map[string]any)
		overrides, _ := block["blockOverrides"].(map[string]any)
		if addressNeedsNormalization(overrides, "feeRecipient") {
			return true
		}
		withdrawals, _ := overrides["withdrawals"].([]any)
		for _, row := range withdrawals {
			if addressNeedsNormalization(row.(map[string]any), "address") {
				return true
			}
		}
		state, _ := block["stateOverrides"].(map[string]any)
		for _, account := range state {
			if addressNeedsNormalization(account.(map[string]any), "movePrecompileToAddress") {
				return true
			}
		}
		calls, _ := block["calls"].([]any)
		for _, row := range calls {
			call := row.(map[string]any)
			kind, _ := call["type"].(string)
			if addressNeedsNormalization(call, "from") || addressNeedsNormalization(call, "to") || len(kind) == 4 && kind[2] == '0' {
				return true
			}
			accessList, _ := call["accessList"].([]any)
			for _, entry := range accessList {
				if addressNeedsNormalization(entry.(map[string]any), "address") {
					return true
				}
			}
		}
	}
	return false
}

func encodeSimulateV1(raw json.RawMessage) (json.RawMessage, error) {
	return checkedEncoding(processSimulateV1)(raw)
}

func normalizeSimulateV1(raw json.RawMessage) (string, error) {
	return checkedResult(processSimulateV1)(raw)
}

func processSimulateV1(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	canonical, err := canonicalSimulateV1(view)
	return adjudication.ProcessedValue{Key: string(canonical), Canonical: canonical}, err
}

func canonicalSimulateV1(view jsonsafe.Value) (json.RawMessage, error) {
	document, err := canonicalSimulateV1Document(view)
	if err != nil {
		return nil, err
	}
	raw, _ := document.Take()
	return raw, nil
}

func canonicalSimulateV1Document(view jsonsafe.Value) (response.CanonicalDocument, error) {
	canonical, err := response.CanonicalResultDocument(MethodSimulateV1, view)
	if err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: simulate result JSON: %w", rpc.ErrMalformedResponse, err)
	}
	return canonical, nil
}

func processSimulateV1Canonical(_ context.Context, _ rpc.Request, view jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	canonical, err := canonicalSimulateV1Document(view)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResultDocument(canonical, nil)
}
