package receipt

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/protocol/fromrpc"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// EncodeBlock encodes one complete eth_getBlockReceipts response using the
// same protected receipt model as Encode. Null is an absent block; [] is an
// empty block. Null or invalid elements invalidate the whole source response.
func EncodeBlock(value json.RawMessage) (json.RawMessage, error) {
	_, canonical, err := decodeBlockValue(value, false)
	return canonical, err
}

// DecodeBlockValue validates the whole response before constructing receipts.
// Its canonical bytes and typed values come from the same checked models.
func DecodeBlockValue(value json.RawMessage) ([]ethapi.Receipt, json.RawMessage, error) {
	return decodeBlockValue(value, true)
}

func decodeBlockValue(value json.RawMessage, retain bool) ([]ethapi.Receipt, json.RawMessage, error) {
	rows, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, nil, fmt.Errorf("receipt JSON: %w", err)
	}
	return decodeBlockValueChecked(rows, retain)
}

// DecodeBlockValueChecked consumes an entire safety-checked receipt response;
// its elements inherit that gate rather than rescanning the original bytes.
func DecodeBlockValueChecked(rows jsonsafe.Value) ([]ethapi.Receipt, json.RawMessage, error) {
	return decodeBlockValueChecked(rows, true)
}

func decodeBlockValueChecked(rows jsonsafe.Value, retain bool) ([]ethapi.Receipt, json.RawMessage, error) {
	if rows.Kind() == 'n' {
		return nil, json.RawMessage("null"), nil
	}
	if rows.Kind() != '[' {
		return nil, nil, fmt.Errorf("block receipts: expected an array")
	}
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		if row.Kind() == 'n' {
			return fmt.Errorf("block receipts[%d]: null receipt", i)
		}
		if _, err := validateView(row); err != nil {
			return fmt.Errorf("block receipts[%d]: %w", i, err)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	canonical, err := response.CanonicalResult("eth_getBlockReceipts", rows)
	if err != nil {
		return nil, nil, err
	}
	if !retain {
		return nil, canonical, nil
	}
	receipts, err := ethapi.NewGetBlockReceiptsResult(canonical)
	if err != nil {
		return nil, nil, err
	}
	return *receipts, canonical, nil
}

// Encode checks one eth_getTransactionReceipt result and returns the canonical
// JSON of the official fields plus receipt integrity protections. JSON null
// stays null. Optional nullable addresses preserve absence and explicit null
// distinctly. An empty logs array stays [].
//
// Every protected field is checked here, so a missing or malformed one is a
// fault rather than a default. Each log's nonzero transactionHash and blockHash
// must match the receipt, and logsBloom must equal CreateBloom over the logs
// this function just built: the bloom that ships is the bloom that
// was checked. PrepareTransaction and PrepareBlock additionally bind receipts
// to the request they answer.
// Addresses and hashes are lowercase. Quantities are canonical QUANTITY.
// Log data keeps leading zeros. Array order is unchanged. JSON is compact,
// HTML escaping is off, and field order is the encoder struct order.
func Encode(value json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("receipt JSON: %w", err)
	}
	if view.Kind() == 'n' {
		return json.RawMessage("null"), nil
	}
	if _, err := validateView(view); err != nil {
		return nil, err
	}
	return response.CanonicalReceipt(view)
}

// DecodeValue returns the checked official receipt without constructing the
// mined calculation representation. JSON null remains an absent value.
func DecodeValue(value json.RawMessage) (*ethapi.Receipt, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("receipt JSON: %w", err)
	}
	return DecodeValueChecked(view)
}

// DecodeValueChecked applies receipt integrity to a complete safety-checked
// source view. Newly projected bytes still cross the generated constructor gate.
func DecodeValueChecked(view jsonsafe.Value) (*ethapi.Receipt, error) {
	return prepareValue(view)
}

func prepareValue(view jsonsafe.Value) (*ethapi.Receipt, error) {
	if view.Kind() == 'n' {
		return nil, nil
	}
	if _, err := validateView(view); err != nil {
		return nil, err
	}
	canonical, err := response.CanonicalReceipt(view)
	if err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	out, err := ethapi.NewReceipt(canonical)
	if err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	return &out, nil
}

// A zero log hash is an explicit omission under the receipt binding contract.
var zeroHash = protocol.Hash{}.Hex()

// Decoded couples the consensus input with its checked RPC context. Identity,
// presence and location belong to this object, never to protocol. The same
// official value supplies canonical JSON and request/commitment binding.
type Decoded struct {
	*protocol.Receipt
	value *ethapi.Receipt
}

// Decode checks the canonical receipt, its logs and bloom, and its mined
// identity before returning the private algorithm representation. Root null
// is handled by the caller's query/event policy and is rejected here.
func Decode(value json.RawMessage) (*protocol.Receipt, error) {
	_, r, err := DecodeWithCanonical(value)
	if err != nil {
		return nil, err
	}
	return r.Receipt, nil
}

// DecodeWithCanonical runs the complete Decode flow once and also returns
// the canonical bytes of the same checked official model used for calculation.
// Callers bind that canonical value to the request without rebuilding it.
// On failure both returns are nil and the error is exactly Decode's.
func DecodeWithCanonical(value json.RawMessage) (json.RawMessage, *Decoded, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, nil, fmt.Errorf("receipt JSON: %w", err)
	}
	return decodeWithCanonicalChecked(view)
}

// decodeWithCanonicalChecked keeps the checked official model for the
// calculation bridge without rescanning the original document or child row.
func decodeWithCanonicalChecked(value jsonsafe.Value) (json.RawMessage, *Decoded, error) {
	native, err := prepareValue(value)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := codec.MarshalNoEscape(native)
	if err != nil {
		return nil, nil, err
	}
	if native == nil {
		return nil, nil, fmt.Errorf("receipt: invalid payload")
	}
	r, err := fromrpc.Receipt(*native)
	if err != nil {
		return nil, nil, fmt.Errorf("receipt: invalid payload")
	}
	if protocol.HexToHash(string(native.TransactionHash)) == (protocol.Hash{}) || protocol.HexToHash(string(native.BlockHash)) == (protocol.Hash{}) {
		return nil, nil, fmt.Errorf("receipt: missing transaction or block hash")
	}
	return canonical, &Decoded{Receipt: r, value: native}, nil
}
