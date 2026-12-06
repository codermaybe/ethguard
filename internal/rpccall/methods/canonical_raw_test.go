package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// processCanonicalRawForTest models the response safety boundary which now
// supplies checked views to canonical processors in production.
func processCanonicalRawForTest(ctx context.Context, process adjudication.CanonicalProcessor, req rpc.Request, raw json.RawMessage, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	return process(ctx, req, view, call)
}
