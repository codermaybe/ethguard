package runtime

import (
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// ReferenceStageConfig carries the establishment configuration shared by one
// client's reference stage.
type ReferenceStageConfig struct {
	Pool     *pool.Pool
	Timeout  time.Duration
	Recorder observe.Recorder
}

// ReferenceStage implements the aggregator-owned establishment seam over the
// shared common-path selection algorithm. One stage is constructed per client; each
// establishment runs on the invoking invocation's frozen basis, so the
// reference rounds and the business round share members, thresholds, and
// error assembly — the same assembly the facade's resolver service runs,
// because both drive one StrictHeadEstablishment. Establishment failure
// returns the evidence the rounds formed beside the error: the caller keeps
// that evidence visible to the decision and never starts the business
// fan-out without its reference.
type ReferenceStage struct {
	pool   *pool.Pool
	strict *StrictHeadEstablishment
}

// NewReferenceStage builds the client's common-path reference stage.
func NewReferenceStage(cfg ReferenceStageConfig) *ReferenceStage {
	return &ReferenceStage{pool: cfg.Pool, strict: NewStrictHeadEstablishment(cfg.Pool, cfg.Recorder, cfg.Timeout)}
}

var _ read.ReferenceStage = (*ReferenceStage)(nil)

// memberRefs freezes the pool's current voting membership as the basis refs
// one facade establishment runs against.
func (s *ReferenceStage) memberRefs() []rpc.SourceRef {
	members := s.pool.VotingMembers()
	refs := make([]rpc.SourceRef, 0, len(members))
	for _, member := range members {
		refs = append(refs, member.Ref())
	}
	return refs
}

// Establish performs the reference rounds for the declared kind using the
// root's already-reserved receive ceilings and returns the evidence those
// rounds formed, whether or not the establishment succeeded: the caller
// owns success evidence in its read state, and a failed round's evidence
// stays visible to the decision.
func (s *ReferenceStage) Establish(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest, limits read.ReceiveLimits) (*rpc.ReferenceEvidence, error) {
	if !request.IsValid() {
		return nil, fmt.Errorf("reference: unknown reference kind %q: %w", request.Kind, rpc.ErrInvalidRequest)
	}
	bounded, err := s.boundedStage(ctx, limits)
	if err != nil {
		return nil, err
	}
	return bounded.establish(ctx, invocation, request, adjudication.ReferencePurposeBusiness)
}

// boundedStage checks the root before any facade basis is copied. Both the
// business seam and standalone anchors use this same immutable stage copy;
// their caller still supplies the distinct establishment purpose.
func (s *ReferenceStage) boundedStage(ctx context.Context, limits read.ReceiveLimits) (*ReferenceStage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.pool.CheckBoundedRead(limits.ResponseLimit, limits.IdentityResponseLimit); err != nil {
		return nil, err
	}
	if limits.ReferenceResponseLimit < 0 {
		return nil, fmt.Errorf("reference: negative response ceiling: %w", rpc.ErrInvalidRequest)
	}
	// The fleet has already accepted both ceilings. Only a larger reference
	// override can exceed a member's connection limit.
	ceiling := limits.ReferenceCeiling()
	if ceiling > max(limits.ResponseLimit, limits.IdentityResponseLimit) {
		if err := s.pool.CheckBoundedRead(ceiling, limits.IdentityResponseLimit); err != nil {
			return nil, err
		}
	}
	strict := *s.strict
	strict.responseLimit = ceiling
	strict.identityResponseLimit = limits.IdentityResponseLimit
	bounded := *s
	bounded.strict = &strict
	return &bounded, nil
}

func (s *ReferenceStage) establish(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest, purpose adjudication.ReferencePurpose) (*rpc.ReferenceEvidence, error) {
	ctx, cancel := pool.OperationContext(ctx)
	defer cancel()
	if !request.IsValid() {
		return nil, fmt.Errorf("reference: unknown reference kind %q: %w", request.Kind, rpc.ErrInvalidRequest)
	}
	// The same frozen basis drives collection and evidence validation.
	basis := invocation.Basis()
	members, err := s.basisSources(basis)
	if err != nil {
		return nil, err
	}
	spelling := request.Spelling()
	round, err := s.strict.establish(ctx, members, basis.Corroboration, spelling, purpose)
	if round.collectErr != nil || round.emissions != nil {
		captureEmission(invocation, round.emissions, round.collectErr)
	}
	ref := round.reference
	// The evidence records the requested tag: latest rides as the default
	// reference with no tag, every other level names itself.
	ref.Tag = taggedOriginTag(spelling)
	if err == nil {
		err = adjudication.ValidateReferenceEvidence(purpose, basis, spelling, ref)
	}
	if err != nil {
		// A failed establishment hands back the evidence it formed: the
		// caller keeps it visible to the decision and never starts the
		// business fan-out. The evidence records the requested tag; the
		// caller's wrapper owns the "anchor:" prefix.
		return &ref, err
	}
	if request.RangeEnd != nil {
		end, endErr := s.establish(ctx, invocation, *request.RangeEnd, purpose)
		ref.RangeEnd = end
		if endErr != nil {
			return &ref, endErr
		}
		if end.Height < ref.Height {
			return &ref, fmt.Errorf("%w: range begins after its frozen upper endpoint", rpc.ErrInvalidRequest)
		}
	}
	// The evidence is the caller's: the business read resolves against the
	// established reference on the same basis and holds the evidence in its
	// own read state.
	return &ref, nil
}

// basisSources resolves the invocation's frozen basis against the pool, so
// every round addresses exactly the voting basis and nothing else. Unknown
// members fail before any network round starts.
func (s *ReferenceStage) basisSources(basis adjudication.Basis) ([]*pool.Source, error) {
	members := make([]*pool.Source, 0, basis.Size())
	for _, member := range basis.Members {
		source, ok := s.pool.SourceByID(member.ID)
		if !ok {
			return nil, fmt.Errorf("reference: voting member %q is not registered: %w", member.ID, rpc.ErrInvalidRequest)
		}
		members = append(members, source)
	}
	return members, nil
}

// captureEmission records the round's raw responses and the collection error
// into the invocation's own raw-data capture, so a stage inside a business
// invocation keeps the same raw trail the pipeline's collect phase keeps.
func captureEmission(invocation adjudication.Invocation, emissions []pool.Emission, collectErr error) {
	capture := invocation.Capture()
	if capture == nil {
		return
	}
	for _, emission := range emissions {
		errText := ""
		if err := emission.Response.Err(); err != nil {
			errText = err.Error()
		}
		value := emission.Response.Answer.Result
		capture.Record("response", anchorMethodName, emission.Src.Ref(), value, errText)
	}
	if collectErr != nil {
		capture.Record("collect", anchorMethodName, rpc.SourceRef{}, nil, collectErr.Error())
	}
}
