package read

import (
	"context"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// recordEvidence borrows a short pure-processing segment. Error rendering must
// already have finished outside D; losing optional processing changes only the
// capture's counters, never the source's response or the business error.
func (state *invocationState) recordEvidence(ctx context.Context, stage, method string, source rpc.SourceRef, raw []byte, errText string) {
	if state.sourceCapture == nil {
		return
	}
	scope, err := adjudication.BeginProcessing(ctx, state.processingGate)
	if err != nil {
		state.sourceCapture.Drop()
		return
	}
	defer scope.Close()
	state.sourceCapture.Record(stage, method, source, raw, errText)
}

// recordEvidenceInScope reuses the caller's existing processing segment after
// Outside has returned. A network error can coexist with a successful Resume,
// so its presence does not tell us whether D was restored. Resume is idempotent.
func (state *invocationState) recordEvidenceInScope(scope *adjudication.ProcessingScope, stage, method string, source rpc.SourceRef, raw []byte, errText string) {
	if state.sourceCapture == nil {
		return
	}
	if err := scope.Resume(); err != nil {
		state.sourceCapture.Drop()
		return
	}
	state.sourceCapture.Record(stage, method, source, raw, errText)
}
