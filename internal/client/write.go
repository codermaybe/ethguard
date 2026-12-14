package client

import (
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// SendRawTransaction broadcasts signed transaction bytes to the full voting
// basis and adjudicates the outcome as relative trust (decision-map #4, the
// write-path prototype). The completion result carries WriteDecision — the
// CallResult.Err and the trailing error are the same conclusion.
//
// Semantics:
//
//   - The request rides pool.Broadcast: every requestable source is contacted
//     in one wave, with no tip-freshness gate and no first-success
//     short-circuit. The same raw bytes re-sent are idempotent, so this is
//     safe to retry at the caller level too.
//   - The voting basis is captured before any request (decision 0025): the
//     membership snapshot, the corroboration mode, and the support floor.
//     Forwarded mode tries one member at a time and reports a matching
//     WriteAccepted with Required=1 without claiming corroboration.
//   - A quorum-reaching hash cluster is WriteAccepted; minority dissent and
//     rejections are evidence, not failure. Rejection bodies never join the
//     hash cluster, even when their text suggests the transaction is already
//     in that source's pool; callers that need idempotent-retry semantics
//     should re-read via TransactionReceipt on the winning hash.
//     ReasonRejected describes answering sources only; an unavailable source
//     may already have received the transaction. Neither a rejection nor a
//     transport fault proves non-submission or transaction invalidity.
//   - Adjudication distinguishes conflicting candidates, insufficient support,
//     protocol rejection and a winning hash that differs from SubmittedHash.
//     Returned errors preserve the corresponding errors.Is classifications.
//
// Receipt waiting is deliberately separate: follow up with TransactionReceipt
// on the winning hash once the caller's confirmation policy decides the
// window.
func (c *Client) SendRawTransaction(ctx context.Context, rawTx []byte) (CallResult, error) {
	_, result, err := executeOperation(c, ctx, func(e *execution) (struct{}, CallResult, error) {
		if maxBytes := c.runtime.MaxRequestBytes(); maxBytes > 0 && len(rawTx) > maxBytes {
			return struct{}{}, CallResult{}, fmt.Errorf("ethguard: raw transaction size %d exceeds limit %d: %w", len(rawTx), maxBytes, rpc.ErrMemoryBudget)
		}
		decision, err := c.runtime.Broadcast(e.ctx, rawTx)
		return struct{}{}, CallResult{WriteDecision: decision}, err
	})
	return result, err
}

// SendTransaction mirrors go-ethereum's ethclient.SendTransaction: encode the
// signed transaction once through the BinaryTransaction contract (any value
// with MarshalBinary — *types.Transaction still qualifies), snapshot the
// bytes, and broadcast them. Encoding or local payload failures are local
// ErrInvalidRequest rejections; acceptance stays a propagation outcome, not a
// mining or executability claim.
func (c *Client) SendTransaction(ctx context.Context, tx BinaryTransaction) (CallResult, error) {
	_, result, err := executeOperation(c, ctx, func(e *execution) (struct{}, CallResult, error) {
		raw, err := snapshotBinaryTransaction(tx)
		if err != nil {
			return struct{}{}, CallResult{}, err
		}
		if maxBytes := c.runtime.MaxRequestBytes(); maxBytes > 0 && len(raw) > maxBytes {
			return struct{}{}, CallResult{}, fmt.Errorf("ethguard: raw transaction size %d exceeds limit %d: %w", len(raw), maxBytes, rpc.ErrMemoryBudget)
		}
		decision, err := c.runtime.Broadcast(e.ctx, raw)
		return struct{}{}, CallResult{WriteDecision: decision}, err
	})
	return result, err
}

// SendTransactionSync broadcasts a signed transaction and waits for its
// receipt, preserving the normal write decision and lifecycle semantics. The
// input is the BinaryTransaction contract: the transaction is encoded once,
// snapshotted, and every later validation consumes the same bytes.
func (c *Client) SendTransactionSync(ctx context.Context, tx BinaryTransaction, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Receipt, CallResult, error) {
		raw, err := snapshotBinaryTransaction(tx)
		if err != nil {
			return nil, CallResult{}, err
		}
		return c.broadcastAndWait(e.ctx, raw, timeout)
	})
}

// SendRawTransactionSync broadcasts raw signed bytes and waits for the
// corresponding receipt.
func (c *Client) SendRawTransactionSync(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Receipt, CallResult, error) {
		return c.broadcastAndWait(e.ctx, rawTx, timeout)
	})
}

func (c *Client) broadcastAndWait(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	if maxBytes := c.runtime.MaxRequestBytes(); maxBytes > 0 && len(rawTx) > maxBytes {
		return nil, CallResult{}, fmt.Errorf("ethguard: raw transaction size %d exceeds limit %d: %w", len(rawTx), maxBytes, rpc.ErrMemoryBudget)
	}
	receipt, decision, wait, err := c.runtime.BroadcastAndWait(ctx, rawTx, timeout)
	result := CallResult{WriteDecision: decision}
	if wait != nil {
		result.ReceiptWait = &ReceiptWaitResult{
			LastAttempt:     publicReceiptAttempt(wait.LastAttempt),
			LastObservation: cloneReceiptAttempt(publicReceiptAttempt(wait.LastObservation)),
		}
	}
	if err != nil {
		return nil, result, err
	}
	projected, err := values.DecodeReceiptAdmitted(receipt)
	if err != nil && result.ReceiptWait != nil && result.ReceiptWait.LastAttempt != nil {
		result.ReceiptWait.LastAttempt.Err = err
		if result.ReceiptWait.LastObservation != nil && result.ReceiptWait.LastObservation.Sequence == result.ReceiptWait.LastAttempt.Sequence {
			result.ReceiptWait.LastObservation.Err = err
		}
	}
	return projected, result, err
}

func publicReceiptAttempt(attempt *runtime.ReceiptAttempt) *ReceiptAttempt {
	if attempt == nil {
		return nil
	}
	return &ReceiptAttempt{Sequence: attempt.Sequence, Decision: attempt.Decision, Err: attempt.Err}
}
