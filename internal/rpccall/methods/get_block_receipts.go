package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"

	receiptobject "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/ethobject/wiremask"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodGetBlockReceipts is the JSON-RPC method spelling this file owns: the
// whole-block receipt list read.
const MethodGetBlockReceipts = "eth_getBlockReceipts"

// BlockReceiptsArgument freezes the typed reference and preserves its wire
// form. The read plan and receipt admission own response binding.
func BlockReceiptsArgument(input ethapi.BlockReference) (any, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("ethguard: block reference: %w", rpc.ErrInvalidRequest)
	}
	ref, err := ethapi.NewBlockReference(raw)
	if err != nil {
		return nil, fmt.Errorf("ethguard: block reference: %w", rpc.ErrInvalidRequest)
	}
	switch {
	case ref.BlockHash != nil:
		return string(*ref.BlockHash), nil
	case ref.BlockNumber != nil:
		value := string(*ref.BlockNumber)
		// A 32-byte word can parse through the generated quantity branch.
		if strings.HasPrefix(value, "0x") && codec.IsLowerFixedHex(strings.ToLower(value), 64) {
			return strings.ToLower(value), nil
		}
		return blockReceiptsHeight(value)
	case ref.BlockTag != nil:
		switch tag := string(*ref.BlockTag); tag {
		case "earliest":
			return "0x0", nil
		case "latest", "safe", "finalized":
			return tag, nil
		case "pending":
			return nil, fmt.Errorf("ethguard: pending block reference is not supported: %w", rpc.ErrInvalidRequest)
		default:
			return nil, fmt.Errorf("ethguard: block tag %q is not a reference this method binds: %w", tag, rpc.ErrInvalidRequest)
		}
	case ref.Eip1898BlockNumberObject != nil:
		value, err := blockReceiptsHeight(string(ref.Eip1898BlockNumberObject.BlockNumber))
		if err != nil {
			return nil, err
		}
		return map[string]any{"blockNumber": value}, nil
	case ref.Eip1898BlockHashObject != nil:
		object := ref.Eip1898BlockHashObject
		arg := map[string]any{"blockHash": string(object.BlockHash)}
		if object.RequireCanonical != nil {
			arg["requireCanonical"] = *object.RequireCanonical
		}
		return arg, nil
	default:
		return nil, fmt.Errorf("ethguard: empty block reference: %w", rpc.ErrInvalidRequest)
	}
}

func blockReceiptsHeight(value string) (string, error) {
	if _, err := rpc.ParseHexQuantity(value); err != nil {
		return "", fmt.Errorf("ethguard: block number %s: %w", value, rpc.ErrInvalidRequest)
	}
	return value, nil
}

// getBlockReceiptsSpec is the method's compiled contract: canonical
// receipt-list comparison over the strict resolver, an explicit block
// reference, pending refused locally, and the list admission binding. No
// whole-key compatibility correction applies to this method.
func getBlockReceiptsSpec() MethodSpec {
	spec := MethodSpec{
		Method:       MethodGetBlockReceipts,
		Workload:     adjudication.WorkloadHeavy,
		RequestFacts: requestFactsFor(MethodGetBlockReceipts),
		Resolver:     ResolverStrict,
		Normalize:    normalizeBlockReceiptList,
		KeySource:    adjudication.RuleKeyCanonicalBytes,
		CompareKind:  adjudication.RuleCompareMethodSpecific,
		Reference:    ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{0}, EIP1898: true},
		Pending:      PendingSpec{Mode: PendingRefuse, Pos: 0},
		Prepare: func(ctx context.Context, req rpc.Request) (rpc.Request, error) {
			return req, validateBlockReceiptsRequest(ctx, req)
		},
		ProcessCanonical:       processBlockReceipts,
		Bind:                   bindReferenceReceipts,
		ObservationProjectorID: ProjectorBlockReceipts,
	}
	spec.PrepareBounded = boundedValidation(spec.Prepare)
	return spec
}

func getBlockReceiptsDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BlockReceipts",
		Alignment: "v1.17.10",
	}
}

// processBlockReceipts reuses the canonical row bytes checked during admission.
// Safety admission has already checked the complete raw list. The original raw
// Admit/Encode route remains available to invocations without this processor.
func processBlockReceipts(_ context.Context, req rpc.Request, value json.RawMessage, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	canonical, err := receiptobject.PrepareBlock(req, value)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResult(canonical, nil)
}

// normalizeBlockReceiptList is the single canonical pass: the pruner's
// output is already the sorted, compact, hex-canonical comparison key, and
// the committed value's encoder owns any further shaping. A second
// marshal here would be an independent owner that can only drift.
func normalizeBlockReceiptList(value json.RawMessage) (string, error) {
	return receiptobject.NormalizeBlock(value, wiremask.PruneMethod, MethodGetBlockReceipts)
}

// validateBlockReceiptsRequest owns the local rejections the
// eth_getBlockReceipts matrix row promises before any establishment or
// provider contact: requireCanonical combined with a moving tag is refused
// outright — never silently dropped, never resolved after fan-out — while
// explicit heights, hashes, pins, and canonical-free moving tags pass
// through to the reference machinery.
func validateBlockReceiptsRequest(_ context.Context, req rpc.Request) error {
	// Installing a validate hook suppresses the auto-installed pending
	// rejection (CompilePlan only adds it for methods without one), so this
	// hook owns the pending column's local semantics too: the same standard
	// spelling check PendingRejectAt would have run.
	if err := adjudication.PendingRejectAt(0, MethodGetBlockReceipts)(req); err != nil {
		return err
	}
	if len(req.Params) != 1 {
		return fmt.Errorf("%w: eth_getBlockReceipts expects one block reference", rpc.ErrInvalidRequest)
	}
	obj, ok := req.Params[0].(map[string]any)
	if !ok {
		return nil
	}
	if canon, hasCanon := obj["requireCanonical"].(bool); hasCanon && canon {
		if number, hasNumber := obj["blockNumber"]; hasNumber {
			if tag, isStr := number.(string); isStr {
				switch strings.ToLower(tag) {
				case "latest", "safe", "finalized":
					return fmt.Errorf("%w: eth_getBlockReceipts requireCanonical cannot be combined with the moving tag %q", rpc.ErrInvalidRequest, tag)
				}
			}
		}
	}
	return nil
}
