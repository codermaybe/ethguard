package read

import (
	"github.com/codermaybe/ethguard/rpc"
)

// recordEvidence writes one stage record to the invocation's capture when active.
func (state *invocationState) recordEvidence(stage, method string, source rpc.SourceRef, raw []byte, errText string) {
	if state.sourceCapture == nil {
		return
	}
	state.sourceCapture.Record(stage, method, source, raw, errText)
}
