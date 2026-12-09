package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	objectreceipt "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Receipt fetching first proves transactions, then collects and adjudicates
// same-block receipt answers. Ordinary and controlled suppliers retain the
// same source facts; candidates remain owned until selection and typed delivery.

type transactionContentResult struct {
	txs      protocol.Transactions
	supplier ObjectSupplier
	hold     *contentOwnership
	err      error
	reason   ContentReason
}

func (s *ReceiptsSubscription) fetchTransactions(ctx context.Context, head *protocol.Header, headerHold *contentOwnership, node AnchorNode) (protocol.Transactions, ObjectSupplier, *contentOwnership, error) {
	for attempt := uint64(1); ; attempt++ {
		group, stop := context.WithCancel(ctx)
		results := make(chan transactionContentResult)
		next, active := 0, 0
		for next < len(s.sources) || active > 0 {
			var slot chan struct{}
			if next < len(s.sources) {
				slot = s.slots
			}
			select {
			case slot <- struct{}{}:
				source := s.sources[next]
				request, err := s.beginRequest(group, source, node, attempt, ContentTransactions)
				if err != nil {
					<-s.slots
					stop()
					return nil, ObjectSupplier{}, nil, err
				}
				next++
				active++
				headerHold.add()
				go func() {
					defer s.wg.Done()
					defer headerHold.drop()
					defer func() { <-s.slots }()
					result := s.fetchTransactionSupplier(group, source, head, request.supplier)
					s.completeRequest(request, result.reason)
					select {
					case results <- result:
					case <-group.Done():
						if result.hold != nil {
							result.hold.drop()
						}
					}
				}()
			case result := <-results:
				active--
				if ctx.Err() != nil && !committedResource(result.err) {
					if result.hold != nil {
						result.hold.drop()
					}
					stop()
					return nil, ObjectSupplier{}, nil, ctx.Err()
				}
				if result.err == nil {
					stop()
					return result.txs, result.supplier, result.hold, nil
				}
				if fatalContentError(result.err) {
					stop()
					return nil, ObjectSupplier{}, nil, result.err
				}
			case <-ctx.Done():
				stop()
				return nil, ObjectSupplier{}, nil, ctx.Err()
			}
		}
		stop()
		if err := s.retry(ctx, attempt); err != nil {
			return nil, ObjectSupplier{}, nil, err
		}
	}
}

func (s *ReceiptsSubscription) retry(ctx context.Context, attempt uint64) error {
	if s.policy.RetryDelay == 0 || (s.policy.MaxRecoveryAttempts > 0 && attempt >= s.policy.MaxRecoveryAttempts) {
		return ErrRecoveryExhausted
	}
	if !waitSubscriptionRetry(ctx.Done(), ctx, s.policy.RetryDelay) {
		return ctx.Err()
	}
	return nil
}

func (s *ReceiptsSubscription) fetchTransactionSupplier(ctx context.Context, source Source, head *protocol.Header, supplier ObjectSupplier) (out transactionContentResult) {
	activity := s.observation.activity()
	defer releaseObservation(activity)
	if s.rounds != nil {
		return s.fetchControlledTransactionSupplier(ctx, source, head, supplier)
	}
	out.supplier, out.reason = supplier, ContentRequestFailure
	if err := s.head.epochs.Accept(supplier.Epoch); err != nil {
		out.err, out.reason = err, ContentStaleEpoch
		return
	}
	defer func() {
		if err := s.head.epochs.Accept(supplier.Epoch); err != nil && !fatalContentError(out.err) && (out.err == nil || out.reason != ContentInvalid) {
			out.err = err
			out.reason = ContentStaleEpoch
		}
		if out.err != nil {
			if out.hold != nil {
				out.hold.drop()
				out.hold = nil
			}
			out.txs = nil
		}
	}()
	workspace, err := s.budget.Reserve(s.policy.MaxResponseBytes*subscriptionWorkMultiplier + subscriptionWorkFixedBytes)
	if err != nil {
		out.err = err
		return
	}
	defer workspace()
	if s.policy.RequestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.policy.RequestTimeout)
		defer cancel()
	}
	defer func() {
		if ctx.Err() != nil && out.err == nil {
			out.err = ctx.Err()
		}
		out.reason = contentReason(out.err, out.reason)
	}()
	unary, ok := source.(subscriptionResponseSource)
	if !ok {
		out.err = errors.New("ethguard: receipts supplier has no response calls")
		return
	}
	call := func(ctx context.Context, method string, args []any) (json.RawMessage, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response := unary.Call(ctx, method, args...)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := response.Err(); err != nil {
			return nil, err
		}
		if uint64(len(response.Answer.Result)) > s.policy.MaxResponseBytes {
			return nil, transport.ErrBodyTooLarge
		}
		return response.Answer.Result, nil
	}
	raw, err := call(ctx, "eth_getBlockByHash", []any{head.Hash().Hex(), true})
	if err != nil {
		out.err = err
		return
	}
	out.reason = ContentInvalid
	out.txs, out.err = verifyBlockTransactions(ctx, head, raw, call)
	if out.err != nil {
		return
	}
	// The decoded transaction list is immutable and shared with every receipts
	// verifier. Its lease outlives cancellation until all actual workers exit.
	hold, err := s.budget.Reserve(uint64(len(raw))*subscriptionRetainedMultiplier + 16384)
	if err != nil {
		out.err = err
		return
	}
	out.hold = &contentOwnership{refs: 1, release: hold}
	out.reason = ContentVerified
	return
}

func (s *ReceiptsSubscription) fetchControlledTransactionSupplier(parent context.Context, source Source, head *protocol.Header, supplier ObjectSupplier) (out transactionContentResult) {
	out.supplier, out.reason = supplier, ContentRequestFailure
	ctx, cancel := contentRequestContext(parent, s.policy.RequestTimeout)
	defer cancel()
	defer func() {
		out.err = s.commitResourceFailure(parent, ctx, out.err)
		if err := s.head.epochs.Accept(supplier.Epoch); err != nil && !fatalContentError(out.err) && (out.err == nil || out.reason != ContentInvalid) {
			out.err, out.reason = err, ContentStaleEpoch
		}
		if out.err == nil {
			out.err = ctx.Err()
		}
		out.reason = contentReason(out.err, out.reason)
		if out.err != nil {
			if out.hold != nil {
				out.hold.drop()
				out.hold = nil
			}
			out.txs = nil
		}
	}()
	if err := s.head.epochs.Accept(supplier.Epoch); err != nil {
		out.err, out.reason = err, ContentStaleEpoch
		return
	}
	out.txs, out.hold, out.err = s.fetchControlledBlockTransactions(parent, ctx, source, head, &out.reason)
	if out.err == nil {
		out.reason = ContentVerified
	}
	return
}

func (s *ReceiptsSubscription) prepareReceiptSelection(ctx context.Context, head *protocol.Header, txs protocol.Transactions) ([]int, func(), error) {
	work, err := s.beginWork(ctx, ctx, s.rounds.resolve)
	if err != nil {
		return nil, nil, err
	}
	defer work.close()
	if err := work.processing(); err != nil {
		return nil, nil, err
	}
	if uint64(len(txs)) > (math.MaxUint64-256)/uint64(unsafe.Sizeof(int(0))) {
		return nil, nil, ErrMemoryBudget
	}
	held, err := s.reserveContent(ctx, ctx, uint64(len(txs))*uint64(unsafe.Sizeof(int(0)))+256)
	if err != nil {
		return nil, nil, err
	}
	indices := s.filter.indices(txs)
	if len(txs) == 0 {
		if _, err := objectreceipt.VerifyBlockCommitment(head, txs, json.RawMessage(`[]`)); err != nil {
			held()
			return nil, nil, err
		}
	}
	return indices, held, nil
}

var errReceiptNotRequested = errors.New("ethguard: receipt member not requested")

var errReceiptUnfinished = errors.New("ethguard: receipt request unfinished at decision")

type receiptContentResult struct {
	index       int
	observation rpc.Observation
	canonical   adjudication.CanonicalResult
	supplier    ObjectSupplier
	release     func()
	err         error
	reason      ContentReason
}

func (s *ReceiptsSubscription) fetchReceipts(ctx context.Context, head *protocol.Header, headerHold *contentOwnership, txs protocol.Transactions, txHold *contentOwnership, indices []int, node AnchorNode) ([]ethapi.Receipt, ReceiptSupport, func(), error) {
	for attempt := uint64(1); ; attempt++ {
		values, support, hold, err := s.receiptAttempt(ctx, head, headerHold, txs, txHold, indices, node, attempt)
		if err == nil {
			return values, support, hold, nil
		}
		if fatalContentError(err) || ctx.Err() != nil {
			return nil, ReceiptSupport{}, nil, err
		}
		if retryErr := s.retry(ctx, attempt); retryErr != nil {
			return nil, ReceiptSupport{}, nil, errors.Join(retryErr, err)
		}
	}
}

func (s *ReceiptsSubscription) receiptAttempt(ctx context.Context, head *protocol.Header, headerHold *contentOwnership, txs protocol.Transactions, txHold *contentOwnership, indices []int, node AnchorNode, attempt uint64) ([]ethapi.Receipt, ReceiptSupport, func(), error) {
	activity := s.observation.activity()
	defer releaseObservation(activity)
	group, stop := context.WithCancel(ctx)
	defer stop()
	// Fixed slots include failures and members never scheduled before Q. Raw
	// answers and canonical/resolver copies remain charged until this attempt ends.
	fixed, err := s.reserveContent(ctx, ctx, uint64(len(s.sources))*2048+1024)
	if err != nil {
		return nil, ReceiptSupport{}, nil, err
	}
	defer fixed()
	answers := make([]receiptContentResult, len(s.sources))
	for i, source := range s.sources {
		answers[i].observation = rpc.Observation{Source: rpc.SourceRef{ID: source.ID()}, Response: rpc.Response{Exchange: rpc.Exchange{Cause: errReceiptNotRequested}}}
	}
	defer func() {
		for i := range answers {
			if answers[i].release != nil {
				answers[i].release()
			}
		}
	}()
	results := make(chan receiptContentResult)
	next, active, valid := 0, 0, 0
	var lastErr error = ErrRecoveryExhausted
	for next < len(s.sources) || active > 0 {
		var slot chan struct{}
		if next < len(s.sources) {
			slot = s.slots
		}
		select {
		case slot <- struct{}{}:
			index := next
			source := s.sources[index]
			request, err := s.beginRequest(group, source, node, attempt, ContentReceipts)
			if err != nil {
				<-s.slots
				return nil, ReceiptSupport{}, nil, err
			}
			next++
			active++
			headerHold.add()
			txHold.add()
			answers[index].observation.Attempted = true
			answers[index].observation.Response.Exchange.Cause = errReceiptUnfinished
			go func() {
				defer s.wg.Done()
				defer headerHold.drop()
				defer txHold.drop()
				defer func() { <-s.slots }()
				result := s.fetchReceiptSupplier(group, source, head, txs, indices, request.supplier)
				result.index = index
				s.completeRequest(request, result.reason)
				select {
				case results <- result:
				case <-group.Done():
					if result.release != nil {
						result.release()
					}
				}
			}()
		case result := <-results:
			active--
			answers[result.index] = result
			if ctx.Err() != nil && !committedResource(result.err) {
				return nil, ReceiptSupport{}, nil, ctx.Err()
			}
			if fatalContentError(result.err) {
				return nil, ReceiptSupport{}, nil, result.err
			}
			if result.err == nil {
				valid++
			}
			if valid < s.rule.Required(len(answers)) {
				continue
			}
			values, support, hold, resolveErr := s.resolveReceiptAnswers(ctx, answers, attempt)
			if resolveErr != nil {
				if fatalContentError(resolveErr) || ctx.Err() != nil {
					return nil, ReceiptSupport{}, nil, resolveErr
				}
				lastErr = resolveErr
				continue
			}
			stop()
			return values, support, hold, nil
		case <-ctx.Done():
			return nil, ReceiptSupport{}, nil, ctx.Err()
		}
	}
	return nil, ReceiptSupport{}, nil, lastErr
}

func (s *ReceiptsSubscription) fetchReceiptSupplier(ctx context.Context, source Source, head *protocol.Header, txs protocol.Transactions, indices []int, supplier ObjectSupplier) (out receiptContentResult) {
	activity := s.observation.activity()
	defer releaseObservation(activity)
	if s.rounds != nil {
		return s.fetchControlledReceiptSupplier(ctx, source, head, txs, indices, supplier)
	}
	out.supplier, out.reason = supplier, ContentRequestFailure
	out.observation = rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: source.ID()}, Response: rpc.Response{Exchange: rpc.Exchange{Cause: errReceiptNotRequested}}}
	// Local failures before transport keep a truthful not-started response.
	defer func() {
		if err := s.head.epochs.Accept(supplier.Epoch); err != nil && !fatalContentError(out.err) && (out.err == nil || out.reason != ContentInvalid) {
			out.err, out.reason = err, ContentStaleEpoch
		}
		if out.err != nil {
			out.canonical = adjudication.CanonicalResult{}
			if out.observation.Response.Answer.Kind == rpc.AnswerResult && out.observation.Response.Err() == nil {
				state := rpc.InterpretationUnassessed
				if out.reason == ContentInvalid {
					state = rpc.InterpretationRejected
				}
				out.observation.Response.Answer.Interpretation = rpc.Interpretation{State: state, Cause: out.err}
			} else if out.observation.Response.Answer.Kind == rpc.AnswerUnassessed && errors.Is(out.observation.Response.Exchange.Cause, errReceiptNotRequested) {
				out.observation.Response.Exchange.Cause = out.err
			}
		}
	}()
	if err := s.head.epochs.Accept(supplier.Epoch); err != nil {
		out.err, out.reason = err, ContentStaleEpoch
		return
	}
	workspace, err := s.budget.Reserve(s.policy.MaxResponseBytes*subscriptionWorkMultiplier + subscriptionWorkFixedBytes)
	if err != nil {
		out.err = err
		return
	}
	defer workspace()
	if s.policy.RequestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.policy.RequestTimeout)
		defer cancel()
	}
	defer func() {
		if ctx.Err() != nil && out.err == nil {
			out.err = ctx.Err()
		}
		out.reason = contentReason(out.err, out.reason)
	}()
	unary, ok := source.(subscriptionResponseSource)
	if !ok {
		out.err = errors.New("ethguard: receipts supplier has no response calls")
		return
	}
	if err := ctx.Err(); err != nil {
		out.err = err
		return
	}
	out.observation.Response = unary.Call(ctx, "eth_getBlockReceipts", head.Hash().Hex())
	rawBytes := uint64(len(out.observation.Response.Answer.Result))
	if body := out.observation.Response.Answer.RPCError; body != nil {
		rawBytes += uint64(len(body.Message) + len(body.Data))
	}
	// This allowance covers retained raw/canonical candidates and the resolver's
	// bounded copies. Oversized responses remain failures, inside the denominator.
	if rawBytes > (^uint64(0)-4096)/subscriptionRetainedMultiplier {
		out.err = ErrMemoryBudget
		out.observation = rpc.Observation{}
		return
	}
	out.release, out.err = s.budget.Reserve(rawBytes*subscriptionRetainedMultiplier + 4096)
	if out.err != nil {
		// This fatal local failure never reaches the resolver. Drop the borrowed
		// payload before the workspace lease ends; no unowned raw answer crosses
		// the worker handoff, and no substitute wire facts are manufactured.
		out.observation = rpc.Observation{}
		return
	}
	if err := out.observation.Response.Err(); err != nil {
		out.err = err
		return
	}
	if rawBytes > s.policy.MaxResponseBytes {
		out.err = transport.ErrBodyTooLarge
		return
	}
	if err := ctx.Err(); err != nil {
		out.err = err
		return
	}
	out.reason = ContentInvalid
	canonical, err := proveSelectedReceipts(head, txs, indices, out.observation.Response.Answer.Result)
	if err != nil {
		out.err = err
		return
	}
	out.canonical, out.err = adjudication.NewCanonicalResultOwned(canonical, nil)
	if out.err == nil {
		out.reason = ContentVerified
	}
	return
}

func (s *ReceiptsSubscription) fetchControlledReceiptSupplier(parent context.Context, source Source, head *protocol.Header, txs protocol.Transactions, indices []int, supplier ObjectSupplier) (out receiptContentResult) {
	out.supplier, out.reason = supplier, ContentRequestFailure
	out.observation = rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: source.ID()}, Response: rpc.Response{Exchange: rpc.Exchange{Cause: errReceiptNotRequested}}}
	ctx, cancel := contentRequestContext(parent, s.policy.RequestTimeout)
	defer cancel()
	defer func() {
		out.err = s.commitResourceFailure(parent, ctx, out.err)
		if err := s.head.epochs.Accept(supplier.Epoch); err != nil && !fatalContentError(out.err) && (out.err == nil || out.reason != ContentInvalid) {
			out.err, out.reason = err, ContentStaleEpoch
		}
		if out.err == nil {
			out.err = ctx.Err()
		}
		out.reason = contentReason(out.err, out.reason)
		if out.err != nil {
			out.canonical = adjudication.CanonicalResult{}
			if out.release == nil {
				out.observation = rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: source.ID()}, Response: rpc.Response{Exchange: rpc.Exchange{Cause: out.err}}}
			} else if out.observation.Response.Answer.Kind == rpc.AnswerResult && out.observation.Response.Err() == nil {
				state := rpc.InterpretationUnassessed
				if out.reason == ContentInvalid {
					state = rpc.InterpretationRejected
				}
				out.observation.Response.Answer.Interpretation = rpc.Interpretation{State: state, Cause: out.err}
			}
		}
	}()
	if err := s.head.epochs.Accept(supplier.Epoch); err != nil {
		out.err, out.reason = err, ContentStaleEpoch
		return
	}
	work, err := s.beginWork(parent, ctx, s.rounds.fetch)
	if err != nil {
		out.err = err
		return
	}
	defer func() {
		if out.release == nil {
			out.observation.Response = rpc.Response{Exchange: rpc.Exchange{Cause: out.err}}
		}
		work.close()
	}()
	out.observation.Response = work.call(source, "eth_getBlockReceipts", head.Hash().Hex())
	rawBytes := uint64(len(out.observation.Response.Answer.Result))
	if body := out.observation.Response.Answer.RPCError; body != nil {
		rawBytes += uint64(len(body.Message) + len(body.Data))
	}
	if rawBytes > s.policy.MaxResponseBytes {
		out.err = transport.ErrBodyTooLarge
		return
	}
	if rawBytes > (math.MaxUint64-4096)/subscriptionRetainedMultiplier {
		out.err = ErrMemoryBudget
		return
	}
	// Keep wire facts even for a remote error. The complete envelope is already
	// bounded by the call; R owns every answer leaving this worker.
	out.release, out.err = s.reserveContent(parent, ctx, rawBytes*subscriptionRetainedMultiplier+4096)
	if out.err != nil {
		return
	}
	if out.err = out.observation.Response.Err(); out.err != nil {
		return
	}
	if out.err = work.processing(); out.err != nil {
		return
	}
	out.reason = ContentInvalid
	canonical, err := proveSelectedReceipts(head, txs, indices, out.observation.Response.Answer.Result)
	if err != nil {
		out.err = err
		return
	}
	if out.err = boundedCanonical(canonical, s.policy.MaxResponseBytes); out.err != nil {
		out.reason = ContentRequestFailure
		return
	}
	out.canonical, out.err = adjudication.NewCanonicalResultOwned(canonical, nil)
	if out.err == nil {
		out.reason = ContentVerified
	}
	return
}

func (s *ReceiptsSubscription) resolveReceiptAnswers(ctx context.Context, answers []receiptContentResult, attempt uint64) ([]ethapi.Receipt, ReceiptSupport, func(), error) {
	activity := s.observation.activity()
	defer releaseObservation(activity)
	var work *contentWork
	if s.rounds != nil {
		var err error
		work, err = s.beginWork(ctx, ctx, s.rounds.resolve)
		if err != nil {
			return nil, ReceiptSupport{}, nil, err
		}
		defer work.close()
		if err := work.processing(); err != nil {
			return nil, ReceiptSupport{}, nil, err
		}
	}
	canonical := make([]adjudication.CanonicalObservation, len(answers))
	for i, answer := range answers {
		var err error
		canonical[i], err = adjudication.NewCanonicalObservation(answer.observation, answer.canonical)
		if err != nil {
			return nil, ReceiptSupport{}, nil, err
		}
	}
	outcome, err := s.resolver.ResolveCanonicalCorroborated(s.rule, canonical)
	if err != nil {
		return nil, ReceiptSupport{}, nil, err
	}
	// Reserve support and the complete independent typed result before either
	// allocation. Existing candidate R remains until this function returns.
	hold, err := s.reserveContent(ctx, ctx, uint64(len(outcome.Decision.Value))*subscriptionRetainedMultiplier+uint64(len(outcome.Decision.Support))*256+4096)
	if err != nil {
		return nil, ReceiptSupport{}, nil, err
	}
	support := ReceiptSupport{Status: outcome.Decision.Status, Basis: len(answers), Required: outcome.Decision.Adjudication.Required, Attempt: attempt}
	for _, member := range outcome.Decision.Support {
		for _, answer := range answers {
			if answer.observation.Source.ID == member.ID {
				support.Suppliers = append(support.Suppliers, answer.supplier)
				if member == outcome.Decision.Representative {
					support.Representative = answer.supplier
				}
				break
			}
		}
	}
	values, err := decodeCommittedReceipts(outcome.Decision.Value)
	if err != nil {
		hold()
		return nil, ReceiptSupport{}, nil, fmt.Errorf("%w: %v", rpc.ErrInvalidCanonicalResult, err)
	}
	return values, support, hold, nil
}
