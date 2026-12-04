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
	if l.released {
		return
	}
	b.used -= l.bytes
	b.evidenceUsed -= l.evidenceBytes
	b.entries--
	if b.isFast(l.requested) {
		b.fastUsed -= l.bytes
		b.fastEntries--
	}
	l.bytes, l.evidenceBytes, l.released = 0, 0, true
	b.notifyLocked()
}
