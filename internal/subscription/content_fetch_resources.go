package subscription

import (
	"context"
	"encoding/json"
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
	hold, err := s.reserveContent(ctx, ctx, uint64(len(outcome.Decision.Value))*64+uint64(len(outcome.Decision.Support))*256+4096)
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

func (s *LogsSubscription) fetchControlledSupplier(parent context.Context, source Source, head *protocol.Header, supplier ObjectSupplier) (out logsFetchResult) {
	out.supplier, out.reason = supplier, ContentRequestFailure
	ctx, cancel := contentRequestContext(parent, s.policy.RequestTimeout)
	defer cancel()
	defer func() {
		out.err = s.commitResourceFailure(parent, ctx, out.err)
		if err := s.head.epochs.Accept(supplier.Epoch); err != nil && !memoryFailure(out.err) && (out.err == nil || out.reason != ContentInvalid) {
			out.err, out.reason = err, ContentStaleEpoch
		}
		if out.err == nil {
			out.err = ctx.Err()
		}
		out.reason = contentReason(out.err, out.reason)
		if out.err != nil {
			if out.release != nil {
				out.release()
				out.release = nil
			}
			out.logs = nil
		}
	}()
	if err := s.head.epochs.Accept(supplier.Epoch); err != nil {
		out.err, out.reason = err, ContentStaleEpoch
		return
	}
	var txHold *contentOwnership
	var txs protocol.Transactions
	txs, txHold, out.err = s.controlledTransactions(parent, ctx, source, head, &out.reason)
	if out.err != nil {
		return
	}
	defer txHold.drop()
	// The complete transaction round has returned its A. Its retained product
	// now lives in this stream's R while the same timeout enters the next round.
	work, err := s.beginWork(parent, ctx, s.rounds.fetch)
	if err != nil {
		out.err = err
		return
	}
	defer work.close()
	response := work.call(source, "eth_getBlockReceipts", head.Hash().Hex())
	if out.err = response.Err(); out.err != nil {
		return
	}
	if uint64(len(response.Answer.Result)) > s.policy.MaxResponseBytes {
		out.err = transport.ErrBodyTooLarge
		return
	}
	if out.err = work.processing(); out.err != nil {
		return
	}
	out.reason = ContentInvalid
	all, err := proveBlockLogs(head, txs, response.Answer.Result)
	if err != nil {
		out.err = err
		return
	}
	matched := make([]ethapi.Log, 0, len(all))
	for _, entry := range all {
		if s.filter.matches(entry) {
			matched = append(matched, entry)
		}
	}
	// Acquire the independent event storage before copying selected entries.
	bytes := logsContentBytes(matched)
	if uint64(len(supplier.Epoch.SourceID)) > math.MaxUint64-bytes {
		out.err = ErrMemoryBudget
		return
	}
	out.release, out.err = s.reserveContent(parent, ctx, bytes+uint64(len(supplier.Epoch.SourceID)))
	if out.err != nil {
		return
	}
	out.logs = append(make([]ethapi.Log, 0, len(matched)), matched...)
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
	out.txs, out.hold, out.err = s.controlledTransactions(parent, ctx, source, head, &out.reason)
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
	if rawBytes > (math.MaxUint64-4096)/64 {
		out.err = ErrMemoryBudget
		return
	}
	// Keep wire facts even for a remote error. The complete envelope is already
	// bounded by the call; R owns every answer leaving this worker.
	out.release, out.err = s.reserveContent(parent, ctx, rawBytes*64+4096)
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
	out.canonical, out.err = adjudication.NewCanonicalResult(canonical, nil)
	if out.err == nil {
		out.reason = ContentVerified
	}
	return
}
