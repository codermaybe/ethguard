// Package syncing owns the official source progress result.
package syncing

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// CanonicalChecked admits false or an official progress object. The generated
// schema also admits true, which has no meaning for a source reporting progress.
// Unknown counters stay in the original view for the comparison key and evidence.
func CanonicalChecked(view jsonsafe.Value) (json.RawMessage, error) {
	if view.Kind() != 'f' && view.Kind() != '{' {
		return nil, errors.New("expected false or an object")
	}
	canonical, err := response.CanonicalResult("eth_syncing", view)
	if err != nil {
		return nil, fmt.Errorf("invalid official progress fields: %w", err)
	}
	return canonical, nil
}
