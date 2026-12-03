package adjudication

// WorkloadFacts are request-shape facts, never a reservation or a byte ledger.
// InputBytes is a conservative JSON-size bound; opaque user marshalers are
// checked again when their one serialized product returns to the library.
type WorkloadFacts struct {
	InputBytes       uint64
	Items            uint64
	Dependencies     uint64
	FullTransactions bool
	Opaque           bool
}

// RequestLimits bounds library-controlled request preparation and snapshots.
// Runtime selects these limits with the whole-call workset before preparation.
type RequestLimits struct {
	MaxBytes        int64
	MaxItems        uint64
	MaxDepth        int
	MaxDependencies uint64
}
