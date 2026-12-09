package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodCreateAccessList is the JSON-RPC method spelling this file owns: the
// access-list construction read. It has no ethclient-shaped facade method;
// callers reach it through the raw Call surface.
const MethodCreateAccessList = "eth_createAccessList"

// createAccessListSpec is the method's compiled contract: canonical
// access-list comparison over the strict resolver with a moving reference
// riding the block parameter. The error field keeps its decoded text
// spelling; no whole-key compatibility correction applies to this method.
func createAccessListSpec() MethodSpec {
	return MethodSpec{
		Method:           MethodCreateAccessList,
		Workload:         adjudication.WorkloadDynamic,
		Resolver:         ResolverStrict,
		ProcessCanonical: processAccessListCanonical,
		Normalize:        normalizeAccessList,
		KeySource:        adjudication.RuleKeyCanonicalBytes,
		CompareKind:      adjudication.RuleCompareMethodSpecific,
		Reference:        ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true, DefaultTag: "latest"},
		Pending:          PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func createAccessListDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Alignment: "v1.17.10",
	}
}

// normalizeAccessList uses the same checked official value as delivery.
func normalizeAccessList(value json.RawMessage) (string, error) {
	return checkedResult(processAccessList)(value)
}

func processAccessList(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	canonical, err := canonicalAccessList(view)
	return adjudication.ProcessedValue{Key: string(canonical), Canonical: canonical}, err
}

func canonicalAccessList(view jsonsafe.Value) (json.RawMessage, error) {
	document, err := canonicalAccessListDocument(view)
	if err != nil {
		return nil, err
	}
	raw, _ := document.Take()
	return raw, nil
}

func canonicalAccessListDocument(view jsonsafe.Value) (response.CanonicalDocument, error) {
	if err := response.ValidateResult(MethodCreateAccessList, view); err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: accessList: %w", rpc.ErrMalformedResponse, err)
	}
	fields, err := response.ReadAccessListResult(view, true)
	if err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: accessList: %w", rpc.ErrMalformedResponse, err)
	}
	if fields.AccessList.Kind() == 0 {
		return response.CanonicalDocument{}, fmt.Errorf("%w: accessList: missing accessList", rpc.ErrMalformedResponse)
	}
	canonical, err := response.CanonicalResultDocument(MethodCreateAccessList, view)
	if err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: accessList: %w", rpc.ErrMalformedResponse, err)
	}
	return canonical, nil
}

func processAccessListCanonical(_ context.Context, _ rpc.Request, view jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	canonical, err := canonicalAccessListDocument(view)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResultDocument(canonical, nil)
}
