package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// ResidentReservation belongs to one connection, stream or cross-round owner.
// It is not a call entry or working-set lease. Resize and Release follow the
// actual lifetime of retained objects; cancellation and Close do not refund it.
// The bounded owner map is the sole source of its mutable state. Do not copy.
type ResidentReservation struct{ budget *memoryBudget }

type residentState struct{ bytes, maxRound uint64 }

var errResidentReservation = fmt.Errorf("runtime: resident requires a live reservation and a nondecreasing round requirement: %w", rpc.ErrInvalidRequest)

// TryAcquireResident reserves retained storage without waiting. maxRound is
// this owner's maximum dependent call amount; zero means no dependent calls.
// Every admission preserves the largest round of all live owners and at least
// one executable configured basic call. Ordinary mode has no reservation.
func (r *Runtime) TryAcquireResident(ctx context.Context, bytes, maxRound uint64) (*ResidentReservation, error) {
	if !r.CallMemoryEnabled() {
		return nil, nil
	}
	b := r.callMemory
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := residentAdmissionError(b.admissionErrorLocked(ctx)); err != nil {
		return nil, err
	}
	if bytes == 0 {
		return nil, errResidentReservation
	}
	if len(b.residents) >= b.maxResidents {
		b.recordMemoryRejectionLocked(memoryRejectResident, nil)
		return nil, fmt.Errorf("runtime resident owner limit reached: %w", rpc.ErrMemoryBudget)
	}
	state := residentState{bytes: bytes, maxRound: maxRound}
	if err := b.checkResidentLocked(nil, state); err != nil {
		b.recordMemoryRejectionLocked(memoryRejectResident, err)
		return nil, err
	}
	reservation := &ResidentReservation{budget: b}
	if b.residents == nil {
		b.residents = make(map[*ResidentReservation]residentState)
	}
	b.residents[reservation] = state
	b.addMemoryLocked(ObservationResident, bytes)
	b.notifyLocked()
	return reservation, nil
}

// Resize changes retained capacity nonblockingly. Reducing bytes is allowed
// only after the owner has disposed of those references. The owner's maximum
// dependent round cannot decrease until Release, even when its bytes shrink.
// Failure leaves the entire old reservation intact.
func (s *ResidentReservation) Resize(ctx context.Context, bytes, maxRound uint64) error {
	if s == nil || s.budget == nil {
		return errResidentReservation
	}
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := residentAdmissionError(b.admissionErrorLocked(ctx)); err != nil {
		return err
	}
	old, ok := b.residents[s]
	if !ok || bytes == 0 || maxRound < old.maxRound {
		return errResidentReservation
	}
	state := residentState{bytes: bytes, maxRound: maxRound}
	if err := b.checkResidentLocked(s, state); err != nil {
		b.recordMemoryRejectionLocked(memoryRejectResident, err)
		return err
	}
	b.residents[s] = state
	b.residentUsed = b.residentUsed - old.bytes + bytes
	b.updateMemoryPeaksLocked()
	b.notifyLocked()
	return nil
}

// Release is idempotent, including concurrent calls after Close. Removing the
// owner is the only operation that can lower its maximum-round requirement.
func (s *ResidentReservation) Release() {
	if s == nil || s.budget == nil {
		return
	}
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	state, ok := b.residents[s]
	if !ok {
		return
	}
	delete(b.residents, s)
	b.removeMemoryLocked(ObservationResident, state.bytes)
	b.notifyLocked()
}

// checkResidentLocked checks a prospective complete state against the same
// ledger as active calls. It neither steals active call bytes nor reserves a
// second account for forward progress. The finite map makes a complete scan
// bounded and avoids a separately mutable cached maximum.
func (b *memoryBudget) checkResidentLocked(replacing *ResidentReservation, candidate residentState) error {
	residentUsed := b.residentUsed
	requiredRound := max(b.basicCallBytes, candidate.maxRound)
	for owner, state := range b.residents {
		if owner == replacing {
			residentUsed -= state.bytes
			continue
		}
		requiredRound = max(requiredRound, state.maxRound)
	}
	remaining := b.limit - b.baseline - b.evidenceLimit
	if residentUsed > remaining || candidate.bytes > remaining-residentUsed {
		return fmt.Errorf("runtime resident capacity exceeds shared total: %w", rpc.ErrMemoryBudget)
	}
	remaining -= residentUsed + candidate.bytes
	if b.used > remaining {
		return fmt.Errorf("runtime resident capacity would displace live calls: %w", rpc.ErrMemoryBudget)
	}
	if b.fastMaxBytes != 0 {
		if b.fastBytes >= remaining || b.fastMaxBytes >= remaining-b.fastBytes || b.used-b.fastUsed > remaining-b.fastBytes {
			return fmt.Errorf("runtime resident capacity would displace fast admission capacity: %w", rpc.ErrMemoryBudget)
		}
	}
	if requiredRound == 0 || requiredRound > b.classCapacityAt(requiredRound, remaining) {
		return fmt.Errorf("runtime resident capacity leaves no complete required round of %d bytes: %w", requiredRound, rpc.ErrMemoryBudget)
	}
	return nil
}

func residentAdmissionError(err error) error {
	if errors.Is(err, errMemoryBudgetClosed) {
		return pool.ErrClosed
	}
	return err
}
