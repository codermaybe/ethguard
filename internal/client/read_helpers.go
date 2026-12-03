package client

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// callTyped is the typed facade's aggregate entry. The corroboration
// requirement rides the invocation (read.Aggregator.AggregateStrict), never the
// context and never the request; Call stays the generic decision entry, and
// the two never share a requirement carrier. Forwarded mode and the
// pending-local route keep their documented exemptions.
func (e *execution) callTyped(method string, params ...any) (rpc.Decision, error) {
	return e.client.runtime.ReadStrict(e.ctx, rpc.Request{Method: method, Params: params}, e.reservation)
}

// aggregateScalar decodes the resolved value through its generated scalar
// model. Projection failures retain the aggregated decision and its facts.
func aggregateScalar[T ~string](e *execution, method string, decode func(json.RawMessage) (T, error), params ...any) (*T, rpc.Decision, error) {
	decision, err := e.callTyped(method, params...)
	if err != nil {
		return nil, decision, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, decision, err
	}
	defer release()
	raw, err := codec.FoldWireHexCase(decision.Value)
	if err != nil {
		return nil, decision, fmt.Errorf("%w: decode %s: %w", rpc.ErrMalformedResponse, method, err)
	}
	value, err := decode(raw)
	if err != nil {
		return nil, decision, fmt.Errorf("%w: decode %s: %w", rpc.ErrMalformedResponse, method, err)
	}
	return &value, decision, nil
}

// decisionOf snapshots the aggregator-produced decision onto the result.
// A local rejection before any adjudication constructs an empty CallResult
// directly; this helper is only called with an aggregator outcome, so the
// pointer always carries that outcome's facts.
func decisionOf(decision rpc.Decision) *rpc.Decision {
	return &decision
}

// readQuantity is the shared shape of the quantity reads: validate inside
// the operation, aggregate, project through the owning method's normalizer.
// The projection failure keeps the aggregated facts.
func readQuantity(ctx context.Context, c *Client, method string, params ...any) (*big.Int, CallResult, error) {
	return nativeRead(c, ctx, method, params, func(e *execution) (*big.Int, CallResult, error) {
		return readQuantityExec(e.ctx, c, e.reservation, method, params...)
	})
}

func readQuantityExec(ctx context.Context, c *Client, reservation *runtime.CallReservation, method string, params ...any) (*big.Int, CallResult, error) {
	decision, err := c.runtime.ReadStrict(ctx, rpc.Request{Method: method, Params: params}, reservation)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := reservation.AcquireProcessing(ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	value, projectErr := c.decodedQuantity(method, decision)
	return value, CallResult{Decision: decisionOf(decision)}, projectErr
}

// decodedQuantity reduces one decision's canonical quantity spelling into a
// big.Int through the owning method's normalizer.
func (c *Client) decodedQuantity(method string, decision rpc.Decision) (*big.Int, error) {
	canonical, err := c.Normalize(method, decision.Value)
	if err != nil {
		return nil, fmt.Errorf("ethguard: decode %s: %w", method, err)
	}
	value, ok := new(big.Int).SetString(canonical, 10)
	if !ok {
		return nil, fmt.Errorf("ethguard: invalid %s %q", method, canonical)
	}
	return value, nil
}

// validateAddress re-validates one caller-supplied generated address value
// through the generated constructor and returns its canonical lowercase
// spelling. Directly constructed values can carry any string — including
// the empty one — so every entry validates before it builds a reference or
// contacts the network, and only the canonical value rides the wire. The
// empty string, a wrong prefix, wrong length, or non-hex text is rejected
// locally as ErrInvalidRequest; the explicit all-zero address is legal.
func validateAddress(v ethapi.Address) (ethapi.Address, error) {
	// Directly constructed aliases may contain arbitrary strings. Check the
	// fixed wire width before JSON quoting, folding or diagnostic formatting.
	if len(v) != 42 {
		return "", invalidFixedHexLength("address", string(v), 42)
	}
	quoted, err := json.Marshal(string(v))
	if err != nil {
		return "", fmt.Errorf("ethguard: invalid address: %w", ErrInvalidRequest)
	}
	canon, err := ethapi.NewAddress(codec.FoldHexSpelling(quoted))
	if err != nil {
		return "", fmt.Errorf("ethguard: invalid address %q: %w", string(v), ErrInvalidRequest)
	}
	return canon, nil
}

// validateHash is the hash-side twin of validateAddress: the generated
// constructor validates the explicitly case-folded 32-byte input, and no
// entry sends the raw spelling.
func validateHash(v ethapi.Hash) (ethapi.Hash, error) {
	if len(v) != 66 {
		return "", invalidFixedHexLength("hash", string(v), 66)
	}
	quoted, err := json.Marshal(string(v))
	if err != nil {
		return "", fmt.Errorf("ethguard: invalid hash: %w", ErrInvalidRequest)
	}
	canon, err := ethapi.NewHash(codec.FoldHexSpelling(quoted))
	if err != nil {
		return "", fmt.Errorf("ethguard: invalid hash %q: %w", string(v), ErrInvalidRequest)
	}
	return canon, nil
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

func (e *execution) checkedBlockNumArg(number *big.Int) (string, error) {
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return checkedBlockNumArg(number)
}

func checkedBlockNumArg(number *big.Int) (string, error) {
	arg := toBlockNumArg(number)
	if arg == "" {
		return "", fmt.Errorf("ethguard: unsupported block number %s: %w", number.String(), ErrInvalidRequest)
	}
	return arg, nil
}
