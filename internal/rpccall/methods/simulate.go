package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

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
		Workload: adjudication.WorkloadHeavy, Resolver: ResolverStrict,
		Normalize:        normalizeSimulateV1,
		ProcessCanonical: processSimulateV1Canonical,
		KeySource:        adjudication.RuleKeyCanonicalBytes, CompareKind: adjudication.RuleCompareObject,
		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true, DefaultTag: "latest"},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 1},
		Prepare:   prepareSimulateV1Request, PrepareBounded: boundedValidation(prepareSimulateV1Request),
	}
}

func simulateV1Descriptor() MethodDescriptor {
	return MethodDescriptor{Adapter: "SimulateV1", Alignment: "v1.17.10", Notes: "Native execution with generated request/result models and official block-reference forms"}
}

// The shared pipeline supplies owned JSON semantics. This hook validates the
// official forms without maintaining a second caller-freezing convention.
func prepareSimulateV1Request(_ context.Context, req rpc.Request) (rpc.Request, error) {
	invalid := func(err error) (rpc.Request, error) {
		return rpc.Request{}, fmt.Errorf("%w: %s: %v", rpc.ErrInvalidRequest, MethodSimulateV1, err)
	}
	if len(req.Params) != 2 {
		return invalid(fmt.Errorf("expected payload and base reference"))
	}
	payloadJSON, err := codec.MarshalNoEscape(req.Params[0])
	if err != nil {
		return invalid(err)
	}
	payload, err := ethapi.NewSimulateV1Request(payloadJSON)
	if err != nil {
		return invalid(err)
	}
	payloadJSON, err = codec.MarshalNoEscape(payload)
	if err != nil {
		return invalid(err)
	}
	baseJSON, err := codec.MarshalNoEscape(req.Params[1])
	if err != nil {
		return invalid(err)
	}
	base, err := ethapi.NewSimulateBlockReference(baseJSON)
	if err != nil {
		return invalid(err)
	}
	baseJSON, err = codec.MarshalNoEscape(base)
	if err != nil {
		return invalid(err)
	}
	var reference any
	decoder := json.NewDecoder(bytes.NewReader(baseJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&reference); err != nil {
		return invalid(err)
	}
	return rpc.Request{Method: req.Method, Params: []any{payloadJSON, reference}}, nil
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
