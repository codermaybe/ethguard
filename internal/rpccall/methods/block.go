package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	blockobject "github.com/codermaybe/ethguard/internal/ethobject/block"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// processBlockResponse produces the canonical value and dependency evidence in
// one admission. The method supplies hash-versus-number binding explicitly.
func processBlockResponse(ctx context.Context, req rpc.Request, value jsonsafe.Value, byHash bool, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	if value.Kind() == 'n' {
		return adjudication.NewCanonicalResultOwned(json.RawMessage("null"), nil)
	}
	fullTx := len(req.Params) > 1 && isTrueParam(req.Params[1])
	if !fullTx {
		canonical, err := blockobject.EncodeForRequestDocumentChecked(req, value, byHash)
		if err != nil {
			return adjudication.CanonicalResult{}, err
		}
		return adjudication.NewCanonicalResultDocument(canonical, nil)
	}
	full, err := blockobject.AdmitBlockChecked(ctx, req, value, byHash, call)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	canonical, evidence := full.TakeCanonical()
	return adjudication.NewCanonicalResultOwned(canonical, evidence)
}

// isTrueParam recognizes the fullTx flag in the spellings a generic Call
// can carry: the bool literal and its JSON encoding. A wrapper type carrying
// JSON true must enable the full-block admission exactly like the literal,
// or a whole-block response would skip its cryptographic checks by spelling.
func isTrueParam(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case json.RawMessage:
		return string(bytes.TrimSpace(typed)) == "true"
	default:
		return false
	}
}

// normalizeBlockIdentity extracts the number/hash identity for standalone
// Normalize consumers. It ignores other fields and rejects a missing number
// or hash; it cannot establish a reference. Runtime verifies complete headers
// before path selection. Header/body validation and request binding belong to
// their encoding and admission paths. Both production block specs compare
// and deliver the values produced by their CanonicalProcessor.
//
// The identity is "<decimal number>|<hash>". Exact official keys and generated
// scalar validation apply before constructing the identity.
func normalizeBlockIdentity(value json.RawMessage) (string, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return "", err
	}
	if view.Kind() == 'n' {
		return "null", nil
	}
	var number, hash json.RawMessage
	if err := view.Members(func(name string, child jsonsafe.Value) error {
		switch name {
		case "number":
			number = child.Raw()
		case "hash":
			hash = child.Raw()
		}
		return nil
	}); err != nil {
		return "", err
	}
	if number == nil || hash == nil {
		return "", fmt.Errorf("block head: missing number or hash")
	}
	height, err := ethapi.NewQuantity64(number)
	if err != nil {
		return "", fmt.Errorf("block head: %w", err)
	}
	declaredHash, err := ethapi.NewHash(hash)
	if err != nil {
		return "", fmt.Errorf("block head: %w", err)
	}
	n, err := strconv.ParseUint(string(height)[2:], 16, 64)
	if err != nil {
		return "", fmt.Errorf("block head: %w", err)
	}
	return strconv.FormatUint(n, 10) + "|" + string(declaredHash), nil
}

// blockRequestFacts covers the header and uncle lookups needed to bind a full
// block body. Header-only reads have no body dependencies.
func blockRequestFacts(req rpc.Request) (adjudication.WorkloadFacts, error) {
	facts := adjudication.WorkloadFacts{FullTransactions: len(req.Params) > 1 && isTrueParam(req.Params[1])}
	if facts.FullTransactions {
		facts.Dependencies = 2
	}
	return facts, nil
}
