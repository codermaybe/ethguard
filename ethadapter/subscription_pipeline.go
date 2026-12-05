package ethadapter

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
)

// One pipeline serves both admission modes. It never captures a setup view,
// caller query, From closure, or the transient input reservation.
type subscriptionFlow[E, T any] struct {
	client            *Client
	sub               *channelSubscription[T]
	native            nativeSubscription[E]
	basis             ethguard.HeadEvidenceBasis
	stream            adapterbridge.StreamScope
	fixed             adapterbridge.LocalReservation
	controlled        bool
	memoryObservation adapterbridge.ObservationLease
	observationCtx    context.Context
	setupCtx          context.Context
	setupObserved     preparedSubscriptionObservation
	method            string
	started           time.Time
	channel           chan<- T
	convert           func(E) ([]T, ConversionReport, error)
	audit             func(E) *SubscriptionAudit
}

func (f *subscriptionFlow[E, T]) runControlled(out adapterbridge.SubscriptionOutcome) {
	if !out.Committed {
		// The coordinator has already stopped this owner and joined native
		// rollback. No event worker may be started on a failed setup.
		f.sub.mu.Lock()
		f.sub.coreErr, f.sub.adapterErr = out.CoreErr, out.AdapterErr
		f.sub.mu.Unlock()
	}
	f.run(out.Committed)
}

func (f *subscriptionFlow[E, T]) run(committed bool) {
	s := f.sub
	defer func() {
		// finishPayload transfers the terminal cause into the caller-visible
		// channel before dropping a source audit lease. Complete is separate.
		s.finishPayload()
		fixed := f.fixed
		memoryObservation := f.memoryObservation
		if f.controlled {
			s.delivery = nil
		}
		*f = subscriptionFlow[E, T]{}
		fixed.Release()
		releaseSubscriptionObservation(memoryObservation)
	}()
	if !committed {
		return
	}
	if f.controlled && f.client.observing() {
		f.client.observePreparedSubscription(f.setupCtx, f.started, &f.setupObserved)
		f.setupObserved = preparedSubscriptionObservation{}
		f.setupCtx = nil
	}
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
	if f.client.observing() {
		var p preparedSubscriptionObservation
		// Stop has canceled life, but the fixed token stays live until the
		// complete terminal record and Err handoff are finished.
		err := f.fixed.Process(context.WithoutCancel(s.life), func() error {
			p = f.client.prepareSubscriptionObservation(f.method, &SubscriptionAudit{Phase: "terminal", Basis: f.basis}, ConversionReport{}, s.coreErr, s.adapterErr)
			return nil
		})
		if err == nil {
			f.client.observePreparedSubscription(f.observationCtx, f.started, &p)
		}
		p = preparedSubscriptionObservation{}
	}
}

func (f *subscriptionFlow[E, T]) convertEvents() {
	s := f.sub
	for s.life.Err() == nil {
		admission := &incomingAdmission{stream: f.stream}
		var destination ethguard.SubscriptionMemoryBudget = admission
		if f.controlled {
			destination = controlledIncomingAdmission{admission}
		}
		event, sourceRelease, nextErr := f.native.NextWithBudget(s.life, destination)
		destination = nil //nolint:ineffassign,wastedassign // The incoming budget wrapper must not retain its admission token past native transfer.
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
			event = zero
			admission = nil //nolint:wastedassign // Drop the input token before terminal ownership transfers to the owner or is released.
			if s.stop(cause, adapterCause) && ownsAudit {
				s.terminalRelease = sourceRelease
			} else if sourceRelease != nil {
				sourceRelease()
			}
			return
		}
		var converted adapterbridge.LocalReservation
		var adapterErr error
		if nativeRetraction(event) {
			adapterErr = ethguard.ErrReorgDetected
		} else {
			var n uint64
			n, adapterErr = subscriptionConversionBytes(admission.bytes, f.controlled)
			if adapterErr == nil {
				converted, adapterErr = f.stream.Reserve(n)
			}
		}
		processing := converted
		if processing == nil {
			processing = admission.token
		}
		if processing == nil {
			processing = f.fixed
		}
		var values []T
		var report ConversionReport
		var observation preparedSubscriptionObservation
		prepared := false
		processErr := processing.Process(s.life, func() error {
			if adapterErr == nil {
				values, report, adapterErr = f.convert(event)
			}
			if f.client.observing() {
				detail := f.audit(event)
				detail.Phase, detail.Basis = "event", f.basis
				observation = f.client.prepareSubscriptionObservation(f.method, detail, report, nil, adapterErr)
				prepared = true
			}
			return nil
		})
		if processErr != nil && adapterErr == nil {
			adapterErr = processErr
		}
		if adapterErr != nil {
			s.stop(nil, adapterErr)
		}
		if prepared {
			f.client.observePreparedSubscription(f.observationCtx, f.started, &observation)
		}
		// Both native and converted objects remain funded through observation.
		// Release only after all private aliases of the native event are gone.
		var zero E
		event = zero
		report = ConversionReport{}
		observation = preparedSubscriptionObservation{}
		processing, admission = nil, nil //nolint:wastedassign // Clear both reservation aliases before refunding the native event and waiting for another one.
		if sourceRelease != nil {
			sourceRelease()
		}
		sourceRelease = nil //nolint:ineffassign,wastedassign // The released callback may retain the native event; clear it before the next blocking receive.
		if adapterErr != nil || len(values) == 0 {
			values = nil
			if converted != nil {
				converted.Release()
			}
			if adapterErr != nil {
				return
			}
			continue
		}
		s.delivery.Pending(len(values))
		batch := deliveryBatch[T]{values: values, release: converted.Release}
		values, converted = nil, nil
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
