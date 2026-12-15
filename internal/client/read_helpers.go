package client

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// callTyped is the typed facade's aggregate entry. The corroboration
// requirement rides the invocation (runtime.ReadStrict), never the
// context and never the request; Call stays the generic decision entry, and
// the two never share a requirement carrier. Forwarded mode and the
// pending-local route keep their documented exemptions.
func (e *execution) callTyped(method string, params ...any) (rpc.Decision, error) {
	return e.client.runtime.ReadStrict(e.ctx, rpc.Request{Method: method, Params: params})
}

// aggregateScalar decodes the resolved value through its generated scalar
// model. Projection failures retain the aggregated decision and its facts.
func aggregateScalar[T ~string](e *execution, method string, decode func(json.RawMessage) (T, error), params ...any) (T, CallResult, error) {
	decision, err := e.callTyped(method, params...)
	result := CallResult{Decision: &decision}
	if err != nil {
		return "", result, err
	}
	value, err := decode(decision.Value)
	if err != nil {
		return "", result, fmt.Errorf("%w: decode %s: %w", rpc.ErrMalformedResponse, method, err)
	}
	return value, result, nil
}

// readQuantity handles the public quantity methods without input arguments.
func readQuantity(ctx context.Context, c *Client, method string) (*big.Int, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*big.Int, CallResult, error) {
		return e.readQuantity(method)
	})
}

func (e *execution) readQuantity(method string, params ...any) (*big.Int, CallResult, error) {
	decision, err := e.callTyped(method, params...)
	if err != nil {
		return nil, CallResult{Decision: &decision}, err
	}
	value, projectErr := decodeQuantity(method, decision)
	return value, CallResult{Decision: &decision}, projectErr
}

// decodeQuantity projects the admitted scalar without calling the method's
// diagnostic normalizer or repeating its response processing.
func decodeQuantity(method string, decision rpc.Decision) (*big.Int, error) {
	var digits string
	var err error
	base := 16
	if method == methods.MethodNetVersion {
		var value ethapi.DecimalString
		value, err = ethapi.NewDecimalString(decision.Value)
		digits, base = string(value), 10
	} else {
		var value ethapi.Quantity
		value, err = ethapi.NewQuantity(decision.Value)
		if err == nil {
			digits = string(value)[2:]
		}
	}
	if err != nil {
		return nil, fmt.Errorf("ethguard: decode %s: %w: %w", method, rpc.ErrMalformedResponse, err)
	}
	value, ok := new(big.Int).SetString(digits, base)
	if !ok {
		return nil, fmt.Errorf("ethguard: invalid %s %q: %w", method, digits, rpc.ErrMalformedResponse)
	}
	return value, nil
}

// validateAddress re-validates one caller-supplied generated address value
// and returns its canonical lowercase spelling. Directly constructed values
// can carry any string — including the empty one — so every entry validates
// before it builds a reference or contacts the network, and only the canonical
// value rides the wire. The empty string, a wrong prefix, wrong length, or
// non-hex text is rejected locally as ErrInvalidRequest; the explicit all-zero
// address is legal.
func validateAddress(v ethapi.Address) (ethapi.Address, error) {
	canon, err := validateFixedHex("address", string(v), 42)
	if err != nil {
		return "", err
	}
	return ethapi.Address(canon), nil
}

// validateHash is the hash-side twin of validateAddress: it validates the
// fixed 32-byte hex input directly and returns its canonical lowercase
// spelling so no entry sends a raw spelling.
func validateHash(v ethapi.Hash) (ethapi.Hash, error) {
	canon, err := validateFixedHex("hash", string(v), 66)
	if err != nil {
		return "", err
	}
	return ethapi.Hash(canon), nil
}

// validateFixedHex validates a fixed-width 0x-prefixed ASCII hex string and
// returns its canonical lowercase spelling without allocating when already
// lowercase.
func validateFixedHex(kind, value string, want int) (string, error) {
	if len(value) != want {
		return "", invalidFixedHexLength(kind, value, want)
	}
	if value[0] != '0' || (value[1] != 'x' && value[1] != 'X') {
		return "", fmt.Errorf("ethguard: invalid %s %q: %w", kind, value, ErrInvalidRequest)
	}
	hasUpper := value[1] == 'X'
	for i := 2; i < len(value); i++ {
		c := value[i]
		switch {
		case (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'):
		case c >= 'A' && c <= 'F':
			hasUpper = true
		default:
			return "", fmt.Errorf("ethguard: invalid %s %q: %w", kind, value, ErrInvalidRequest)
		}
	}
	if !hasUpper {
		return value, nil
	}
	buf := make([]byte, len(value))
	buf[0] = '0'
	buf[1] = 'x'
	for i := 2; i < len(value); i++ {
		c := value[i]
		if c >= 'A' && c <= 'F' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	return string(buf), nil
}

// invalidFixedHexLength preserves short input diagnostics without quoting or
// retaining arbitrary caller text. Only a bounded input reaches %q; long
// inputs contribute their length alone, so the error cannot pin their bytes.
func invalidFixedHexLength(kind, value string, want int) error {
	const maxQuotedBytes = 128
	if len(value) <= maxQuotedBytes {
		return fmt.Errorf("ethguard: invalid %s %q: %w", kind, value, ErrInvalidRequest)
	}
	return fmt.Errorf("ethguard: invalid %s length %d, want %d bytes: %w", kind, len(value), want, ErrInvalidRequest)
}

// validateAddressHash validates one address together with one storage-slot
// hash — the shared shape of every StorageAt entry. The slot keeps the
// fixed-32-byte Hash contract.
func validateAddressHash(account ethapi.Address, key ethapi.Hash) (ethapi.Address, ethapi.Hash, error) {
	account, err := validateAddress(account)
	if err != nil {
		return "", "", err
	}
	key, err = validateHash(key)
	if err != nil {
		return "", "", err
	}
	return account, key, nil
}

// hashBlockArg is the explicit EIP-1898 form used by the hash-specific
// go-ethereum methods. Keeping the false flag present is part of the wire
// contract: providers must see {blockHash, requireCanonical:false}. The
// hash must already be validated; callers pass the canonical spelling.
func hashBlockArg(blockHash ethapi.Hash) map[string]any {
	return map[string]any{
		"blockHash":        string(blockHash),
		"requireCanonical": false,
	}
}

// toBlockNumArg mirrors go-ethereum's conversion of a block number argument.
func toBlockNumArg(number *big.Int) string {
	if number == nil {
		return "latest"
	}
	if number.Sign() < 0 {
		// Int64 on a value outside int64 range truncates, which could fold an
		// out-of-range negative onto a known tag (-2..-5). Reject it here so
		// checkedBlockNumArg fails the request locally instead.
		if !number.IsInt64() {
			return ""
		}
		switch number.Int64() {
		case -1:
			return "pending"
		case -2:
			return "latest"
		case -3:
			return "finalized"
		case -4:
			return "safe"
		case -5:
			return "0x0"
		default:
			return ""
		}
	}
	return "0x" + number.Text(16)
}

func checkedBlockNumArg(number *big.Int) (string, error) {
	// Each hex digit carries four bits. Reject impossible lengths without
	// materializing the hex quantity or a large decimal diagnostic.
	if number != nil && number.Sign() > 0 && number.BitLen() > 4*(runtime.MaxRequestBytes-len("0x")) {
		return "", fmt.Errorf("ethguard: block number exceeds request size limit: %w", rpc.ErrMemoryBudget)
	}
	arg := toBlockNumArg(number)
	if arg == "" {
		if !number.IsInt64() {
			return "", fmt.Errorf("ethguard: unsupported block number outside int64 range: %w", ErrInvalidRequest)
		}
		return "", fmt.Errorf("ethguard: unsupported block number %s: %w", number.String(), ErrInvalidRequest)
	}
	return arg, nil
}
