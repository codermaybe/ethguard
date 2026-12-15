package runtime

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/rpccall/broadcast"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// geth v1.17.10 uses a 20-second default for eth_sendRawTransactionSync when
// the caller omits a timeout. Keep the local polling path bounded to the same
// compatibility default while still honoring an explicit positive timeout.
const defaultTransactionReceiptTimeout = 20 * time.Second

// All four entries borrow caller bytes until admission. Keep one owned
// snapshot for both local validation and the exact payload sent upstream.
func snapshotTransaction(rawTx []byte) ([]byte, error) {
	if len(rawTx) > MaxRequestBytes {
		return nil, fmt.Errorf("runtime: signed transaction exceeds max request bytes: %w", rpc.ErrMemoryBudget)
	}
	return bytes.Clone(rawTx), nil
}

// Broadcast validates the transaction, sends it, and adjudicates propagation.
func (r *Runtime) Broadcast(ctx context.Context, rawTx []byte) (*rpc.WriteDecision, error) {
	release, err := r.limiter.Acquire(ctx, LaneLight)
	if err != nil {
		return writeRejection(err), err
	}
	defer release()
	rawTx, err = snapshotTransaction(rawTx)
	if err != nil {
		return writeRejection(err), err
	}
	hash, err := transaction.SignedHash(rawTx)
	if err != nil {
		return nil, err
	}

	snap := r.corroboration
	members := r.pool.VotingMembers()
	basis := len(members)
	encoded := make([]byte, 2+hex.EncodedLen(len(rawTx)))
	encoded[0], encoded[1] = '0', 'x'
	hex.Encode(encoded[2:], rawTx)
	params := []any{string(encoded)}

	const (
		writeResponseLimit         int64 = 64 << 10
		writeIdentityResponseLimit int64 = 512
	)
	var emissions []pool.Emission
	var collectErr error
	if snap.Mode == rpc.CorroborationForwarded {
		emissions, collectErr = r.pool.Forward(ctx, methods.MethodSendRawTransaction, params, pool.CollectOptions{
			Sources: members, Timeout: r.collectTimeout, ResponseLimit: writeResponseLimit, IdentityResponseLimit: writeIdentityResponseLimit,
		})
	} else {
		emissions, collectErr = r.pool.Broadcast(ctx, methods.MethodSendRawTransaction, params,
			pool.WithBroadcastTimeout(r.collectTimeout), pool.WithBroadcastSources(members),
			pool.WithBroadcastLimits(writeResponseLimit, writeIdentityResponseLimit))
	}

	answers := make([]rpc.SourceAnswer, 0, len(emissions))
	var faults []error
	if collectErr != nil {
		faults = append(faults, fmt.Errorf("collect: %w", collectErr))
	}
	sourceCapture := sourcecapture.FromContext(ctx)
	for i := range emissions {
		emission := &emissions[i]
		source := emission.Src.Ref()
		if sourceCapture != nil {
			errText := ""
			if cause := emission.Response.Err(); cause != nil {
				errText = boundedWriteEvidenceText(cause.Error())
			}
			sourceCapture.Record("broadcast", methods.MethodSendRawTransaction, source, emission.Response.Answer.Result, errText)
		}
		answer := broadcast.InterpretSendRawTransaction(source, &emission.Response)
		answer.Attempted = emission.Attempted
		if !emission.Attempted {
			answer.Relation = rpc.VerdictAbsent
		}
		answers = append(answers, answer)
	}
	if sourceCapture != nil && collectErr != nil {
		sourceCapture.Record("broadcast", methods.MethodSendRawTransaction, rpc.SourceRef{}, nil, boundedWriteEvidenceText(collectErr.Error()))
	}
	// Ordered forwarding may stop before visiting the remaining fixed members.
	// Their slots record scheduling absence without inventing a network cause.
	seen := make(map[string]bool, len(answers))
	for _, answer := range answers {
		seen[answer.Source.ID] = true
	}
	for _, member := range members {
		if !seen[member.ID()] {
			answers = append(answers, rpc.SourceAnswer{SourceSummary: rpc.SourceSummary{
				Source: member.Ref(), Relation: rpc.VerdictAbsent,
			}})
		}
	}
	decision, err := broadcast.ResolveWriteBroadcast(basis, snap, hash, answers, faults)
	if collectErr != nil && decision.Adjudication.Reason == rpc.ReasonUnassessed {
		return &decision, fmt.Errorf("write broadcast: %w", collectErr)
	}
	return &decision, err
}

// Keep only the capture's 4KiB metadata window plus one sentinel byte so
// Record still marks truncation and performs its existing UTF-8 boundary cut.
// This is a borrowed view; Record accounts the eventual bounded copy.
func boundedWriteEvidenceText(text string) string {
	const limit = (4 << 10) + 1
	if len(text) <= limit {
		return text
	}
	return text[:limit]
}

// ReceiptWait holds the latest query and latest formed observation. When a
// query fills both positions, the facade copies the observation for delivery.
type ReceiptWait struct {
	LastAttempt     *ReceiptAttempt
	LastObservation *ReceiptAttempt
}

type ReceiptAttempt struct {
	Sequence uint64
	Decision *rpc.Decision
	Err      error
}

// BroadcastAndWait submits once, then polls the shared receipt read under
// the receipt deadline. It returns both phases' evidence.
func (r *Runtime) BroadcastAndWait(ctx context.Context, rawTx []byte, timeout *time.Duration) (json.RawMessage, *rpc.WriteDecision, *ReceiptWait, error) {
	if timeout != nil && *timeout < 0 {
		return nil, nil, nil, fmt.Errorf("%w: negative receipt timeout", rpc.ErrInvalidRequest)
	}
	releaseSync, err := r.limiter.Acquire(ctx, LaneSync)
	if err != nil {
		return nil, writeRejection(err), nil, err
	}
	defer releaseSync()

	decision, err := r.Broadcast(ctx, rawTx)
	if err != nil {
		return nil, decision, nil, err
	}
	if decision == nil || decision.Status != rpc.WriteAccepted || decision.Hash == "" {
		return nil, decision, nil, fmt.Errorf("%w: transaction was not accepted for synchronous receipt", rpc.ErrNoValidResponse)
	}
	effectiveTimeout := defaultTransactionReceiptTimeout
	if timeout != nil && *timeout > 0 {
		effectiveTimeout = *timeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, effectiveTimeout)
	defer cancel()
	hash := decision.Hash
	wait := &ReceiptWait{}
	var sequence uint64
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := waitCtx.Err(); err != nil {
			return nil, decision, wait, err
		}
		sequence++
		receipt, receiptErr := r.pollReceiptRound(waitCtx, hash, sequence, wait)
		if receiptErr == nil {
			return receipt, decision, wait, nil
		}
		if !errors.Is(receiptErr, rpc.ErrNotFound) && !errors.Is(receiptErr, rpc.ErrConflict) && !errors.Is(receiptErr, rpc.ErrInsufficientSupport) && !errors.Is(receiptErr, rpc.ErrGuaranteeNotMet) {
			return nil, decision, wait, receiptErr
		}
		select {
		case <-waitCtx.Done():
			return nil, decision, wait, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func (r *Runtime) pollReceiptRound(ctx context.Context, hash string, sequence uint64, wait *ReceiptWait) (json.RawMessage, error) {
	release, err := r.limiter.Acquire(ctx, LaneReceiptPoll)
	if err != nil {
		d := callRejection(err)
		setReceiptAttempt(wait, sequence, &d, err)
		return nil, err
	}
	defer release()
	plan, err := r.readPlan(methods.MethodGetTransactionReceipt)
	if err != nil {
		setReceiptAttempt(wait, sequence, nil, err)
		return nil, err
	}
	limits := defaultReceiveLimits(plan)
	decision, err := r.aggregator.ExecutePlan(ctx, rpc.Request{
		Method: methods.MethodGetTransactionReceipt,
		Params: []any{hash},
	}, plan, true, limits)
	if err != nil {
		decision.Value = nil
		setReceiptAttempt(wait, sequence, &decision, err)
		return nil, err
	}
	// The admitted canonical receipt is either an object or JSON null.
	// Public typed projection belongs to client; polling needs only absence.
	if bytes.Equal(decision.Value, []byte("null")) {
		setReceiptAttempt(wait, sequence, &decision, rpc.ErrNotFound)
		return nil, rpc.ErrNotFound
	}
	setReceiptAttempt(wait, sequence, &decision, nil)
	return decision.Value, nil
}

func setReceiptAttempt(wait *ReceiptWait, sequence uint64, decision *rpc.Decision, err error) {
	attempt := &ReceiptAttempt{Sequence: sequence, Decision: decision, Err: err}
	wait.LastAttempt = attempt
	if formedReceiptObservation(decision) {
		wait.LastObservation = attempt
	}
}

// formedReceiptObservation consumes the query's existing semantic judgments.
// Internal aborts and protocol/communication failures alone form no receipt
// observation. No payload is decoded and no error text is classified here.
func formedReceiptObservation(decision *rpc.Decision) bool {
	if decision == nil || decision.Adjudication.Reason == rpc.ReasonInternalFailure {
		return false
	}
	switch decision.Adjudication.Reason {
	case rpc.ReasonAccepted, rpc.ReasonConflictingCandidates, rpc.ReasonInsufficientSupport, rpc.ReasonGuaranteeNotMet:
		return true
	}
	for _, source := range decision.Sources {
		if source.Answer.Kind != rpc.AnswerResult {
			continue
		}
		switch source.Answer.Interpretation.State {
		case rpc.InterpretationRejected, rpc.InterpretationValidated:
			return true
		}
	}
	return false
}

func writeRejection(err error) *rpc.WriteDecision {
	return &rpc.WriteDecision{Status: rpc.WriteUnknown, Adjudication: callRejection(err).Adjudication}
}
