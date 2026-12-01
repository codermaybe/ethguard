// Package receipt contains the Ethereum receipt object rules shared by RPC methods.
package receipt

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/internal/ethcodec"
	"github.com/codermaybe/ethguard/internal/ethprotocol"
	"github.com/codermaybe/ethguard/rpc"
)

// Pruner removes fields that are outside the method's comparison shape.
type Pruner func(method string, raw json.RawMessage) (string, error)

// PrepareTransaction validates and binds a receipt, returning the canonical
// bytes it checked for the caller to commit. The fixed order: a JSON
// null short-circuits to the canonical "null" before any request parsing;
// the requested hash is parsed next so a request error keeps its class and
// precedence over any payload verdict; DecodeWithCanonical then performs the
// complete wire validation (encoder, native protocol projection, nil and zero-hash
// checks) and returns the already-validated canonical bytes; finally the
// decoded receipt's transaction hash must match the request. Errors keep the
// admission classes and wrapping.
func PrepareTransaction(req rpc.Request, value json.RawMessage) (json.RawMessage, error) {
	if ethcodec.IsJSONNull(value) {
		return json.RawMessage("null"), nil
	}
	want, err := RequestedHash(req)
	if err != nil {
		return nil, err
	}
	canonical, r, err := DecodeWithCanonical(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
	}
	if r == nil || string(r.value.TransactionHash) != want.Hex() {
		return nil, fmt.Errorf("%w: receipt transaction hash does not match requested hash", rpc.ErrMalformedResponse)
	}
	return canonical, nil
}

// PrepareBlock checks each receipt against the requested block and returns
// the canonical array. A JSON null means the block is absent; [] is an empty
// block. This proves per-response integrity, not completeness of the receipts.
// The order is null, array shape, request, then each receipt's complete
// validation and binding before visiting the next receipt.
// This controlled method entry relies on the coordinator's prior
// RejectUnsafeJSON check for the whole list's byte and nesting bounds; it does
// not replace that safety stage with per-row checks.
func PrepareBlock(req rpc.Request, value json.RawMessage) (json.RawMessage, error) {
	if ethcodec.IsJSONNull(value) {
		return json.RawMessage("null"), nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(value, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("%w: block receipts must be an array", rpc.ErrMalformedResponse)
	}
	hash, height, err := RequestedBlockRef(req)
	if err != nil {
		return nil, err
	}
	for i, row := range rows {
		canonical, r, err := DecodeWithCanonical(row)
		if err != nil || r == nil {
			return nil, fmt.Errorf("%w: receipt %d: %v", rpc.ErrMalformedResponse, i, err)
		}
		if hash != nil && string(r.value.BlockHash) != hash.Hex() {
			return nil, fmt.Errorf("%w: receipt %d block hash does not match requested hash", rpc.ErrMalformedResponse, i)
		}
		if height != nil && string(r.value.BlockNumber) != "0x"+height.Text(16) {
			return nil, fmt.Errorf("%w: receipt %d block number does not match requested number", rpc.ErrMalformedResponse, i)
		}
		rows[i] = canonical
	}
	return ethcodec.MarshalNoEscape(rows)
}

func RequestedHash(req rpc.Request) (ethprotocol.Hash, error) {
	if len(req.Params) != 1 {
		return ethprotocol.Hash{}, fmt.Errorf("%w: expected one transaction hash", rpc.ErrInvalidRequest)
	}
	s, ok := req.Params[0].(string)
	if !ok || !ethprotocol.IsHexHash(s) {
		return ethprotocol.Hash{}, fmt.Errorf("%w: transaction hash must be a 32-byte hex string", rpc.ErrInvalidRequest)
	}
	return ethprotocol.HexToHash(s), nil
}

func RequestedBlockRef(req rpc.Request) (*ethprotocol.Hash, *big.Int, error) {
	if len(req.Params) != 1 {
		return nil, nil, fmt.Errorf("%w: expected one block reference", rpc.ErrInvalidRequest)
	}
	ref := req.Params[0]
	if obj, ok := ref.(map[string]any); ok {
		if raw, ok := obj["blockHash"]; ok {
			if s, ok := raw.(string); ok && ethprotocol.IsHexHash(s) {
				h := ethprotocol.HexToHash(s)
				return &h, nil, nil
			}
			if h, ok := raw.(ethprotocol.Hash); ok {
				return &h, nil, nil
			}
			return nil, nil, fmt.Errorf("%w: invalid block hash", rpc.ErrInvalidRequest)
		}
		if raw, ok := obj["blockNumber"]; ok {
			return ParseBlockHeight(raw)
		}
		return nil, nil, fmt.Errorf("%w: block reference object has no hash or number", rpc.ErrInvalidRequest)
	}
	s, ok := ref.(string)
	if !ok {
		return nil, nil, fmt.Errorf("%w: block reference must be a string or object", rpc.ErrInvalidRequest)
	}
	if ethprotocol.IsHexHash(s) {
		h := ethprotocol.HexToHash(s)
		return &h, nil, nil
	}
	if strings.EqualFold(s, "latest") || strings.EqualFold(s, "safe") || strings.EqualFold(s, "finalized") {
		return nil, nil, fmt.Errorf("%w: moving block reference was not pinned before admission", rpc.ErrInvalidRequest)
	}
	return ParseBlockHeight(s)
}

func ParseBlockHeight(value any) (*ethprotocol.Hash, *big.Int, error) {
	s, ok := value.(string)
	if !ok {
		return nil, nil, fmt.Errorf("%w: block number must be a hex quantity", rpc.ErrInvalidRequest)
	}
	canonical, err := ethcodec.NormalizeHexQuantity(json.RawMessage(fmt.Sprintf("%q", s)))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid block number: %v", rpc.ErrInvalidRequest, err)
	}
	n, ok := new(big.Int).SetString(canonical, 10)
	if !ok {
		return nil, nil, fmt.Errorf("%w: invalid block number", rpc.ErrInvalidRequest)
	}
	return nil, n, nil
}

// Normalize chooses the comparison key. Vendor fields disappear in the
// whitelist prune and are not rejected here. Any non-object payload and an
// object carrying at most one field are incomplete answers, not votes. A
// value with no canonical form errors. Required-field rejection belongs to
// receipt decoding and the Prepare functions.
func Normalize(value json.RawMessage, prune Pruner, method string) (string, error) {
	if ethcodec.IsJSONNull(value) {
		return "null", nil
	}
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(value, &shape); err != nil || shape == nil || len(shape) <= 1 {
		return "", fmt.Errorf("receipt: incomplete object")
	}
	return prune(method, value)
}

func NormalizeBlock(value json.RawMessage, prune Pruner, method string) (string, error) {
	if ethcodec.IsJSONNull(value) {
		return "null", nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(value, &rows); err != nil || rows == nil {
		return "", fmt.Errorf("block receipts: expected array")
	}
	for i, row := range rows {
		if ethcodec.IsJSONNull(row) {
			return "", fmt.Errorf("block receipts[%d]: null receipt", i)
		}
	}
	return prune(method, value)
}
