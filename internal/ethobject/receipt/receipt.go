package receipt

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethobject/log"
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
	receipts := make([]ethapi.Receipt, 0)
	var encoded bytes.Buffer
	encoded.WriteByte('[')
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		if row.Kind() == 'n' {
			return fmt.Errorf("block receipts[%d]: null receipt", i)
		}
		model, err := prepareValue(row)
		if err != nil {
			return fmt.Errorf("block receipts[%d]: %w", i, err)
		}
		canonical, err := codec.MarshalNoEscape(model)
		if err != nil {
			return err
		}
		if i > 0 {
			encoded.WriteByte(',')
		}
		encoded.Write(canonical)
		if retain {
			receipts = append(receipts, *model)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	encoded.WriteByte(']')
	return receipts, encoded.Bytes(), nil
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
	out, err := DecodeValue(value)
	if err != nil {
		return nil, err
	}
	return codec.MarshalNoEscape(out)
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
	projected, err := response.ProjectReceipt(view)
	if err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	out, err := ethapi.NewReceipt(projected)
	if err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	for i, item := range out.Logs {
		if err := log.ValidateValue(item); err != nil {
			return nil, fmt.Errorf("receipt logs[%d]: %w", i, err)
		}
	}
	if out.Status == nil && out.Root == nil {
		return nil, fmt.Errorf("receipt: missing status or root")
	}
	// The official field description defines an execution outcome, even
	// though its machine pattern accepts a wider QUANTITY domain.
	if out.Status != nil && *out.Status != "0x0" && *out.Status != "0x1" {
		return nil, fmt.Errorf("receipt: status must be failure (0) or success (1)")
	}
	if err := checkLogBindings(out.Logs, string(out.TransactionHash), string(out.BlockHash)); err != nil {
		return nil, err
	}
	if string(out.LogsBloom) != canonicalBloom(out.Logs) {
		return nil, fmt.Errorf("receipt: logsBloom disagrees with logs")
	}
	if err := validateReceiptNumbers(view); err != nil {
		return nil, err
	}
	return &out, nil
}

// zeroHash is the spelling a source writes when it leaves a hash out. The
// admission check this replaces compared a log's hashes only when they were
// non-zero, so Encode keeps that tolerance: a zero is an omission, not a
// claim about a different transaction. Without it this step would silently
// turn a Corroborated receipt into an encoding fault.
var zeroHash = protocol.Hash{}.Hex()

// checkLogBindings binds every log to the receipt that carries it. Both sides
// are already canonical, so a mismatch is a source disagreeing with itself
// rather than two spellings of one value.
func checkLogBindings(logs []ethapi.Log, transactionHash, blockHash string) error {
	for i, item := range logs {
		if string(item.TransactionHash) != zeroHash && string(item.TransactionHash) != transactionHash {
			return fmt.Errorf("receipt logs[%d]: transactionHash %s does not match receipt transactionHash %s", i, item.TransactionHash, transactionHash)
		}
		if string(*item.BlockHash) != zeroHash && string(*item.BlockHash) != blockHash {
			return fmt.Errorf("receipt logs[%d]: blockHash %s does not match receipt blockHash %s", i, *item.BlockHash, blockHash)
		}
	}
	return nil
}

// canonicalBloom builds the bloom of the logs this encoder just produced, so
// the emitted logsBloom is checked against the value EthGuard ships rather
// than against a second decoding of the source payload.
func canonicalBloom(logs []ethapi.Log) string {
	var bloom protocol.Bloom
	var address [protocol.AddressLength]byte
	var topic [protocol.HashLength]byte
	for _, item := range logs {
		// The log encoder already proved the exact widths and hex alphabet.
		// Decode into fixed storage instead of building a second log tree.
		_, _ = hex.Decode(address[:], []byte((*item.Address)[2:]))
		bloom.Add(address[:])
		for _, text := range *item.Topics {
			_, _ = hex.Decode(topic[:], []byte(text[2:]))
			bloom.Add(topic[:])
		}
	}
	var encoded [2 + 2*len(bloom)]byte
	copy(encoded[:2], "0x")
	hex.Encode(encoded[2:], bloom[:])
	return string(encoded[:])
}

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
