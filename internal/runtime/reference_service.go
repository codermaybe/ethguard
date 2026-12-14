package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
)

// anchorMethodName is the internal registry key for the strict head read. It
// is what observability events name as the establishment call's method.
const anchorMethodName = "anchor"

// Anchor comparison uses the canonical head encoder, but the anchor decision
// is an internal reference observation and must preserve the winning source's
// wire spelling. The request path lowercases the derived hash separately.
func restoreAnchorSourceValue(d rpc.Decision, obs []rpc.Observation) rpc.Decision {
	if (d.Status != rpc.Corroborated && d.Status != rpc.Forwarded) || d.Representative.ID == "" {
		return d
	}
	for _, item := range obs {
		if item.Source.ID == d.Representative.ID {
			d.Value = append(json.RawMessage(nil), item.Response.Answer.Result...)
			break
		}
	}
	return d
}

func blockRefFromDecision(d rpc.Decision) (string, uint64, error) {
	var head struct {
		Number string `json:"number"`
		Hash   string `json:"hash"`
	}
	if err := json.Unmarshal(d.Value, &head); err != nil || len(head.Hash) < 3 {
		return "", 0, fmt.Errorf("winning anchor carries no hash: %w", rpc.ErrMalformedResponse)
	}
	height, err := rpc.ParseHexQuantity(head.Number)
	if err != nil {
		return "", 0, fmt.Errorf("invalid anchor height: %w", rpc.ErrMalformedResponse)
	}
	return strings.ToLower(head.Hash), height, nil
}

// ReferenceService establishes standalone references through the client's
// shared stage. The stage owns tag routing and candidate/confirmation rules;
// the service supplies the construction-time rule and a fresh invocation.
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
	invocation := facadeInvocation(ctx, stage.memberRefs(), s.rule)
	evidence, err := stage.establish(ctx, invocation, rpc.ReferenceRequest{Kind: kind}, adjudication.ReferencePurposeStandaloneAnchor)
	return referenceServiceResult(evidence, err)
}

func referenceServiceResult(evidence *rpc.ReferenceEvidence, err error) (rpc.ReferenceEvidence, error) {
	if err != nil {
		if evidence == nil {
			return rpc.ReferenceEvidence{}, err
		}
		return *evidence, err
	}
	if evidence == nil {
		return rpc.ReferenceEvidence{}, fmt.Errorf("anchor: establishment completed without evidence: %w", rpc.ErrReferenceRequired)
	}
	return *evidence, nil
}

// facadeInvocation freezes one facade establishment's basis: the pool's
// current voting members and the service's adjudication snapshot. Freshness
// is per call, so the invocation is created and completed within one
// establish round. When the operation's context carries a material
// capture, the round's raw responses record into it — the establishment
// is this call's material like any other source round.
func facadeInvocation(ctx context.Context, refs []rpc.SourceRef, snap adjudication.Corroboration) adjudication.Invocation {
	opts := []adjudication.InvocationOption(nil)
	if sourceCapture := sourcecapture.FromContext(ctx); sourceCapture != nil {
		opts = []adjudication.InvocationOption{adjudication.WithInvocationCapture(sourceCapture)}
	}
	return adjudication.NewInvocation(adjudication.NewInvocationID(), adjudication.FreezeBasis(refs, snap), opts...)
}
