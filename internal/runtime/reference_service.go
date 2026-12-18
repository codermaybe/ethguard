package runtime

import (
	"context"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/rpc"
)

// anchorMethodName is the internal registry key for the strict head read. It
// is what observability events name as the establishment call's method.
const anchorMethodName = "anchor"

// ReferenceService authorizes standalone queries, normalizes their moving tag,
// and freezes a fresh Basis. The shared stage establishes the reference with
// the standalone purpose; no business read or cross-call reference is reused.
type ReferenceService struct {
	stage *ReferenceStage
	rule  adjudication.Corroboration
}

// NewReferenceService builds a reference query service over the shared stage.
func NewReferenceService(stage *ReferenceStage, rule adjudication.Corroboration) *ReferenceService {
	return &ReferenceService{stage: stage, rule: rule}
}

// Establish establishes the standalone reference for the requested tag using
// the root's already-reserved receive ceilings. An empty tag defaults to
// "latest". Authorization precedes a new invocation and its basis.
func (s *ReferenceService) Establish(ctx context.Context, tag string, limits read.ReceiveLimits) (rpc.ReferenceEvidence, error) {
	stage, err := s.stage.boundedStage(ctx, limits)
	if err != nil {
		return rpc.ReferenceEvidence{}, err
	}
	// Bound arbitrary caller text before case conversion or diagnostic output.
	if len(tag) > len(string(rpc.ReferenceFinalized)) {
		return rpc.ReferenceEvidence{}, fmt.Errorf("anchor: tag length %d exceeds the moving-tag limit: %w", len(tag), rpc.ErrInvalidRequest)
	}
	var kind rpc.ReferenceKind
	switch strings.ToLower(tag) {
	case "", string(rpc.ReferenceLatest):
		kind = rpc.ReferenceLatest
	case string(rpc.ReferenceSafe):
		kind = rpc.ReferenceSafe
	case string(rpc.ReferenceFinalized):
		kind = rpc.ReferenceFinalized
	default:
		return rpc.ReferenceEvidence{}, fmt.Errorf("anchor: tag %q is not an anchorable moving tag: %w", tag, rpc.ErrInvalidRequest)
	}
	basis := read.FreezeBasis(stage.pool.VotingMembers(), s.rule)
	evidence, err := stage.establish(ctx, basis, rpc.ReferenceRequest{Kind: kind}, adjudication.ReferencePurposeStandaloneAnchor)
	if evidence == nil {
		if err == nil {
			err = fmt.Errorf("anchor: establishment completed without evidence: %w", rpc.ErrReferenceRequired)
		}
		return rpc.ReferenceEvidence{}, err
	}
	return *evidence, err
}
