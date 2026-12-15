package ethadapter

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/codermaybe/ethguard"
)

type incomingAdmission struct {
	memory   *bridgeMemory
	bytes    uint64
	rejected bool
}

func (a *incomingAdmission) Reserve(n uint64) (func(), error) {
	release, err := a.memory.Reserve(n)
	if err != nil {
		a.rejected = true
		return nil, err
	}
	a.bytes = n
	return release, nil
}

func subscriptionConversionBytes(nativeBytes uint64) (uint64, error) {
	const overhead = 4096
	if nativeBytes > (math.MaxUint64-overhead)/8 {
		return 0, fmt.Errorf("%w: adapter subscription conversion overflow", ethguard.ErrHeadMemoryBudget)
	}
	return nativeBytes*8 + overhead, nil
}

type subscriptionFlow[E, T any] struct {
	client         *Client
	sub            *channelSubscription[T]
	native         nativeSubscription[E]
	basis          ethguard.HeadEvidenceBasis
	fixedRelease   func()
	observationCtx context.Context
	method         string
	started        time.Time
	channel        chan<- T
	convert        func(E) ([]T, ConversionReport, error)
	audit          func(E) *SubscriptionAudit
}

func (f *subscriptionFlow[E, T]) run() {
	s := f.sub
	defer func() {
		s.finishPayload()
		fixedRelease := f.fixedRelease
		*f = subscriptionFlow[E, T]{}
		if fixedRelease != nil {
			fixedRelease()
		}
	}()
	var workers sync.WaitGroup
	workers.Add(3)
	go func() { defer workers.Done(); s.send(f.channel) }()
	go func() {
		defer workers.Done()
		select {
		case <-s.life.Done():
		case <-f.native.Terminated():
			s.stop(f.native.TerminalError(), nil)
		}
	}()
	go func() { defer workers.Done(); f.convertEvents() }()
	workers.Wait()
	_ = f.native.Close()
	for {
		select {
		case batch := <-s.queue:
			batch.values = nil
			batch.release()
		default:
			goto drained
		}
	}

drained:
	if f.client.audit != nil {
		f.client.observeSubscription(f.observationCtx, f.method, f.started, &SubscriptionAudit{Phase: "terminal", Basis: f.basis}, ConversionReport{}, s.coreErr, s.adapterErr)
	}
}

func (f *subscriptionFlow[E, T]) convertEvents() {
	s := f.sub
	for s.life.Err() == nil {
		admission := &incomingAdmission{memory: &s.memory}
		event, sourceRelease, nextErr := f.native.NextWithBudget(s.life, admission)
		if nextErr != nil {
			cause, adapterCause := nextErr, error(nil)
			if admission.rejected {
				cause, adapterCause = nil, nextErr
			}
			ownsAudit := true
			select {
			case <-f.native.Terminated():
				cause, adapterCause = f.native.TerminalError(), nil
				ownsAudit = false
			default:
			}
			var zero E
			event = zero    //nolint:ineffassign,wastedassign // Drop the native payload before transferring or releasing its lease.
			admission = nil //nolint:wastedassign // Drop the input token before terminal ownership transfers to the owner or is released.
			if s.stop(cause, adapterCause) && ownsAudit {
				s.terminalRelease = sourceRelease
			} else if sourceRelease != nil {
				sourceRelease()
			}
			return
		}
		var convertedRelease func()
		var adapterErr error
		if nativeRetraction(event) {
			adapterErr = ethguard.ErrReorgDetected
		} else {
			var n uint64
			n, adapterErr = subscriptionConversionBytes(admission.bytes)
			if adapterErr == nil {
				convertedRelease, adapterErr = s.memory.Reserve(n)
			}
		}
		var values []T
		var report ConversionReport
		if adapterErr == nil {
			values, report, adapterErr = f.convert(event)
		}
		if adapterErr != nil {
			s.stop(nil, adapterErr)
		}
		if f.client.audit != nil {
			detail := f.audit(event)
			detail.Phase, detail.Basis = "event", f.basis
			f.client.observeSubscription(f.observationCtx, f.method, f.started, detail, report, nil, adapterErr)
		}
		var zero E
		event = zero //nolint:ineffassign,wastedassign // Drop the native payload before releasing its lease and handing off converted values.
		report = ConversionReport{}
		admission = nil //nolint:wastedassign // Clear admission before refunding the native event.
		if sourceRelease != nil {
			sourceRelease()
		}
		sourceRelease = nil //nolint:ineffassign,wastedassign // Clear before next blocking receive.
		if adapterErr != nil || len(values) == 0 {
			values = nil
			if convertedRelease != nil {
				convertedRelease()
			}
			if adapterErr != nil {
				return
			}
			continue
		}
		s.delivery.Pending(len(values))
		batch := deliveryBatch[T]{values: values, release: convertedRelease}
		values, convertedRelease = nil, nil
		select {
		case <-s.life.Done():
			batch.values = nil
			batch.release()
			return
		case s.queue <- batch:
		default:
			batch.values = nil
			batch.release()
			s.stop(nil, fmt.Errorf("%w: adapter subscription handoff full", ethguard.ErrHeadMemoryBudget))
			return
		}
	}
}
