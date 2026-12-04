package runtime

// memoryLease owns one entry from lifecycle attachment through actual cleanup.
// requested is the full desired amount; bytes remains zero until admission.
// It must not be copied. Cancellation is not a release; all mutable state
// remains protected by budget.mu after Close too.
type memoryLease struct {
	budget            *memoryBudget
	requested, bytes  uint64
	evidenceBytes     uint64
	admissionStarted  bool
	evidenceAttempted bool
	released          bool
}

// Release belongs to the last owner, after its work has exited and its objects
// have been disposed of or handed to the caller. Repeated and concurrent calls
// are safe, including after Close.
func (l *memoryLease) Release() {
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	l.releaseLocked()
}

// releaseLocked lets an owner discard private retained references atomically
// with the original refund. All accounting and repeat-release rules stay here.
func (l *memoryLease) releaseLocked() {
	if l.released {
		return
	}
	b := l.budget
	if l.bytes != 0 {
		b.removeMemoryLocked(ObservationActive, l.bytes)
	}
	if l.evidenceBytes != 0 {
		b.removeMemoryLocked(ObservationEvidence, l.evidenceBytes)
	}
	b.entries--
	if b.isFast(l.requested) {
		b.fastUsed -= l.bytes
		b.fastEntries--
	}
	l.bytes, l.evidenceBytes, l.released = 0, 0, true
	b.notifyLocked()
}

// releaseRoundLocked returns only a completed session round's A. The root's
// immutable class, entry and one evidence grant remain owned until Release.
func (l *memoryLease) releaseRoundLocked() {
	b := l.budget
	if l.bytes != 0 {
		b.removeMemoryLocked(ObservationActive, l.bytes)
	}
	if b.isFast(l.requested) {
		b.fastUsed -= l.bytes
	}
	l.bytes = 0
	b.notifyLocked()
}
