package adjudication

// NewCheckedStrictEngine compares and delivers canonical bytes
// produced by a single checked processor.
func NewCheckedStrictEngine(process CheckedProcessor, compareKind string) ReadEngine {
	return strictFunc{checked: process, compareKind: compareKind, canonical: true, canonicalKey: true}
}

// NewCheckedMedianEngine selects the lower median of checked numeric keys.
func NewCheckedMedianEngine(process CheckedProcessor) ReadEngine {
	return medianFunc{checked: process, canonical: true}
}

// NewCheckedLocalEngine selects the first usable checked canonical value.
func NewCheckedLocalEngine(process CheckedProcessor, compareKind string) ReadEngine {
	return localFunc{checked: process, compareKind: compareKind}
}

// NewCheckedCallEngine adjudicates execution and revert data from one checked
// method processor; successful results carry canonical delivery bytes.
func NewCheckedCallEngine(process CheckedProcessor) ReadEngine {
	return callRevertFunc{checked: process, includeRPCError: true, canonical: true}
}
