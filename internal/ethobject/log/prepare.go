package log

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// PrepareResponse borrows one checked list through request binding and
// canonical encoding. Source aliases never replace official members.
func PrepareResponse(req rpc.Request, raw json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	return PrepareResponseChecked(req, view)
}

// PrepareResponseChecked binds and encodes one complete safety-checked view.
func PrepareResponseChecked(req rpc.Request, view jsonsafe.Value) (json.RawMessage, error) {
	if err := ValidateResponseChecked(req, view); err != nil {
		return nil, err
	}
	return response.CanonicalResult("eth_getLogs", view)
}
