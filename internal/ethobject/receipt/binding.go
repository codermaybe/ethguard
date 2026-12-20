// Package receipt contains the Ethereum receipt object rules shared by RPC methods.
package receipt

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// PrepareTransaction validates and binds a receipt, returning the canonical
// bytes it checked for the caller to commit. The fixed order: a JSON
// null short-circuits after complete JSON safety and before request parsing;
// the requested hash is parsed next so a request error keeps its class and
// precedence over any payload verdict; complete schema and receipt semantics
// precede mined identity and request binding. Canonical bytes are written only
// after those checks, without constructing a typed or protocol receipt tree.
func PrepareTransaction(req rpc.Request, value json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("%w: receipt JSON: %w", rpc.ErrMalformedResponse, err)
	}
	return PrepareTransactionChecked(req, view)
}

// PrepareTransactionChecked binds the same safety-checked response view used
// by canonical processing, without a second raw-response gate.
func PrepareTransactionChecked(req rpc.Request, view jsonsafe.Value) (json.RawMessage, error) {
	document, err := PrepareTransactionDocumentChecked(req, view)
	if err != nil {
		return nil, err
	}
	raw, _ := document.Take()
	return raw, nil
}

// PrepareTransactionDocumentChecked preserves the checked admission rules
// and keeps generated output sealed until its single ownership transfer.
func PrepareTransactionDocumentChecked(req rpc.Request, view jsonsafe.Value) (response.CanonicalDocument, error) {
	if view.Kind() == 'n' {
		return response.CanonicalResultDocument("eth_getTransactionReceipt", view)
	}
	want, err := RequestedHash(req)
	if err != nil {
		return response.CanonicalDocument{}, err
	}
	fields, err := validateView(view)
	if err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	if err := checkMinedIdentity(fields); err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	if checkedString(fields.TransactionHash) != want.Hex() {
		return response.CanonicalDocument{}, fmt.Errorf("%w: receipt transaction hash does not match requested hash", rpc.ErrMalformedResponse)
	}
	canonical, err := response.CanonicalResultDocument("eth_getTransactionReceipt", view)
	if err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: receipt: %w", rpc.ErrMalformedResponse, err)
	}
	return canonical, nil
}

// PrepareBlock checks each receipt against the requested block and returns
// the canonical array. A JSON null means the block is absent; [] is an empty
// block. This proves per-response integrity, not completeness of the receipts.
// The order is whole-response JSON safety, null and array shape, request,
// then each receipt's complete validation and binding before the next row.
// Direct callers get the same structural safety gate as coordinated reads;
// borrowed traversal must never hide an unsafe later row behind an earlier
// binding failure.
func PrepareBlock(req rpc.Request, value json.RawMessage) (json.RawMessage, error) {
	rows, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("%w: block receipts JSON: %w", rpc.ErrMalformedResponse, err)
	}
	return PrepareBlockChecked(req, rows)
}

// PrepareBlockChecked shares the enclosing response's complete safety check
// with all receipt elements and request binding.
func PrepareBlockChecked(req rpc.Request, rows jsonsafe.Value) (json.RawMessage, error) {
	document, err := PrepareBlockDocumentChecked(req, rows)
	if err != nil {
		return nil, err
	}
	raw, _ := document.Take()
	return raw, nil
}

// PrepareBlockDocumentChecked preserves the checked admission rules
// and keeps generated output sealed until its single ownership transfer.
func PrepareBlockDocumentChecked(req rpc.Request, rows jsonsafe.Value) (response.CanonicalDocument, error) {
	if rows.Kind() == 'n' {
		return response.CanonicalResultDocument("eth_getBlockReceipts", rows)
	}
	if rows.Kind() != '[' {
		return response.CanonicalDocument{}, fmt.Errorf("%w: block receipts must be an array", rpc.ErrMalformedResponse)
	}
	hash, height, err := RequestedBlockRef(req)
	if err != nil {
		return response.CanonicalDocument{}, err
	}
	var want string
	if hash != nil {
		want = hash.Hex()
	} else {
		want = "0x" + height.Text(16)
	}
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		fields, err := validateView(row)
		if err == nil {
			err = checkMinedIdentity(fields)
		}
		if err != nil {
			return fmt.Errorf("%w: receipt %d: %w", rpc.ErrMalformedResponse, i, err)
		}
		if hash != nil && checkedString(fields.BlockHash) != want {
			return fmt.Errorf("%w: receipt %d block hash does not match requested hash", rpc.ErrMalformedResponse, i)
		}
		if height != nil && checkedString(fields.BlockNumber) != want {
			return fmt.Errorf("%w: receipt %d block number does not match requested number", rpc.ErrMalformedResponse, i)
		}
		return nil
	}); err != nil {
		return response.CanonicalDocument{}, err
	}
	canonical, err := response.CanonicalResultDocument("eth_getBlockReceipts", rows)
	if err != nil {
		return response.CanonicalDocument{}, fmt.Errorf("%w: block receipts: %w", rpc.ErrMalformedResponse, err)
	}
	return canonical, nil
}

func RequestedHash(req rpc.Request) (protocol.Hash, error) {
	if len(req.Params) != 1 {
		return protocol.Hash{}, fmt.Errorf("%w: expected one transaction hash", rpc.ErrInvalidRequest)
	}
	s, ok := req.Params[0].(string)
	if !ok || !protocol.IsHexHash(s) {
		return protocol.Hash{}, fmt.Errorf("%w: transaction hash must be a 32-byte hex string", rpc.ErrInvalidRequest)
	}
	return protocol.HexToHash(s), nil
}

func RequestedBlockRef(req rpc.Request) (*protocol.Hash, *big.Int, error) {
	if len(req.Params) != 1 {
		return nil, nil, fmt.Errorf("%w: expected one block reference", rpc.ErrInvalidRequest)
	}
	ref := req.Params[0]
	if obj, ok := ref.(map[string]any); ok {
		if raw, ok := obj["blockHash"]; ok {
			if s, ok := raw.(string); ok && protocol.IsHexHash(s) {
				h := protocol.HexToHash(s)
				return &h, nil, nil
			}
			if h, ok := raw.(protocol.Hash); ok {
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
	if protocol.IsHexHash(s) {
		h := protocol.HexToHash(s)
		return &h, nil, nil
	}
	if strings.EqualFold(s, "latest") || strings.EqualFold(s, "safe") || strings.EqualFold(s, "finalized") {
		return nil, nil, fmt.Errorf("%w: moving block reference was not pinned before admission", rpc.ErrInvalidRequest)
	}
	return ParseBlockHeight(s)
}

func ParseBlockHeight(value any) (*protocol.Hash, *big.Int, error) {
	s, ok := value.(string)
	if !ok {
		return nil, nil, fmt.Errorf("%w: block number must be a hex quantity", rpc.ErrInvalidRequest)
	}
	canonical, err := codec.NormalizeHexQuantity(json.RawMessage(fmt.Sprintf("%q", s)))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid block number: %v", rpc.ErrInvalidRequest, err)
	}
	n, ok := new(big.Int).SetString(canonical, 10)
	if !ok {
		return nil, nil, fmt.Errorf("%w: invalid block number", rpc.ErrInvalidRequest)
	}
	return nil, n, nil
}

// Normalize compares the same checked official receipt as delivery.
func Normalize(value json.RawMessage) (string, error) {
	canonical, err := Encode(value)
	return string(canonical), err
}

func NormalizeBlock(value json.RawMessage) (string, error) {
	canonical, err := EncodeBlock(value)
	return string(canonical), err
}
