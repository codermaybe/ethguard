package runtime

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/broadcast"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// geth v1.17.10 uses a 20-second default for eth_sendRawTransactionSync when
// the caller omits a timeout. Keep the local polling path bounded to the same
// compatibility default while still honoring an explicit positive timeout.
const defaultTransactionReceiptTimeout = 20 * time.Second

// Broadcast validates the transaction, sends it, and adjudicates propagation.
func (r *Runtime) Broadcast(ctx context.Context, rawTx []byte, reservation *CallReservation) (*rpc.WriteDecision, error) {
	limits, err := r.consumeEntry(ctx, rpc.Request{Method: methods.MethodSendRawTransaction}, reservation, CallEntryBroadcast)
	if err != nil {
		return r.writeRejection(err), err
	}
	scope, err := adjudication.BeginProcessing(ctx, r.processing)
	if err != nil {
		return r.writeRejection(err), err
	}
	defer scope.Close()
	if reservation != nil {
		if err := checkWriteInput(rawTx, limits.Request); err != nil {
			return r.writeRejection(err), err
		}
	}
	// All local checks, hashing and wire encoding consume owned bytes, including
	// when the caller supplied raw bytes rather than a BinaryTransaction.
	rawTx = bytes.Clone(rawTx)
	hash, err := transaction.SignedHash(rawTx)
	if err != nil {
		if reservation != nil {
			return r.writeRejection(err), err
		}
		return nil, err
	}

	snap := r.corroboration
	members := r.pool.VotingMembers()
	basis := len(members)
	encoded := make([]byte, 2+hex.EncodedLen(len(rawTx)))
	encoded[0], encoded[1] = '0', 'x'
	hex.Encode(encoded[2:], rawTx)
	params := []any{string(encoded)}
	scope.Close()

	var emissions []pool.Emission
	var collectErr error
	if snap.Mode == rpc.CorroborationForwarded {
		emissions, collectErr = r.pool.Forward(ctx, methods.MethodSendRawTransaction, params, pool.CollectOptions{
			Sources: members, Timeout: r.collectTimeout, ResponseLimit: limits.ResponseLimit, IdentityResponseLimit: limits.IdentityResponseLimit,
		})
	} else {
		emissions, collectErr = r.pool.Broadcast(ctx, methods.MethodSendRawTransaction, params,
			pool.WithBroadcastTimeout(r.collectTimeout), pool.WithBroadcastSources(members),
			pool.WithBroadcastLimits(limits.ResponseLimit, limits.IdentityResponseLimit))
	}

	// Sending has finished and joined every producer. Cancellation cannot erase
	// formed propagation facts; only this bounded, network-free phase ignores
	// cancellation while borrowing D from the original live A.
	processingCtx := ctx
	if reservation != nil {
		processingCtx = context.WithoutCancel(ctx)
	}
	scope, err = adjudication.BeginProcessing(processingCtx, r.processing)
	if err != nil {
		panic(err) // a live broadcast must retain its fact-delivery ownership
	}
	defer scope.Close()
	answers := make([]rpc.SourceAnswer, 0, len(emissions))
	var faults []error
	if collectErr != nil {
		if reservation != nil {
			// Joining retains an arbitrary cause without calling its Error here.
			faults = append(faults, errors.Join(errors.New("collect"), collectErr))
		} else {
			faults = append(faults, fmt.Errorf("collect: %w", collectErr))
		}
	}
	sourceCapture := sourcecapture.FromContext(ctx)
	for i := range emissions {
		emission := &emissions[i]
		source := emission.Src.Ref()
		if sourceCapture != nil {
			errText := ""
			if err := scope.Outside(func() error {
				// Err itself may consult arbitrary error hooks.
				if cause := emission.Response.Err(); cause != nil {
					errText = cause.Error()
				}
				return nil
			}); err != nil {
				panic(err)
			}
			if reservation != nil {
				errText = boundedWriteEvidenceText(errText)
			}
			sourceCapture.Record("broadcast", methods.MethodSendRawTransaction, source, emission.Response.Answer.Result, errText)
		}
		answer, interpretErr := broadcast.InterpretSendRawTransactionWithScope(source, &emission.Response, scope)
		if interpretErr != nil {
			panic(interpretErr) // WithoutCancel re-entry must remain available
		}
		answer.Attempted = emission.Attempted
		if !emission.Attempted {
			answer.Relation = rpc.VerdictAbsent
		}

		answers = append(answers, answer)
	}
	if sourceCapture != nil && collectErr != nil {
		var errText string
		if err := scope.Outside(func() error { errText = collectErr.Error(); return nil }); err != nil {
			panic(err)
		}
		if reservation != nil {
			errText = boundedWriteEvidenceText(errText)
		}
		sourceCapture.Record("broadcast", methods.MethodSendRawTransaction, rpc.SourceRef{}, nil, errText)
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
	decision, err := broadcast.ResolveWriteBroadcastWithScope(basis, snap, hash, answers, faults, scope)
	if collectErr != nil && decision.Adjudication.Reason == rpc.ReasonUnassessed {
		if reservation != nil {
			return &decision, errors.Join(errors.New("write broadcast"), collectErr)
		}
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

// TransactionObservation carries non-authorizing per-round lifetime metadata.
type TransactionObservation struct {
	Broadcast            *MemoryObservation
	ReceiptBytes         uint64
	Incomplete, Overflow bool
}

// BroadcastAndWait submits once, then polls the shared receipt read under
// the receipt deadline. It returns both phases' evidence.
func (r *Runtime) BroadcastAndWait(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, *rpc.WriteDecision, *ReceiptWait, error) {
	return r.broadcastAndWait(ctx, rawTx, timeout, nil)
}

// BroadcastAndWaitObserved shares the ordinary execution pipeline and adds
// only lifetimes for the broadcast and each actual polling round.
func (r *Runtime) BroadcastAndWaitObserved(ctx context.Context, rawTx []byte, timeout *time.Duration, observation *TransactionObservation) (*ethapi.Receipt, *rpc.WriteDecision, *ReceiptWait, error) {
	return r.broadcastAndWait(ctx, rawTx, timeout, observation)
}

func (r *Runtime) broadcastAndWait(ctx context.Context, rawTx []byte, timeout *time.Duration, observation *TransactionObservation) (*ethapi.Receipt, *rpc.WriteDecision, *ReceiptWait, error) {
	observation = r.transactionObservation(observation)
	if observation != nil {
		defer observation.Broadcast.Release()
	}
	if timeout != nil && *timeout < 0 {
		return nil, nil, nil, fmt.Errorf("%w: negative receipt timeout", rpc.ErrInvalidRequest)
	}
	decision, err := r.Broadcast(ctx, rawTx, nil)
	rawTx = nil //nolint:ineffassign,wastedassign // Drop the broadcast payload before releasing its observation and waiting for receipts.
	if observation != nil {
		observation.Broadcast.Release()
	}
	if err != nil {
		return nil, decision, nil, err
	}
	receipt, wait, err := r.waitForReceipt(ctx, decision, timeout, nil, observation)
	return receipt, decision, wait, err
}

// WaitForReceipt follows the one completed broadcast of the same Sync root.
// The root proves execution authority; the decision supplies business facts.
// Ordinary BroadcastAndWait uses this same polling implementation with nil.
func (r *Runtime) WaitForReceipt(ctx context.Context, decision *rpc.WriteDecision, timeout *time.Duration, root *CallReservation) (*ethapi.Receipt, *ReceiptWait, error) {
	return r.waitForReceipt(ctx, decision, timeout, root, nil)
}

func (r *Runtime) waitForReceipt(ctx context.Context, decision *rpc.WriteDecision, timeout *time.Duration, root *CallReservation, observation *TransactionObservation) (*ethapi.Receipt, *ReceiptWait, error) {
	if err := r.beginTransactionWait(root); err != nil {
		return nil, nil, err
	}
	if decision == nil || decision.Status != rpc.WriteAccepted || decision.Hash == "" {
		return nil, nil, fmt.Errorf("%w: transaction was not accepted for synchronous receipt", rpc.ErrNoValidResponse)
	}
	if timeout != nil && *timeout < 0 {
		return nil, nil, fmt.Errorf("%w: negative receipt timeout", rpc.ErrInvalidRequest)
	}
	effectiveTimeout := defaultTransactionReceiptTimeout
	if timeout != nil && *timeout > 0 {
		effectiveTimeout = *timeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, effectiveTimeout)
	defer cancel()
	hash := ethapi.Hash(decision.Hash)
	// The fixed retained shell also has a processing owner before the first
	// round. No A is reacquired merely to allocate or deliver this state.
	release, err := root.AcquireProcessing(context.WithoutCancel(ctx))
	if err != nil {
		return nil, nil, err
	}
	wait := &ReceiptWait{}
	release()
	var sequence uint64
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := waitCtx.Err(); err != nil {
			return nil, wait, err
		}
		sequence++
		receipt, receiptErr := r.pollReceiptRoundObserved(waitCtx, hash, root, sequence, wait, observation)
		if receiptErr == nil {
			return receipt, wait, nil
		}
		if !errors.Is(receiptErr, rpc.ErrNotFound) && !errors.Is(receiptErr, rpc.ErrConflict) && !errors.Is(receiptErr, rpc.ErrInsufficientSupport) && !errors.Is(receiptErr, rpc.ErrGuaranteeNotMet) {
			return nil, wait, receiptErr
		}
		select {
		case <-waitCtx.Done():
			return nil, wait, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

// A fresh token owns each complete read. Its callback transfers the output to
// the preexisting R before the session can refund this generation's A.
func (r *Runtime) pollReceiptRoundObserved(ctx context.Context, hash ethapi.Hash, root *CallReservation, sequence uint64, wait *ReceiptWait, observation *TransactionObservation) (*ethapi.Receipt, error) {
	var receipt *ethapi.Receipt
	var receiptErr error
	callbackStarted := false
	rejection, admissionErr := root.WithTransactionRound(ctx, CallEntryNativeRead, func(child *CallReservation) {
		callbackStarted = true
		if observation != nil {
			round := r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: observation.ReceiptBytes, Incomplete: observation.Incomplete, Overflow: observation.Overflow})
			defer round.Release()
		}
		var decision *rpc.Decision
		if child != nil {
			release, err := child.AcquireProcessing(ctx)
			if err != nil {
				receiptErr = err
				retainReceiptRejection(ctx, child, wait, sequence, r.callRejection(err), err)
				return
			}
			d, err := func() (rpc.Decision, error) {
				defer release()
				return child.CheckInput(methods.MethodGetTransactionReceipt, []any{hash})
			}()
			if err != nil {
				receiptErr = err
				retainReceiptRejection(ctx, child, wait, sequence, d, err)
				return
			}
		}
		receipt, decision, receiptErr = r.TransactionReceipt(ctx, hash, child)
		retainReceiptAttempt(ctx, child, wait, sequence, decision, receiptErr)
	})
	if admissionErr != nil {
		if !callbackStarted {
			// Only fixed rejection facts exist. Their retained decision shell
			// is allocated with the new attempt under the original root R/D.
			retainReceiptRejection(ctx, root, wait, sequence, rejection, admissionErr)
		}
		return nil, admissionErr
	}
	return receipt, receiptErr
}

func retainReceiptAttempt(ctx context.Context, owner *CallReservation, wait *ReceiptWait, sequence uint64, decision *rpc.Decision, err error) {
	release, processingErr := owner.AcquireProcessing(context.WithoutCancel(ctx))
	if processingErr != nil {
		panic(processingErr) // live round/root ownership must survive cancellation
	}
	defer release()
	setReceiptAttempt(wait, sequence, decision, err)
}

func retainReceiptRejection(ctx context.Context, owner *CallReservation, wait *ReceiptWait, sequence uint64, decision rpc.Decision, err error) {
	release, processingErr := owner.AcquireProcessing(context.WithoutCancel(ctx))
	if processingErr != nil {
		panic(processingErr)
	}
	defer release()
	retained := decision
	setReceiptAttempt(wait, sequence, &retained, err)
}

// The caller holds the live round A/D or root R/D for these retained shells.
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

// The current wire envelope, fixed method, params quotes/0x and the largest
// uint64 request ID take 93 bytes before the hex payload. Reserve 96, with an
// actual max-ID wire test keeping this bound tied to the production encoder.
const writeRequestOverhead = 96

func writeRawLimit(l adjudication.RequestLimits) (uint64, error) {
	if err := l.Validate(); err != nil {
		return 0, err
	}
	if l.MaxBytes < writeRequestOverhead+2 || l.MaxItems < 1 {
		return 0, fmt.Errorf("runtime: broadcast requires room for one signed transaction and its envelope: %w", rpc.ErrInvalidRequest)
	}
	return uint64(l.MaxBytes-writeRequestOverhead) / 2, nil
}

func checkWriteInput(raw []byte, l adjudication.RequestLimits) error {
	limit, err := writeRawLimit(l)
	if err != nil {
		return err
	}
	if uint64(len(raw)) > limit {
		return fmt.Errorf("runtime: signed transaction exceeds the reserved wire request: %w", rpc.ErrMemoryBudget)
	}
	if len(raw) == 0 {
		return fmt.Errorf("%w: empty raw transaction", rpc.ErrInvalidRequest)
	}
	return nil
}

// writeMinimumBytes screens the complete declared Heavy amount. It includes
// RLP/native list amplification (including malformed wide lists), signature
// and hash encodings, request copies, both bounded readers, and overlapping
// response, interpreted rejection, decision and capture copies. Optional
// evidence is charged separately to E; configured source strings belong to B.
// The 256/12 coefficients, 64KiB and factor two are experimental allowances,
// not a heap, garbage or RSS bound. The declaration is never enlarged here.
func writeMinimumBytes(l read.ReceiveLimits, members int) (uint64, error) {
	t, err := writeRawLimit(l.Request)
	if err != nil {
		return 0, err
	}
	if members <= 0 || l.ResponseLimit <= 0 || l.IdentityResponseLimit <= 0 {
		return 0, fmt.Errorf("runtime: broadcast requires positive fleet and receive bounds: %w", rpc.ErrInvalidRequest)
	}
	var overflow bool
	add := func(a, b uint64) uint64 {
		if b > math.MaxUint64-a {
			overflow = true
			return 0
		}
		return a + b
	}
	mul := func(a, b uint64) uint64 {
		if b != 0 && a > math.MaxUint64/b {
			overflow = true
			return 0
		}
		return a * b
	}
	p, r, identity := uint64(l.Request.MaxBytes), uint64(l.ResponseLimit), uint64(l.IdentityResponseLimit)
	preparation := add(add(mul(256, t), mul(8, p)), 64<<10)
	metadata := uint64(unsafe.Sizeof(pool.Emission{})) + 4*uint64(unsafe.Sizeof(rpc.SourceAnswer{})) +
		4*uint64(unsafe.Sizeof(rpc.RPCError{})) + 4*uint64(unsafe.Sizeof(rpc.CandidateGroup{})) +
		8*uint64(unsafe.Sizeof(rpc.SourceRef{})) + 256
	perMember := add(mul(4, p), add(mul(3, add(r, 1)), mul(3, add(identity, 1))))
	perMember = add(perMember, add(mul(12, add(r, identity)), metadata))
	minimum := mul(2, add(add(preparation, mul(uint64(members), perMember)), 2*uint64(unsafe.Sizeof(rpc.WriteDecision{}))))
	if overflow {
		return 0, fmt.Errorf("runtime: broadcast minimum overflows: %w", rpc.ErrInvalidRequest)
	}
	return minimum, nil
}

func (r *Runtime) writeRejection(err error) *rpc.WriteDecision {
	return &rpc.WriteDecision{Status: rpc.WriteUnknown, Adjudication: r.callRejection(err).Adjudication}
}
