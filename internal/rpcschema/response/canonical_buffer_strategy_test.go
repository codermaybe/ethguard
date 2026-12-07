package response

import (
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// The alternative is deliberately test-only. Both strategies call the exact
// same generated recursive writer and validator; there is no production knob
// or second implementation of any schema or representation policy. Generation
// fixtures also use this helper to exercise schemas with growing output strings.
func estimatedCanonicalBlock(input jsonsafe.Value) (json.RawMessage, error) {
	if err := validateBlock(input, true); err != nil {
		return nil, err
	}
	out := projectionBuffer{bytes: make([]byte, 0, min(len(input.Raw()), 64<<10))}
	if err := canonicalBlock(input, &out, false); err != nil {
		return nil, err
	}
	if int64(len(out.bytes)) > jsonsafe.MaxBodyBytes {
		return nil, jsonsafe.ErrTooLarge
	}
	// cap > 2*len without overflowing multiplication. Tightening temporarily
	// retains both old and new backing arrays; benchmark B/op includes both.
	if cap(out.bytes)-len(out.bytes) > len(out.bytes) {
		tight := make([]byte, len(out.bytes))
		copy(tight, out.bytes)
		out.bytes = tight
	}
	return out.bytes, nil
}
