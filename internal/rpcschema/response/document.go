package response

import (
	"encoding/json"
	"sync"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// CanonicalDocument is the generated writer's exclusively owned JSON output.
// Only the canonical writer constructors create a nonzero document; arbitrary
// bytes cannot be promoted to one. Copies share a single consumption state, so
// even concurrent consumers can obtain the buffer only once. It proves JSON
// writer provenance, not protocol validity, request binding, or evidence validity.
type CanonicalDocument struct {
	state *documentState
}

type documentState struct {
	mu    sync.Mutex
	value json.RawMessage
}

// CanonicalResultDocument validates and writes the same declared method root
// as CanonicalResult, keeping its fresh buffer private until one consumer takes
// ownership. The input must remain immutable for the duration of the call.
func CanonicalResultDocument(method string, input jsonsafe.Value) (CanonicalDocument, error) {
	value, err := CanonicalResult(method, input)
	if err != nil {
		return CanonicalDocument{}, err
	}
	return CanonicalDocument{state: &documentState{value: value}}, nil
}

// CanonicalBlockDocument validates and writes a complete Block, keeping the
// generated writer's fresh buffer sealed until its single ownership transfer.
func CanonicalBlockDocument(input jsonsafe.Value) (CanonicalDocument, error) {
	value, err := CanonicalBlock(input)
	if err != nil {
		return CanonicalDocument{}, err
	}
	return CanonicalDocument{state: &documentState{value: value}}, nil
}

// Take transfers the buffer exactly once, invalidating all copies of this
// document. The zero or consumed document returns nil, false. After transfer
// the document retains no buffer; the recipient owns all further use.
func (d CanonicalDocument) Take() (json.RawMessage, bool) {
	if d.state == nil {
		return nil, false
	}
	d.state.mu.Lock()
	defer d.state.mu.Unlock()
	value := d.state.value
	d.state.value = nil
	return value, len(value) != 0
}
