package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// transactionSession has one entry/class and one retained owner for its whole
// lifetime. The shell is charged to B before R exists. A fresh current child,
// including its pending admission ticket, belongs to R's fixed metadata part.
// Every mutable field is protected by root.lease.budget.mu.
type transactionSession struct {
	root                          *CallReservation
	writeLimits, receiptLimits    read.ReceiveLimits
	retained                      uint64
	resident                      *ResidentReservation
	current                       *transactionRound
	initialStarted, initialActive bool
	ready                         bool
	broadcastStarted              bool
	broadcastFinished             bool
	waitStarted                   bool
	closing, failed               bool
	processing                    int
}

// The exact token pointer is the generation identity. Finished tokens are
// never recycled, even when their root has admitted another round on the same
// lease. A round is also its one-shot admission ticket.
type transactionRound struct {
	session          *transactionSession
	token            *CallReservation
	admissionStarted bool
	pending          bool
	callbackActive   bool
	closed, finished bool
	processing       int
}

const transactionReceiptProbeHash = "0x0000000000000000000000000000000000000000000000000000000000000000"

func (r *Runtime) beginTransactionSession(ctx context.Context, method string, adapter bool) (*CallReservation, rpc.Decision, error) {
	if method != methods.MethodSendRawTransaction {
		return nil, r.callRejection(errCallMemoryUnsupported), errCallMemoryUnsupported
	}
	write, err := r.entryWorkset(CallEntryBroadcast, methods.MethodSendRawTransaction)
	if err != nil {
		return nil, r.callRejection(err), err
	}
	receipt, err := r.entryWorkset(CallEntryNativeRead, methods.MethodGetTransactionReceipt)
	if err != nil {
		return nil, r.callRejection(err), err
	}
	for _, limits := range [...]read.ReceiveLimits{write.Limits, receipt.Limits} {
		if err := r.pool.CheckBoundedRead(limits.ResponseLimit, limits.IdentityResponseLimit, limits.ReferenceResponseLimit, limits.DependencyResponseLimit); err != nil {
			return nil, r.callRejection(err), err
		}
	}
	writeBytes, err := worksetBytes(write, r.pool.Len())
	if err != nil {
		return nil, r.callRejection(err), err
	}
	minimum, err := writeMinimumBytes(write.Limits, r.pool.Len())
	if err != nil {
		return nil, r.callRejection(err), err
	}
	if writeBytes < minimum {
		err := fmt.Errorf("runtime: Heavy workset is below the broadcast minimum: %w", rpc.ErrMemoryBudget)
		return nil, r.callRejection(err), err
	}
	receiptBytes, err := worksetBytes(receipt, r.pool.Len())
	if err != nil {
		return nil, r.callRejection(err), err
	}
	generations := uint8(3)
	if adapter {
		writeBytes, receiptBytes, err = adapterTransactionBytes(writeBytes, receiptBytes, write.Limits, receipt.Limits)
		if err != nil {
			return nil, r.callRejection(err), err
		}
		generations = 4
	}
	retained, err := transactionSyncRetainedBytes(writeBytes, receiptBytes)
	if err != nil {
		return nil, r.callRejection(err), err
	}
	lease, err := r.callMemory.AcquireEntry(ctx, max(writeBytes, receiptBytes))
	if err != nil {
		decision, err := r.transactionAdmissionResult(err)
		return nil, decision, err
	}
	root := &CallReservation{owner: r, lease: lease, method: method, entry: CallEntryTransactionSync, evidenceGenerations: generations}
	root.session = &transactionSession{root: root, writeLimits: write.Limits, receiptLimits: receipt.Limits, retained: retained}
	return root, rpc.Decision{}, nil
}

func (r *Runtime) transactionAdmissionResult(err error) (rpc.Decision, error) {
	if errors.Is(err, errMemoryBudgetClosed) {
		err = pool.ErrClosed
	}
	if err != nil {
		return r.callRejection(err), err
	}
	return rpc.Decision{}, nil
}

func (s *CallReservation) awaitTransactionAdmission(ctx context.Context) (decision rpc.Decision, err error) {
	b, session := s.lease.budget, s.session
	b.mu.Lock()
	if !session.rootLiveLocked(s) || session.initialStarted {
		b.mu.Unlock()
		return s.owner.transactionAdmissionResult(errCallReservation)
	}
	session.initialStarted, session.initialActive = true, true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		session.initialActive = false
		if session.closing && err == nil {
			err = errCallReservation
		}
		session.ready = err == nil
		resident := session.finalizeLocked()
		b.mu.Unlock()
		resident.Release()
		decision, err = s.owner.transactionAdmissionResult(err)
	}()

	resident, err := s.owner.TryAcquireResident(ctx, session.retained, s.lease.requested)
	if err != nil {
		return rpc.Decision{}, err
	}
	b.mu.Lock()
	session.resident = resident
	closed := session.closing
	b.mu.Unlock()
	if closed {
		return rpc.Decision{}, errCallReservation
	}
	if err := s.lease.awaitAdmissionFor(ctx, nil, session, nil); err != nil {
		return rpc.Decision{}, err
	}
	// Initial ownership stays active through this fixed probe, so Release
	// cannot refund either R or A while the processing segment still runs.
	release, err := acquireProcessing(ctx, s.owner.processing)
	if err != nil {
		return rpc.Decision{}, err
	}
	defer release()
	b.mu.Lock()
	if !session.rootLiveLocked(s) || !session.initialActive || !session.residentLiveLocked() || s.lease.bytes != s.lease.requested {
		err = errCallReservation
	} else {
		err = b.admissionErrorLocked(ctx)
	}
	b.mu.Unlock()
	if err != nil {
		return rpc.Decision{}, err
	}
	// This probe is library-owned JSON, so method facts can be checked before
	// any user transaction encoder runs. Borrowed caller preflight alone cannot
	// establish the receipt's derived dependency requirement.
	probe := rpc.Request{Method: methods.MethodGetTransactionReceipt, Params: []any{transactionReceiptProbeHash}}
	facts, err := methods.CheckWorkloadInput(probe.Method, probe.Params, session.receiptLimits.Request)
	if err != nil {
		return rpc.Decision{}, err
	}
	spec, _ := methods.SpecFor(probe.Method)
	extra, err := spec.RequestFacts(probe)
	if err != nil {
		return rpc.Decision{}, err
	}
	if extra.Items > session.receiptLimits.Request.MaxItems-facts.Items || extra.Dependencies > session.receiptLimits.Request.MaxDependencies {
		return rpc.Decision{}, fmt.Errorf("receipt probe exceeds reserved workset: %w", rpc.ErrMemoryBudget)
	}
	return rpc.Decision{}, nil
}

// admissionLiveLocked is used at entry and after every wake by the existing
// FIFO kernel. It accepts only the initial owner or the exact pending round.
func (l *memoryLease) admissionLiveLocked(session *transactionSession, round *transactionRound) bool {
	if l.released {
		return false
	}
	if session == nil {
		return round == nil
	}
	if session.root.lease != l || !session.rootLiveLocked(session.root) || !session.residentLiveLocked() {
		return false
	}
	if round == nil {
		return session.initialActive
	}
	return session.ready && session.current == round && round.session == session && round.pending && !round.closed && !round.finished
}

func (s *transactionSession) rootLiveLocked(root *CallReservation) bool {
	return s != nil && s.root == root && root != nil && root.session == s && root.round == nil &&
		root.entry == CallEntryTransactionSync && root.lease != nil && !root.lease.released && !s.closing && !s.failed
}

func (s *transactionSession) residentLiveLocked() bool {
	if s.resident == nil || s.resident.budget != s.root.lease.budget {
		return false
	}
	state, ok := s.root.lease.budget.residents[s.resident]
	return ok && state.bytes == s.retained && state.maxRound == s.root.lease.requested
}

// callActiveLocked extends the ordinary live-A check without broadening a
// Sync root into a network capability. Other one-shot checks remain at their
// original consumers.
func (s *CallReservation) callActiveLocked() bool {
	if s.lease.released || s.lease.bytes == 0 {
		return false
	}
	if s.session == nil {
		return true
	}
	session, round := s.session, s.round
	return session.rootLiveLocked(session.root) && session.ready && session.residentLiveLocked() &&
		round != nil && round.session == session && round.token == s && session.current == round &&
		round.callbackActive && !round.closed && !round.finished && s.lease == session.root.lease &&
		s.lease.bytes == s.lease.requested
}

func (s *CallReservation) transactionEvidenceAllowedLocked() bool {
	if s.session == nil {
		return true
	}
	session := s.session
	return session.rootLiveLocked(s) && session.ready && session.residentLiveLocked() &&
		!session.broadcastStarted && session.current == nil && s.lease.bytes == s.lease.requested
}

// WithTransactionRound owns one synchronous round through its complete exit.
// The callback must join all work and hand retained results to R before it
// returns. A token cannot be kept for asynchronous use. Business results are
// captured by the callback; the return values describe admission/lifecycle.
func (s *CallReservation) WithTransactionRound(ctx context.Context, kind CallEntry, callback func(*CallReservation)) (decision rpc.Decision, err error) {
	if callback == nil {
		return rpc.Decision{}, errCallReservation
	}
	if s == nil {
		callback(nil)
		return rpc.Decision{}, nil
	}
	if s.owner == nil || s.lease == nil || s.session == nil || !s.owner.CallMemoryEnabled() || s.lease.budget != s.owner.callMemory {
		return rpc.Decision{}, errCallReservation
	}
	b, session := s.lease.budget, s.session
	b.mu.Lock()
	if !session.rootLiveLocked(s) || !session.ready || !session.residentLiveLocked() || session.current != nil || session.processing != 0 {
		b.mu.Unlock()
		return s.owner.transactionAdmissionResult(errCallReservation)
	}
	var limits read.ReceiveLimits
	var method string
	switch kind {
	case CallEntryBroadcast:
		if session.broadcastStarted || session.waitStarted || s.lease.bytes != s.lease.requested {
			err = errCallReservation
		}
		limits, method = session.writeLimits, methods.MethodSendRawTransaction
	case CallEntryNativeRead:
		if !session.broadcastFinished || !session.waitStarted || s.lease.bytes != 0 {
			err = errCallReservation
		}
		limits, method = session.receiptLimits, methods.MethodGetTransactionReceipt
	default:
		err = errCallReservation
	}
	if err == nil {
		err = b.admissionErrorLocked(ctx)
	}
	if err != nil {
		b.mu.Unlock()
		return s.owner.transactionAdmissionResult(err)
	}
	round := &transactionRound{session: session, pending: kind == CallEntryNativeRead}
	token := &CallReservation{owner: s.owner, lease: s.lease, method: method, entry: kind, limits: limits, sourceCapture: s.sourceCapture, session: session, round: round}
	round.token, session.current = token, round
	if kind == CallEntryBroadcast {
		session.broadcastStarted = true
	}
	b.mu.Unlock()
	callbackStarted, callbackReturned := false, false
	defer func() {
		b.mu.Lock()
		finishErr := session.finishRoundLocked(round, callbackStarted, callbackReturned)
		resident := session.finalizeLocked()
		b.mu.Unlock()
		resident.Release()
		if err == nil {
			err = finishErr
		}
		decision, err = s.owner.transactionAdmissionResult(err)
	}()
	if kind == CallEntryNativeRead {
		if err := s.lease.awaitAdmissionFor(ctx, nil, session, round); err != nil {
			return rpc.Decision{}, err
		}
	}
	b.mu.Lock()
	if !session.rootLiveLocked(s) || session.current != round || round.closed {
		err = errCallReservation
	} else {
		err = b.admissionErrorLocked(ctx)
	}
	if err == nil {
		round.pending, round.callbackActive = false, true
		callbackStarted = true
	}
	b.mu.Unlock()
	if err != nil {
		return rpc.Decision{}, err
	}
	callback(token)
	callbackReturned = true
	return rpc.Decision{}, nil
}

func (r *Runtime) beginTransactionWait(root *CallReservation) error {
	if !r.CallMemoryEnabled() {
		if root == nil {
			return nil
		}
		return errCallReservation
	}
	if root == nil || root.owner != r || root.lease == nil || root.lease.budget != r.callMemory || root.session == nil {
		return errCallReservation
	}
	b, session := r.callMemory, root.session
	b.mu.Lock()
	defer b.mu.Unlock()
	if !session.rootLiveLocked(root) || !session.ready || !session.residentLiveLocked() || !session.broadcastFinished ||
		session.current != nil || session.processing != 0 || session.waitStarted || root.lease.bytes != 0 {
		return errCallReservation
	}
	session.waitStarted = true
	return nil
}

func (s *transactionSession) finishRoundLocked(round *transactionRound, started, returned bool) error {
	if s.current != round {
		return errCallReservation
	}
	round.callbackActive, round.pending, round.closed, round.finished = false, false, true, true
	if started && !returned || round.processing != 0 {
		s.failed = true
	}
	if round.processing != 0 {
		// Invalid escaped borrow: report immediately without waiting. The last
		// actual release retires A; losing release never silently refunds it.
		return errCallReservation
	}
	if returned && round.token.entry == CallEntryBroadcast && round.token.consumed {
		s.broadcastFinished = true
	}
	s.retireRoundLocked(round)
	if s.closing {
		return errCallReservation
	}
	return nil
}

func (s *transactionSession) retireRoundLocked(round *transactionRound) {
	if s.current != round || !round.finished || round.processing != 0 {
		return
	}
	round.token.sourceCapture = nil
	round.token.limits.EvidenceCapture = nil
	s.current = nil
	s.root.lease.releaseRoundLocked()
}

// finalizeLocked never waits. A callback, initial admission or issued D borrow
// owns cleanup until its real exit. Returning the resident for release outside
// this lock briefly overcounts R; it never makes live work unaccounted.
func (s *transactionSession) finalizeLocked() *ResidentReservation {
	if !s.closing || s.initialActive || s.current != nil || s.processing != 0 || s.root.lease.released {
		return nil
	}
	s.root.sourceCapture = nil
	s.root.limits.EvidenceCapture = nil
	s.root.lease.releaseLocked()
	resident := s.resident
	s.resident = nil
	return resident
}

func (s *CallReservation) releaseTransaction() {
	b, session := s.lease.budget, s.session
	b.mu.Lock()
	if session.root == s && s.round == nil {
		session.closing = true
		b.notifyLocked()
	} else if round := s.round; round != nil && round.token == s && round.session == session && session.current == round {
		// Revoke only this token. The synchronous callback retains A until its
		// private finish, including if Release was called from inside it.
		round.closed = true
		b.notifyLocked()
	}
	resident := session.finalizeLocked()
	b.mu.Unlock()
	resident.Release()
}

// transactionSyncRetainedBytes uses the complete worksets selected by the
// actual broadcast and receipt plans, including complete extension storage. Its units
// are experimental allowances, not measured live heap or RSS.
//
// Three write generations cover the runtime/direct result, its capture, and
// the adapter's independent audit result. Ten receipt generations cover the
// two retained positions, an overlapping replacement, the direct observation
// copy, two captured positions, two audit positions, the native typed receipt,
// and its geth projection. The fixed allowance covers the session/attempt and
// public-result shells. Optional material backing remains charged to E.
func transactionSyncRetainedBytes(broadcastBytes, receiptBytes uint64) (uint64, error) {
	const fixed = uint64(64 << 10)
	invalid := func() (uint64, error) {
		return 0, fmt.Errorf("runtime: invalid synchronous transaction retention amount: %w", rpc.ErrInvalidRequest)
	}
	if broadcastBytes == 0 || receiptBytes == 0 || broadcastBytes > math.MaxUint64/3 || receiptBytes > math.MaxUint64/10 {
		return invalid()
	}
	writes, receipts := 3*broadcastBytes, 10*receiptBytes
	if writes > math.MaxUint64-receipts || writes+receipts > math.MaxUint64-fixed {
		return invalid()
	}
	return writes + receipts + fixed, nil
}
