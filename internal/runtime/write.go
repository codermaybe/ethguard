package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/aggregator"
	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/methods"
	"github.com/codermaybe/ethguard/internal/pool"
	"github.com/codermaybe/ethguard/internal/rpcengine"
	"github.com/codermaybe/ethguard/internal/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// geth v1.17.10 uses a 20-second default for eth_sendRawTransactionSync when
// the caller omits a timeout. Keep the local polling path bounded to the same
// compatibility default while still honoring an explicit positive timeout.
const defaultTransactionReceiptTimeout = 20 * time.Second

// Broadcast validates the transaction, sends it, and adjudicates propagation.
func (r *Runtime) Broadcast(ctx context.Context, rawTx []byte) (*rpc.WriteDecision, error) {
	// All local checks, hashing and wire encoding consume owned bytes, including
	// when the caller supplied raw bytes rather than a BinaryTransaction.
	rawTx = bytes.Clone(rawTx)
	hash, err := transaction.SignedHash(rawTx)
	if err != nil {
		return nil, err
	}

	snap := r.corroboration
	members := r.pool.VotingMembers()
	basis := len(members)
	params := []any{hexutil.Encode(rawTx)}

	var emissions []pool.Emission
	var collectErr error
	if snap.Mode == rpc.CorroborationForwarded {
		emissions, collectErr = r.pool.Forward(ctx, methods.MethodSendRawTransaction, params, pool.CollectOptions{Sources: members, Timeout: r.collectTimeout})
	} else {
		emissions, collectErr = r.pool.Broadcast(ctx, methods.MethodSendRawTransaction, params,
			pool.WithBroadcastTimeout(r.collectTimeout), pool.WithBroadcastSources(members))
	}

	answers := make([]rpc.SourceAnswer, 0, len(emissions))
	var faults []error
	if collectErr != nil {
		faults = append(faults, fmt.Errorf("collect: %w", collectErr))
	}
	collector := sourcecapture.CollectorFromContext(ctx)
	for i := range emissions {
		emission := &emissions[i]
		source := aggregator.SourceRefOf(emission.Src)
		if collector != nil {
			errText := ""
			if emission.Response.Err() != nil {
				errText = emission.Response.Err().Error()
			}
			collector.Record("broadcast", methods.MethodSendRawTransaction, source, emission.Response.Answer.Result, errText)
		}
		answer := methods.InterpretSendRawTransaction(source, &emission.Response)
		answer.Attempted = emission.Attempted
		if !emission.Attempted {
			answer.Relation = rpc.VerdictAbsent
		}

		answers = append(answers, answer)
	}
	if collector != nil && collectErr != nil {
		collector.Record("broadcast", methods.MethodSendRawTransaction, rpc.SourceRef{}, nil, collectErr.Error())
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
				Source: rpc.SourceRef{ID: member.ID(), Name: member.Name(), URL: member.URL()}, Relation: rpc.VerdictAbsent,
			}})
		}
	}
	decision, err := rpcengine.ResolveWriteBroadcast(basis, snap, hash, answers, faults)
	if collectErr != nil && decision.Adjudication.Reason == rpc.ReasonUnassessed {
		return &decision, fmt.Errorf("write broadcast: %w", collectErr)
	}
	return &decision, err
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
func (r *Runtime) BroadcastAndWait(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, *rpc.WriteDecision, *ReceiptWait, error) {
	if timeout != nil && *timeout < 0 {
		return nil, nil, nil, fmt.Errorf("%w: negative receipt timeout", rpc.ErrInvalidRequest)
	}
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
	hash := ethapi.Hash(common.HexToHash(decision.Hash).Hex())
	wait := &ReceiptWait{}
	var sequence uint64
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := waitCtx.Err(); err != nil {
			return nil, decision, wait, err
		}
		sequence++
		receipt, readDecision, receiptErr := r.TransactionReceipt(waitCtx, hash)
		attempt := &ReceiptAttempt{Sequence: sequence, Decision: readDecision, Err: receiptErr}
		wait.LastAttempt = attempt
		if formedReceiptObservation(attempt.Decision) {
			wait.LastObservation = attempt
		}
		if receiptErr == nil {
			return receipt, decision, wait, nil
		}
		if !errors.Is(receiptErr, ethereum.NotFound) && !errors.Is(receiptErr, rpc.ErrConflict) && !errors.Is(receiptErr, rpc.ErrInsufficientSupport) && !errors.Is(receiptErr, rpc.ErrGuaranteeNotMet) {
			return nil, decision, wait, receiptErr
		}
		select {
		case <-waitCtx.Done():
			return nil, decision, wait, waitCtx.Err()
		case <-ticker.C:
		}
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
