package client

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// CallContract returns the result of executing msg at blockNumber; nil uses
// the method's moving-reference rules. An accepted execution revert returns
// a *RevertError carrying its context. CallResult.Decision.Status records the
// guarantee, including source-local pending results and single-source forwarding.
func (c *Client) CallContract(ctx context.Context, msg ethapi.CallMsg, blockNumber *big.Int) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		blockArg, err := checkedBlockNumArg(blockNumber)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.callContract(msg, blockArg)
	})
}

func (c *Client) CallContractAtHash(ctx context.Context, msg ethapi.CallMsg, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		blockHash, err := validateHash(blockHash)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.callContract(msg, hashBlockArg(blockHash))
	})
}

func (c *Client) PendingCallContract(ctx context.Context, msg ethapi.CallMsg) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		return e.callContract(msg, "pending")
	})
}

func (e *execution) callContract(msg ethapi.CallMsg, blockArg any) ([]byte, CallResult, error) {
	call, err := toCallArg(msg)
	if err != nil {
		return nil, CallResult{}, err
	}
	decision, err := e.callTyped(methods.MethodCall, call, blockArg)
	result := CallResult{Decision: &decision}
	if err != nil {
		return nil, result, err
	}
	data, err := decodeCallDecision(decision)
	return data, result, err
}

// RevertError reports an accepted eth_call execution revert and preserves its
// data presence and representation. The message is the selected provider's
// context. The error makes no cross-source agreement claim; that guarantee
// belongs to CallResult.Decision.Status.
type RevertError struct {
	message string
	// Data is decoded once by the native call projection, accepting either
	// hex case. Missing, JSON null and non-hex data leave it nil; empty bytes
	// ("0x" or "0X") are a non-nil empty slice. Byte consumers use Data as
	// authoritative and must not reinterpret DataRaw to replace it.
	Data []byte
	// DataRaw is the original JSON data value, retained for ErrorData and
	// inspection, not a fallback for decoded Data. Structured data stays here
	// and is not forced into hex. Missing data leaves DataRaw empty; JSON
	// null is retained as the bytes `null`.
	DataRaw json.RawMessage
}

func (e *RevertError) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("ethguard: call reverted: %s: 0x%x", e.message, e.Data)
	}
	return fmt.Sprintf("ethguard: call reverted: %s", e.message)
}

// ErrorData makes RevertError compatible with go-ethereum's rpc.DataError.
// A hex string is returned unchanged. RevertError does not implement rpc.Error:
// go-ethereum's RevertErrorData helper also requires ErrorCode() == 3, so callers
// should use errors.As to read this error's Data or DataRaw directly.
// A structured value is returned as decoded JSON, never coerced to hex.
// Missing and JSON null return nil rather than an empty "0x", so absence
// is not presented as empty bytes.
func (e *RevertError) ErrorData() interface{} {
	if e == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(e.DataRaw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		if len(e.Data) > 0 {
			return "0x" + hex.EncodeToString(e.Data)
		}
		return nil
	}
	var value any
	if json.Unmarshal(trimmed, &value) == nil {
		return value
	}
	if len(e.Data) > 0 {
		return "0x" + hex.EncodeToString(e.Data)
	}
	return nil
}

// decodeCallDecision projects the accepted call decision through the
// typed decoder and maps the neutral revert carrier onto the facade's own
// error type. internal/client/values owns no facade error semantics.
func decodeCallDecision(decision rpc.Decision) ([]byte, error) {
	data, revert, err := values.DecodeCallDecision(decision)
	if err != nil {
		return nil, err
	}
	if revert != nil {
		return nil, &RevertError{message: revert.Message, Data: revert.Data, DataRaw: revert.DataRaw}
	}
	return data, nil
}

// toCallArg validates the generated request model and freezes its complete
// official fields as canonical JSON before reference preparation.
func toCallArg(msg ethapi.CallMsg) (json.RawMessage, error) {
	// Reject input that cannot fit even by itself before MarshalJSON copies
	// it. The bounded request encoder still checks the complete parameters.
	if msg.Input != nil && len(*msg.Input) > runtime.MaxRequestBytes-len(`{"input":""}`) {
		return nil, fmt.Errorf("ethguard: call input exceeds request size limit: %w", rpc.ErrMemoryBudget)
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("%w: call message: %v", rpc.ErrInvalidRequest, err)
	}
	checked, err := ethapi.NewCallMsg(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: call message: %v", rpc.ErrInvalidRequest, err)
	}
	// Keep canonical spelling and JSON escaping for authorization extensions.
	raw, err = json.Marshal(checked)
	if err != nil {
		return nil, fmt.Errorf("%w: call message: %v", rpc.ErrInvalidRequest, err)
	}
	return json.RawMessage(raw), nil
}

// EstimateGas returns the fleet's lower-median gas estimate for msg at the
// currently corroborated reference — a variable result, Selected at best, never
// claimed corroborated. A fleet that unanimously fails estimation fails as
// no-valid-response; the revert is never laundered into a number.
func (c *Client) EstimateGas(ctx context.Context, msg ethapi.CallMsg) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		return e.estimateGas(msg, "latest")
	})
}

func (c *Client) EstimateGasAtBlock(ctx context.Context, msg ethapi.CallMsg, blockNumber *big.Int) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		arg, err := checkedBlockNumArg(blockNumber)
		if err != nil {
			return 0, CallResult{}, err
		}
		return e.estimateGas(msg, arg)
	})
}

func (c *Client) EstimateGasAtBlockHash(ctx context.Context, msg ethapi.CallMsg, blockHash ethapi.Hash) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		blockHash, err := validateHash(blockHash)
		if err != nil {
			return 0, CallResult{}, err
		}
		return e.estimateGas(msg, hashBlockArg(blockHash))
	})
}

func (e *execution) estimateGas(msg ethapi.CallMsg, blockArg any) (uint64, CallResult, error) {
	call, err := toCallArg(msg)
	if err != nil {
		return 0, CallResult{}, err
	}
	decision, err := e.callTyped(methods.MethodEstimateGas, call, blockArg)
	result := CallResult{Decision: &decision}
	if err != nil {
		return 0, result, err
	}
	gas, err := values.DecodeGasEstimate(decision.Value)
	return gas, result, err
}

// SuggestGasTipCap returns the fleet's lower-median priority-fee estimate —
// a variable result resolved by robust selection, never claimed corroborated.
func (c *Client) SuggestGasTipCap(ctx context.Context) (*big.Int, CallResult, error) {
	return readQuantity(ctx, c, methods.MethodMaxPriorityFeePerGas)
}

// SuggestGasPrice returns the fleet's lower-median gas price — a variable
// result resolved by robust selection, never claimed corroborated.
func (c *Client) SuggestGasPrice(ctx context.Context) (*big.Int, CallResult, error) {
	return readQuantity(ctx, c, methods.MethodGasPrice)
}

// FeeHistory returns the fleet-corroborated fee history ending at the
// corroborated reference: lastBlock nil pins the moving "latest" tag, an
// explicit number passes through. The range is chain-determined once
// lastBlock is pinned, so the decision is Corroborated when sources agree;
// cross-client percentile rounding of Reward is the known liveness gate and
// fails closed as conflict until the soak measures it.
func (c *Client) FeeHistory(ctx context.Context, blockCount uint64, lastBlock *big.Int, rewardPercentiles []float64) (*ethapi.FeeHistoryResult, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.FeeHistoryResult, CallResult, error) {
		lastRef, err := checkedBlockNumArg(lastBlock)
		if err != nil {
			return nil, CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodFeeHistory, "0x"+strconv.FormatUint(blockCount, 16), lastRef, rewardPercentiles)
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		history, projectErr := values.DecodeFeeHistory(decision.Value)
		return history, CallResult{Decision: &decision}, projectErr
	})
}

// BlobBaseFee returns the fleet's lower-median blob base fee (EIP-4844) — a
// variable result, so the decision is Selected at best, with outliers kept as
// evidence.
func (c *Client) BlobBaseFee(ctx context.Context) (*big.Int, CallResult, error) {
	return readQuantity(ctx, c, methods.MethodBlobBaseFee)
}

// CreateAccessList creates an EIP-2930 access list for a transaction at the
// corroborated reference block or an explicitly provided block argument.
// This EthGuard typed extension returns the access list alongside its decision
// evidence in CallResult.
func (c *Client) CreateAccessList(ctx context.Context, msg any, blockNrOrHash ...any) (*ethapi.AccessListResult, CallResult, error) {
	params := []any{msg}
	if len(blockNrOrHash) > 0 {
		params = append(params, blockNrOrHash[0])
	}
	return executeOperation(c, ctx, func(e *execution) (*ethapi.AccessListResult, CallResult, error) {
		decision, err := e.callTyped(methods.MethodCreateAccessList, params...)
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		result, err := values.DecodeAccessListResult(decision.Value)
		return result, CallResult{Decision: &decision}, err
	})
}
