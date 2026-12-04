package transport

// MemoryObservation records a real lifetime without authorizing network work,
// admission, processing, or local allocations. Implementations must be safe
// for concurrent borrows. Retain precedes scheduling; Release seals the owner.
type MemoryObservation interface {
	Retain() func()
	Release()
}
