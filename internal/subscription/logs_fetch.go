package subscription

import (
	"context"
	"encoding/json"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/sources/transport"
)

// Logs fetching proves one supplier against the committed header. Ordinary
// and controlled suppliers use the same proof and publish retained ownership.

type logsFetchResult struct {
	logs     []ethapi.Log
	err      error
	reason   ContentReason
	release  func()
	supplier ObjectSupplier
}

func (s *LogsSubscription) fetchBlock(head *protocol.Header, headerOwnership *contentOwnership, node AnchorNode) ([]ethapi.Log, ObjectSupplier, []func(), error) {
	ctx, cancel := s.recoveryContext(s.policy.RecoveryTimeout)
	defer cancel()
	var holds []func()
	for attempt := uint64(1); ; attempt++ {
		group, stop := context.WithCancel(ctx)
		results := make(chan logsFetchResult)
		next, active := 0, 0
		for next < len(s.sources) || active > 0 {
			var slot chan struct{}
			if next < len(s.sources) {
				slot = s.slots
			}
			select {
			case slot <- struct{}{}:
				source := s.sources[next]
				request, err := s.beginRequest(group, source, node, attempt, ContentLogProof)
				if err != nil {
					<-s.slots
					stop()
					return nil, ObjectSupplier{}, holds, err
				}
				next++
				active++
				headerOwnership.add()
				go func() {
					defer s.wg.Done()
					defer headerOwnership.drop()
					defer func() { <-s.slots }()
					result := s.fetchSupplier(group, source, head, request.supplier)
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
				if fatalContentError(result.err) {
					stop()
					return nil, ObjectSupplier{}, holds, result.err
				}
				if err := ctx.Err(); err != nil {
					if result.release != nil {
						result.release()
					}
					stop()
					return nil, ObjectSupplier{}, holds, err
				}
				if result.err == nil {
					if err := s.completeProof(stop); err != nil {
						result.release()
						return nil, ObjectSupplier{}, holds, err
					}
					holds = append(holds, result.release)
					return result.logs, result.supplier, holds, nil
				}
			case <-ctx.Done():
				stop()
				return nil, ObjectSupplier{}, holds, ctx.Err()
			}
		}
		stop()
		if s.policy.RetryDelay == 0 || (s.policy.MaxRecoveryAttempts > 0 && attempt >= s.policy.MaxRecoveryAttempts) {
			return nil, ObjectSupplier{}, holds, ErrRecoveryExhausted
		}
		if !waitSubscriptionRetry(ctx.Done(), ctx, s.policy.RetryDelay) {
			return nil, ObjectSupplier{}, holds, ctx.Err()
		}
	}
}

func (s *LogsSubscription) fetchSupplier(ctx context.Context, source Source, head *protocol.Header, supplier ObjectSupplier) (out logsFetchResult) {
	out.supplier = supplier
	if err := s.head.epochs.Accept(supplier.Epoch); err != nil {
		out.err = err
		out.reason = ContentStaleEpoch
		return
	}
	defer func() {
		// A reconnect cannot turn a local budget refusal into a retryable
		// supplier failure.
		if err := s.head.epochs.Accept(supplier.Epoch); err != nil && !fatalContentError(out.err) && (out.err == nil || out.reason != ContentInvalid) {
			out.err = err
			out.reason = ContentStaleEpoch
		}
		if out.err != nil {
			if out.release != nil {
				out.release()
				out.release = nil
			}
			out.logs = nil
		}
	}()
	out.reason = ContentRequestFailure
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
		if err := ctx.Err(); err != nil && out.err == nil {
			out.err = err
		}
		out.reason = contentReason(out.err, out.reason)
	}()
	call := func(ctx context.Context, method string, args []any) (json.RawMessage, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fetchRelease, err := s.hooks.acquireFetch(ctx)
		if err != nil {
			return nil, err
		}
		response := source.Call(ctx, method, args...)
		_, err = s.receiveResponse(ctx, supplier.Epoch, &response)
		fetchRelease()
		if err != nil {
			return nil, err
		}
		raw := response.Answer.Result
		if uint64(len(raw)) > s.policy.MaxResponseBytes {
			out.reason = ContentResponseTooLarge
			return nil, transport.ErrBodyTooLarge
		}
		return raw, nil
	}
	raw, err := call(ctx, "eth_getBlockByHash", []any{head.Hash().Hex(), true})
	if err != nil {
		out.err = err
		return
	}
	out.reason = ContentInvalid
	decodeRelease, err := s.hooks.acquireDecode(ctx)
	if err != nil {
		out.err = err
		return
	}
	txs, err := verifyBlockTransactions(ctx, head, raw, call)
	decodeRelease()
	if err != nil {
		out.err = err
		return
	}
	out.reason = ContentRequestFailure
	raw, err = call(ctx, "eth_getBlockReceipts", []any{head.Hash().Hex()})
	if err != nil {
		out.err = err
		return
	}
	out.reason = ContentInvalid
	decodeRelease, err = s.hooks.acquireDecode(ctx)
	if err != nil {
		out.err = err
		return
	}
	all, err := proveBlockLogs(head, txs, raw)
	decodeRelease()
	if err != nil {
		out.err = err
		return
	}
	// The proof handed us the only copy. Compact it before the exact-size
	// transfer so a sparse match doesn't allocate a second full block.
	matched := all[:0]
	for _, entry := range all {
		if s.filter.matches(entry) {
			matched = append(matched, entry)
		}
	}
	// Copy the selected slice so unmatched entries do not remain retained.
	out.logs = append(make([]ethapi.Log, 0, len(matched)), matched...)
	out.release, out.err = s.budget.Reserve(logsContentBytes(out.logs) + uint64(len(out.supplier.Epoch.SourceID)))
	if out.err == nil {
		out.reason = ContentVerified
	}
	return
}

func logsContentBytes(logs []ethapi.Log) uint64 {
	n := uint64(cap(logs)) * uint64(unsafe.Sizeof(ethapi.Log{}))
	for _, entry := range logs {
		n += 256 + uint64(len(*entry.Address)+len(*entry.Data)+len(entry.TransactionHash)+len(*entry.BlockHash)+len(*entry.BlockNumber)+len(*entry.BlockTimestamp)+len(*entry.TransactionIndex)+len(*entry.LogIndex)) + uint64(cap(*entry.Topics))*uint64(unsafe.Sizeof(ethapi.Hash("")))
		for _, topic := range *entry.Topics {
			n += uint64(len(topic))
		}
	}
	return n
}
