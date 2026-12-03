package runtime

// memoryLease owns one admitted call's full reservation and one entry until
// actual cleanup or delivery. It must not be copied. Cancellation is not a
// release; all mutable state remains protected by budget.mu after Close too.
type memoryLease struct {
	budget   *memoryBudget
	bytes    uint64
	released bool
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
	b.entries--
	l.bytes, l.released = 0, true
	b.notifyLocked()
}
