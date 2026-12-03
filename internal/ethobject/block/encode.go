package block

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/ethobject/hexcompat"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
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
	var source map[string]json.RawMessage
	if err := json.Unmarshal(raw, &source); err != nil || source == nil {
		return nil, fmt.Errorf("block encode: expected object")
	}
	if !hasBlockHead(source) {
		return nil, fmt.Errorf("block head: missing number or hash")
	}
	fields, err := projectHeader(raw)
	if err != nil {
		return nil, err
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
	return encodeBody(raw, fields)
}

// EncodeForRequest keeps hash binding ahead of body encoding and reuses the
// verified header's canonical bytes. Number-addressed reference-only reads
// retain Encode's minimal shape.
func EncodeForRequest(req rpc.Request, raw json.RawMessage, byHash bool) (json.RawMessage, error) {
	if !byHash || len(req.Params) == 0 || codec.IsJSONNull(raw) {
		return Encode(raw)
	}
	canonicalHeader, head, err := objectheader.DecodeWithCanonical(raw)
	if err != nil {
		return nil, malformed("block header", err)
	}
	if want, ok := req.Params[0].(string); !ok || !strings.EqualFold(want, head.Hash().Hex()) {
		return nil, fmt.Errorf("%w: block hash does not match request", rpc.ErrAnchorMismatch)
	}
	var source map[string]json.RawMessage
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, malformed("block shape", err)
	}
	if _, txs := source["transactions"]; !txs {
		if _, uncles := source["uncles"]; !uncles {
			return canonicalHeader, nil
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(canonicalHeader, &fields); err != nil {
		return nil, malformed("block shape", err)
	}
	return encodeBody(raw, fields)
}

func encodeBody(raw json.RawMessage, fields map[string]json.RawMessage) (json.RawMessage, error) {
	if err := projectBody(raw, fields); err != nil {
		return nil, err
	}
	out, err := parseBlock(fields)
	if err != nil {
		return nil, fmt.Errorf("block encode: %w", err)
	}
	return codec.MarshalNoEscape(out)
}

// Projection is shared by encoding and direct raw decoding. The entry points
// retain their distinct order around header integrity and error attribution;
// field selection, spelling compatibility and schema parsing live here once.
func projectHeader(raw json.RawMessage) (map[string]json.RawMessage, error) {
	projected, err := objectheader.Projection(raw)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(projected, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func projectBody(raw json.RawMessage, fields map[string]json.RawMessage) error {
	body, err := hexcompat.BlockBody(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, &fields)
}

func parseBlock(fields map[string]json.RawMessage) (ethapi.Block, error) {
	candidate, err := codec.MarshalNoEscape(fields)
	if err != nil {
		return ethapi.Block{}, err
	}
	return ethapi.NewBlock(candidate)
}

func hasBlockHead(source map[string]json.RawMessage) bool {
	_, number := source["number"]
	_, hash := source["hash"]
	return number && hash
}

func encodeHeaderOnly(source map[string]json.RawMessage) (json.RawMessage, error) {
	var number, hash string
	if err := json.Unmarshal(source["number"], &number); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(source["hash"], &hash); err != nil {
		return nil, err
	}
	if number == "" || len(hash) < 3 {
		return nil, fmt.Errorf("block head: missing number or hash")
	}
	height, err := rpc.ParseHexQuantity(number)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"hash": strings.ToLower(hash), "number": fmt.Sprintf("0x%x", height)})
}
