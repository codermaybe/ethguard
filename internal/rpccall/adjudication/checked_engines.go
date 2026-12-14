package adjudication

// CheckedStrictOption declares how the engine compares and delivers processed values.
type CheckedStrictOption func(*strictFunc)

// WithCheckedKey compares the processor's key, which can be narrower than its
// canonical bytes. The supporters must still agree on the delivery bytes.
func WithCheckedKey() CheckedStrictOption {
	return func(engine *strictFunc) { engine.canonicalKey = false }
}

// WithRepresentativeResult compares the checked key and retains a copy of the
// chosen source's original result when the processor supplies no canonical bytes.
func WithRepresentativeResult() CheckedStrictOption {
	return func(engine *strictFunc) { engine.canonical, engine.canonicalKey = false, false }
}

// WithProtocolCandidates lets a checked processor interpret structured errors.
func WithProtocolCandidates() CheckedStrictOption {
	return func(engine *strictFunc) { engine.includeRPCError = true }
}

// NewCheckedStrictEngine defaults to comparing and delivering canonical bytes
// produced by a single checked processor.
func NewCheckedStrictEngine(process CheckedProcessor, compareKind string, opts ...CheckedStrictOption) ReadEngine {
	engine := strictFunc{checked: process, compareKind: compareKind, canonical: true, canonicalKey: true}
	for _, opt := range opts {
		opt(&engine)
	}
	return engine
}

// NewCheckedMedianEngine selects the lower median of checked numeric keys.
func NewCheckedMedianEngine(process CheckedProcessor) ReadEngine {
	return medianFunc{checked: process, canonical: true}
}

// NewCheckedLocalEngine selects the first usable checked canonical value.
func NewCheckedLocalEngine(process CheckedProcessor, compareKind string) ReadEngine {
	return localFunc{checked: process, compareKind: compareKind, canonical: true}
}

// NewCheckedCallEngine adjudicates execution and revert data from one checked
// method processor; successful results carry canonical delivery bytes.
func NewCheckedCallEngine(process CheckedProcessor) ReadEngine {
	return callRevertFunc{checked: process, includeRPCError: true, canonical: true}
}
