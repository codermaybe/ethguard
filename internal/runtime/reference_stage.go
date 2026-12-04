package runtime

import (
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// ReferenceStageConfig carries the establishment configuration shared by one
// client's reference stage.
type ReferenceStageConfig struct {
	Pool     *pool.Pool
	Timeout  time.Duration
	Recorder observe.Recorder
	// ResponseLimit is the internal per-response wire ceiling for reference
	// heads and ancestor lookups. Zero keeps the transport's existing default.
	// This guard alone does not reserve the reference round's memory budget.
	ResponseLimit  int64
	ProcessingGate adjudication.ProcessingGate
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
	strict := NewStrictHeadEstablishment(cfg.Pool, cfg.Recorder, cfg.Timeout)
	strict.responseLimit = cfg.ResponseLimit
	strict.processing = cfg.ProcessingGate
	return &ReferenceStage{pool: cfg.Pool, strict: strict}
}

var _ read.ReferenceStage = (*ReferenceStage)(nil)
var _ read.BoundedReferenceStage = (*ReferenceStage)(nil)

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

// Establish performs the reference rounds for the declared kind and returns
// the evidence those rounds formed, whether or not the establishment
// succeeded: the caller attaches success evidence to the invocation, and a
// failed round's evidence stays visible to the decision.
func (s *ReferenceStage) Establish(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest) (*rpc.ReferenceEvidence, error) {
	return s.establish(ctx, invocation, request, adjudication.ReferencePurposeBusiness)
}

// EstablishBounded uses the root's already-reserved receive ceilings. The
// shallow copies are invocation-local; concurrent calls and the ordinary
// standalone reference service keep their own immutable configuration.
func (s *ReferenceStage) EstablishBounded(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest, limits read.ReceiveLimits) (*rpc.ReferenceEvidence, error) {
	if limits == (read.ReceiveLimits{}) {
		return s.Establish(ctx, invocation, request)
	}
	collector := sourcecapture.CollectorFromContext(ctx)
	invocationCollector, concrete := invocation.Capture().(*sourcecapture.Capture)
	if collector != limits.EvidenceCollector || invocationCollector != collector || (!concrete && invocation.Capture() != nil) {
		return nil, fmt.Errorf("reference: evidence collector is not declared by this root: %w", transport.ErrBoundedReadUnsupported)
	}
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
	if sourcecapture.CollectorFromContext(ctx) != limits.EvidenceCollector {
		return nil, fmt.Errorf("reference: evidence collector is not declared by this root: %w", transport.ErrBoundedReadUnsupported)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.pool.CheckBoundedRead(limits.ResponseLimit, limits.IdentityResponseLimit); err != nil {
		return nil, err
	}
	if limits.ReferenceResponseLimit < 0 {
		return nil, fmt.Errorf("reference: negative response ceiling: %w", rpc.ErrInvalidRequest)
	}
	if err := s.pool.CheckBoundedRead(limits.ReferenceCeiling(), limits.IdentityResponseLimit); err != nil {
		return nil, err
	}
	strict := *s.strict
	strict.responseLimit = limits.ReferenceCeiling()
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
	// The reference rounds address exactly the invocation's frozen basis. A
	// member removed from the pool since the basis froze stays resolvable as
	// a closed source and fails closed inside the round.
	members, err := s.basisSources(invocation.Basis())
	if err != nil {
		return nil, err
	}
	var (
		ref        rpc.ReferenceEvidence
		emissions  []pool.Emission
		collectErr error
	)
	switch request.Kind {
	case rpc.ReferenceLatest, rpc.ReferenceSafe, rpc.ReferenceFinalized, rpc.ReferenceHeight:
		// The strict level rides the shared establishment engine: same
		// members, same snapshot, same assembly as the facade's resolver
		// service.
		snapshot := invocation.Basis().Corroboration
		round, roundErr := s.strict.establish(ctx, members, snapshot, request.Spelling(), purpose)
		ref, emissions, err = round.reference, round.emissions, roundErr
		collectErr = round.collectErr
	default:
		err = fmt.Errorf("reference: unknown reference kind %q: %w", request.Kind, rpc.ErrInvalidRequest)
	}
	if collectErr != nil || emissions != nil {
		// The raw responses of the round stay on the invocation's own trail,
		// exactly the records the pipeline's collect phase would keep.
		captureEmission(ctx, s.strict.processing, invocation, emissions, collectErr)
	}
	// The evidence records the requested tag: latest rides as the default
	// reference with no tag, every other level names itself.
	ref.Tag = taggedOriginTag(request.Spelling())
	if err == nil {
		err = func() error {
			release, gateErr := acquireProcessing(ctx, s.strict.processing)
			if gateErr != nil {
				return gateErr
			}
			defer release()
			return adjudication.ValidateReferenceEvidence(purpose, invocation.Basis(), request.Spelling(), ref)
		}()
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
	// established reference on the same basis, and the caller attaches it to
	// the invocation exactly once.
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
// into the invocation's own raw-data collector, so a stage inside a business
// invocation keeps the same raw trail the pipeline's collect phase keeps.
func captureEmission(ctx context.Context, gate adjudication.ProcessingGate, invocation adjudication.Invocation, emissions []pool.Emission, collectErr error) {
	capture := invocation.Capture()
	if capture == nil {
		return
	}
	record := capture.Record
	if controlled, ok := capture.(*sourcecapture.Capture); ok {
		if controlled == nil {
			return
		}
		record = func(stage, method string, source rpc.SourceRef, raw []byte, errText string) {
			recordReferenceEvidence(ctx, gate, controlled, stage, method, source, raw, errText)
		}
	}
	for _, emission := range emissions {
		errText := ""
		if err := emission.Response.Err(); err != nil {
			errText = err.Error()
		}
		value := emission.Response.Answer.Result
		record("response", anchorMethodName, emission.Src.Ref(), value, errText)
	}
	if collectErr != nil {
		record("collect", anchorMethodName, rpc.SourceRef{}, nil, collectErr.Error())
	}
}

// Callers render arbitrary errors before borrowing D. A canceled optional
// capture records only a drop, without replacing the reference's business cause.
func recordReferenceEvidence(ctx context.Context, gate adjudication.ProcessingGate, capture *sourcecapture.Capture, stage, method string, source rpc.SourceRef, raw []byte, errText string) {
	if capture == nil {
		return
	}
	scope, err := adjudication.BeginProcessing(ctx, gate)
	if err != nil {
		capture.Drop()
		return
	}
	defer scope.Close()
	capture.Record(stage, method, source, raw, errText)
}
