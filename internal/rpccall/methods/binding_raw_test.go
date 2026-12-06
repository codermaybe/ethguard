package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func bindRawForTest(bind func(context.Context, rpc.Request, *rpc.ReferenceEvidence, jsonsafe.Value, rpc.AdmissionCaller) error, ctx context.Context, req rpc.Request, ref *rpc.ReferenceEvidence, raw json.RawMessage, call rpc.AdmissionCaller) error {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	return bind(ctx, req, ref, view, call)
}
