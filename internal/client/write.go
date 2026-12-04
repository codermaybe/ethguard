package client

import (
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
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
	if c.adapter != nil && c.adapter.declaration.LibraryBinary {
		return CallResult{Err: errAdapterOperation}, errAdapterOperation
	}
	return writeOperation(c, ctx, func(e *execution) (CallResult, error) {
		decision, err := c.runtime.Broadcast(e.ctx, rawTx, e.reservation)
		return CallResult{WriteDecision: decision}, err
	})
}

// SendTransaction mirrors go-ethereum's ethclient.SendTransaction: encode the
// signed transaction once through the BinaryTransaction contract (any value
// with MarshalBinary — *types.Transaction still qualifies), snapshot the
// bytes, and broadcast them. Encoding or local payload failures are local
// ErrInvalidRequest rejections; acceptance stays a propagation outcome, not a
// mining or executability claim.
func (c *Client) SendTransaction(ctx context.Context, tx BinaryTransaction) (CallResult, error) {
	if c.adapter != nil && !c.adapter.declaration.LibraryBinary {
		return CallResult{Err: errAdapterOperation}, errAdapterOperation
	}
	return writeOperation(c, ctx, func(e *execution) (CallResult, error) {
		return e.sendTransactionExec(tx)
	})
}

// The root already owns A/E, but no D permit crosses arbitrary MarshalBinary.
// Runtime bounds the borrowed product before its first copy, hash or encoding.
func (e *execution) sendTransactionExec(tx BinaryTransaction) (CallResult, error) {
	raw, err := e.encodeTransaction(tx, e.reservation)
	if err != nil {
		return CallResult{}, err
	}
	decision, err := e.client.runtime.Broadcast(e.ctx, raw, e.reservation)
	return CallResult{WriteDecision: decision}, err
}

// SendTransactionSync broadcasts a signed transaction and waits for its
// receipt, preserving the normal write decision and lifecycle semantics. The
// input is the BinaryTransaction contract: the transaction is encoded once,
// snapshotted, and every later validation consumes the same bytes.
func (c *Client) SendTransactionSync(ctx context.Context, tx BinaryTransaction, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	if c.adapter != nil && !c.adapter.declaration.LibraryBinary {
		return nil, CallResult{Err: errAdapterOperation}, errAdapterOperation
	}
	return executeOperation(c, ctx, runtime.CallEntryTransactionSync, methods.MethodSendRawTransaction, func(e *execution) (*ethapi.Receipt, CallResult, error) {
		if e.reservation == nil {
			return c.sendTransactionSyncObserved(e.ctx, tx, timeout, e.tracking.transactionObservation())
		}
		return e.sendTransactionSyncControlled(tx, nil, true, timeout)
	})
}

// sendTransactionSyncExec freezes the typed transaction once for both
// facades before the broadcast-and-poll execution.
func (c *Client) sendTransactionSyncExec(ctx context.Context, tx BinaryTransaction, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	return c.sendTransactionSyncObserved(ctx, tx, timeout, nil)
}
func (c *Client) sendTransactionSyncObserved(ctx context.Context, tx BinaryTransaction, timeout *time.Duration, observation *runtime.TransactionObservation) (*ethapi.Receipt, CallResult, error) {
	raw, err := snapshotBinaryTransaction(tx)
	if err != nil {
		return nil, CallResult{}, err
	}
	return c.sendRawTransactionSyncObserved(ctx, raw, timeout, observation)
}

// SendRawTransactionSync broadcasts raw signed bytes and waits for the
// corresponding receipt.
func (c *Client) SendRawTransactionSync(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	if c.adapter != nil && c.adapter.declaration.LibraryBinary {
		return nil, CallResult{Err: errAdapterOperation}, errAdapterOperation
	}
	return executeOperation(c, ctx, runtime.CallEntryTransactionSync, methods.MethodSendRawTransaction, func(e *execution) (*ethapi.Receipt, CallResult, error) {
		if e.reservation == nil {
			return c.sendRawTransactionSyncObserved(e.ctx, rawTx, timeout, e.tracking.transactionObservation())
		}
		return e.sendTransactionSyncControlled(nil, rawTx, false, timeout)
	})
}

func (e *execution) sendTransactionSyncControlled(tx BinaryTransaction, rawTx []byte, typed bool, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	// Freeze this scalar before user encoding. Ordinary typed writes keep
	// their existing encode-before-negative-timeout order above.
	if timeout != nil {
		value := *timeout
		if value < 0 {
			return nil, CallResult{}, fmt.Errorf("%w: negative receipt timeout", rpc.ErrInvalidRequest)
		}
		timeout = &value
	}
	var decision *rpc.WriteDecision
	var writeErr error
	rejection, admissionErr := e.reservation.WithTransactionRound(e.ctx, runtime.CallEntryBroadcast, func(child *runtime.CallReservation) {
		decision, writeErr = e.broadcastSyncTransaction(child, tx, rawTx, typed)
	})
	if admissionErr != nil {
		return nil, entryRejection(runtime.CallEntryTransactionSync, rejection), admissionErr
	}
	result := CallResult{WriteDecision: decision}
	if writeErr != nil {
		return nil, result, writeErr
	}
	receipt, wait, err := e.client.runtime.WaitForReceipt(e.ctx, decision, timeout, e.reservation)
	if wait != nil {
		// Each read has already transferred its facts to R and refunded A.
		// The exact Sync root can still borrow D for this independent delivery.
		release, processingErr := e.reservation.AcquireProcessing(context.WithoutCancel(e.ctx))
		if processingErr != nil {
			panic(processingErr)
		}
		func() {
			defer release()
			result.ReceiptWait = &ReceiptWaitResult{
				LastAttempt:     publicReceiptAttempt(wait.LastAttempt),
				LastObservation: cloneReceiptAttemptWithError(publicReceiptAttempt(wait.LastObservation), cloneDirectResultError),
			}
		}()
	}
	return receipt, result, err
}

// The user marshaler product and runtime's raw/hash/hex preparation all end
// in this first-round frame. Only propagation facts can cross the A refund.
// Arbitrary MarshalBinary remains outside D, with the full A/R already owned.
func (e *execution) broadcastSyncTransaction(child *runtime.CallReservation, tx BinaryTransaction, rawTx []byte, typed bool) (*rpc.WriteDecision, error) {
	if typed {
		var err error
		rawTx, err = e.encodeTransaction(tx, child)
		if err != nil {
			return nil, err
		}
	}
	return e.client.runtime.Broadcast(e.ctx, rawTx, child)
}

// sendRawTransactionSyncExec projects runtime evidence into caller-owned result
// positions without entering another public operation.
func (c *Client) sendRawTransactionSyncExec(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	return c.sendRawTransactionSyncObserved(ctx, rawTx, timeout, nil)
}
func (c *Client) sendRawTransactionSyncObserved(ctx context.Context, rawTx []byte, timeout *time.Duration, observation *runtime.TransactionObservation) (*ethapi.Receipt, CallResult, error) {
	receipt, decision, wait, err := c.runtime.BroadcastAndWaitObserved(ctx, rawTx, timeout, observation)
	result := CallResult{WriteDecision: decision}
	if wait != nil {
		result.ReceiptWait = &ReceiptWaitResult{
			LastAttempt:     publicReceiptAttempt(wait.LastAttempt),
			LastObservation: cloneReceiptAttempt(publicReceiptAttempt(wait.LastObservation)),
		}
	}
	return receipt, result, err
}

func publicReceiptAttempt(attempt *runtime.ReceiptAttempt) *ReceiptAttempt {
	if attempt == nil {
		return nil
	}
	return &ReceiptAttempt{Sequence: attempt.Sequence, Decision: attempt.Decision, Err: attempt.Err}
}
