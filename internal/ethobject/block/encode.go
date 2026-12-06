package block

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// Encode returns a source-local canonical official Block, preserving size
// and each embedded transaction's declared sender and inclusion context.
// Those declarations participate in the complete comparison value. They are
// not claims of sender recovery or independently proven inclusion. AdmitBlock
// checks payload commitments, body relations and method request binding.
// Internal number/hash anchor reads retain their separate minimal shape.
func Encode(raw json.RawMessage) (json.RawMessage, error) {
	if codec.IsJSONNull(raw) {
		return json.RawMessage("null"), nil
	}
	source, err := jsonsafe.ObjectFields(raw)
	if err != nil {
		return nil, fmt.Errorf("block encode: expected object: %w", err)
	}
	if !hasBlockHead(source) {
		return nil, fmt.Errorf("block head: missing number or hash")
	}
	// Reference reads may carry provider extensions, but any declared official
	// header/body member requires the complete corresponding object checks.
	reference := objectheader.ReferenceOnly(source)
	for _, name := range []string{"size", "transactions", "uncles", "withdrawals"} {
		if _, present := source[name]; present {
			reference = false
		}
	}
	if reference {
		return encodeHeaderOnly(source)
	}
	canonicalHeader, _, err := objectheader.DecodeWithCanonical(raw)
	if err != nil {
		return nil, fmt.Errorf("block encode: %w", err)
	}
	if _, txs := source["transactions"]; !txs {
		if _, uncles := source["uncles"]; !uncles {
			return canonicalHeader, nil
		}
	}
	return encodeBody(raw)
}

// EncodeForRequest validates a complete registered block response, including
// the hash-array body when fullTx=false. Internal reference-only projections
// remain confined to Encode and the dedicated header paths.
func EncodeForRequest(req rpc.Request, raw json.RawMessage, byHash bool) (json.RawMessage, error) {
	if codec.IsJSONNull(raw) {
		return json.RawMessage("null"), nil
	}
	head, err := objectheader.Decode(raw)
	if err != nil {
		return nil, malformed("block header", err)
	}
	if byHash && len(req.Params) > 0 {
		if want, ok := req.Params[0].(string); !ok || !strings.EqualFold(want, head.Hash().Hex()) {
			return nil, fmt.Errorf("%w: block hash does not match request", rpc.ErrAnchorMismatch)
		}
	}
	return encodeBody(raw)
}

func encodeBody(raw json.RawMessage) (json.RawMessage, error) {
	value, err := prepareBlock(raw)
	if err != nil {
		return nil, malformed("block encode", err)
	}
	return codec.MarshalNoEscape(value)
}

// prepareBlock is the shared concrete-shape projection for full block reads.
// It validates original spellings before constructing the official model.
func prepareBlock(raw json.RawMessage) (ethapi.Block, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return ethapi.Block{}, err
	}
	projected, err := response.ProjectBlock(view)
	if err != nil {
		return ethapi.Block{}, err
	}
	return ethapi.NewBlock(projected)
}

func hasBlockHead(source map[string]json.RawMessage) bool {
	_, number := source["number"]
	_, hash := source["hash"]
	return number && hash
}

func encodeHeaderOnly(source map[string]json.RawMessage) (json.RawMessage, error) {
	number, err := ethapi.NewQuantity(source["number"])
	if err != nil {
		return nil, err
	}
	hash, err := ethapi.NewHash(source["hash"])
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Hash   ethapi.Hash     `json:"hash"`
		Number ethapi.Quantity `json:"number"`
	}{hash, number})
}
