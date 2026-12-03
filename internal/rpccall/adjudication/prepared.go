package adjudication

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// FreezeParams performs the one controlled serialization of an executable
// request's parameters. Each element is marshaled exactly once — custom
// MarshalJSON implementations run here and nowhere else — and the frozen
// bytes travel both to the wire and into the prepared-request record, so a
// nondeterministic marshaler cannot produce two different facts.
//
// It returns the executable parameter list (read-only raw JSON views) and
// their single owned array snapshot for the record. Both views are immutable
// until delivery; neither owns a second retained copy of the parameter bytes.
// Nil parameters stay nil in both results, matching a wire request without a
// params member. A serialization failure is an argument error: the caller
// fails the operation before any
// fan-out and must not fall back to the unfrozen values.
func FreezeParams(params []any) ([]any, json.RawMessage, error) {
	if params == nil {
		return nil, nil, nil
	}
	// Brackets and separators are charged before any byte arithmetic.
	maximum := int(^uint(0) >> 1)
	if len(params) > maximum-2 {
		return nil, nil, fmt.Errorf("rpc: parameter snapshot is too large: %w", rpc.ErrInvalidRequest)
	}
	encoded := make([]json.RawMessage, len(params))
	size := 2 + max(0, len(params)-1)
	for i, element := range params {
		raw, err := json.Marshal(element)
		if err != nil {
			return nil, nil, fmt.Errorf("rpc: encode parameter %d: %v: %w", i, err, rpc.ErrInvalidRequest)
		}
		if len(raw) > maximum-size {
			return nil, nil, fmt.Errorf("rpc: parameter snapshot is too large: %w", rpc.ErrInvalidRequest)
		}
		encoded[i] = raw
		size += len(raw)
	}
	// Each marshaled element overlaps the exact-sized snapshot only while
	// joining. Release those slices here; the wire list borrows the snapshot.
	snapshot := make(json.RawMessage, size)
	snapshot[0], snapshot[size-1] = '[', ']'
	frozen := make([]any, len(params))
	offset := 1
	for i, raw := range encoded {
		if i > 0 {
			snapshot[offset] = ','
			offset++
		}
		end := offset + copy(snapshot[offset:], raw)
		frozen[i] = json.RawMessage(snapshot[offset:end:end])
		encoded[i] = nil
		offset = end
	}
	return frozen, snapshot, nil
}
