package runtime

import (
	"context"
	"errors"

	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
)

// PrepareEvidence creates this admitted root's one collector. Optional E is
// attempted once without waiting; exhaustion retains only bounded drop counts.
// The exact pointer is authorized only when this reservation is consumed.
func (s *CallReservation) PrepareEvidence(ctx context.Context, cfg sourcecapture.Config) (*sourcecapture.Capture, error) {
	if s == nil || s.owner == nil || s.lease == nil || !s.owner.CallMemoryEnabled() || s.lease.budget != s.owner.callMemory || ctx == nil {
		return nil, errCallReservation
	}
	generations := s.evidenceGenerations
	if generations == 0 {
		generations = 3
	}
	amount, err := sourcecapture.ControlledWorksetBytesForGenerations(cfg, generations)
	if err != nil {
		return nil, err
	}
	b := s.lease.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.lease.released || s.lease.bytes == 0 || s.consumed || s.collector != nil || s.lease.evidenceAttempted || s.entry == CallEntryRawSample || !s.transactionEvidenceAllowedLocked() {
		return nil, errCallReservation
	}
	if err := b.admissionErrorLocked(ctx); err != nil {
		if errors.Is(err, errMemoryBudgetClosed) {
			err = pool.ErrClosed
		}
		return nil, err
	}
	retained, err := s.tryReserveEvidenceLocked(amount)
	if err != nil {
		return nil, err
	}
	// Construction allocates only the fixed shell charged to A. The collector
	// creates any retained backing later, under D and its already-owned E.
	s.collector = sourcecapture.NewControlledCollector(cfg, retained)
	return s.collector, nil
}
