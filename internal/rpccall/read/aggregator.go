// Package read resolves raw multi-source observations using method
// policies. It does not own connections or source health.
package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// DecodeGate bounds concurrent Heavy-tier JSON decoding across invocations.
type DecodeGate interface {
	Acquire(ctx context.Context) (func(), error)
}

// Aggregator is the small orchestration seam between pool and method policy.
type Aggregator struct {
	decodeGate     DecodeGate
	pool           *pool.Pool
	rec            observe.Recorder
	collectTimeout time.Duration
	// corrob is the construction-time adjudication rule, copied into each
	// invocation alongside its fixed voting membership.
	corrob adjudication.Corroboration
	// stage establishes the plan's required reference within this invocation.
	stage ReferenceStage
}

// Option tunes an Aggregator at construction time.
type Option func(*Aggregator)

// WithDecodeGate installs the shared Heavy-tier JSON decode gate.
func WithDecodeGate(gate DecodeGate) Option {
	return func(a *Aggregator) { a.decodeGate = gate }
}

// WithRecorder routes one observability event per aggregate decision into r.
func WithRecorder(r observe.Recorder) Option {
	return func(a *Aggregator) {
		if r != nil {
			a.rec = r
		}
	}
}

// WithCollectTimeout bounds the pool operation used by each aggregate call.
func WithCollectTimeout(timeout time.Duration) Option {
	return func(a *Aggregator) { a.collectTimeout = timeout }
}

// WithReferenceStage installs the reference establishment seam. The
// coordinator calls it for the plan's declared moving-tag requirement, so
// reference rounds share the aggregator's invocation.
func WithReferenceStage(stage ReferenceStage) Option {
	return func(a *Aggregator) {
		if stage != nil {
			a.stage = stage
		}
	}
}

func New(p *pool.Pool, corrob adjudication.Corroboration, opts ...Option) *Aggregator {
	a := &Aggregator{pool: p, corrob: corrob, rec: observe.Nop}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// ExecutePlan runs the same plan used to authorize and budget this request.
func (a *Aggregator) ExecutePlan(ctx context.Context, req rpc.Request, plan adjudication.ReadPlan, requireCorroboration bool, limits ReceiveLimits) (rpc.Decision, error) {
	if plan.Method != req.Method {
		return rpc.Decision{}, fmt.Errorf("read: method differs from execution plan: %w", rpc.ErrInvalidReadPlan)
	}
	ctx, cancel := pool.OperationContext(ctx)
	defer cancel()
	started := time.Now()
	members := a.pool.VotingMembers()
	state := &invocationState{
		ctx:                  ctx,
		plan:                 &plan,
		basis:                FreezeBasis(members, a.corrob),
		requireCorroboration: requireCorroboration,
		sourceCapture:        sourcecapture.FromContext(ctx),
		limits:               limits,
	}
	defer state.finalizeHealth()

	if err := a.checkReceiveLimits(state); err != nil {
		exit := a.requestFailureExit(state, started, req, err)
		return exit.decision, exit.err
	}
	if exit := a.planPreparePhase(state, started, req); exit != nil {
		return exit.decision, exit.err
	}
	if plan.ProjectReference != nil && state.reference != nil {
		if err := pool.ContextError(state.ctx); err != nil {
			exit := a.requestFailureExit(state, started, req, err)
			return exit.decision, exit.err
		}
		ref := state.reference.Clone()
		value, err := plan.ProjectReference(ref)
		decision := rpc.Decision{Status: ref.Status, Value: value, Reference: &ref, BlockRef: ref.Hash, Sources: ref.Sources, Adjudication: ref.Adjudication, Participants: ref.Participants, Support: ref.Support, Reject: ref.Reject, Faults: ref.Faults, SourceFaults: ref.SourceFaults, CollectionFaults: ref.CollectionFaults, Prepared: preparedRequest(req.Method, state.preparedJSON)}
		RecordRound(a.rec, started, req.Method, decision, err, nil, nil)
		return decision, err
	}
	a.observe(state, members)
	if exit := a.resolvePhase(state, started); exit != nil {
		return exit.decision, exit.err
	}
	decision, resolveErr := state.resolveValue()
	if state.collectErr != nil {
		resolveErr = errors.Join(state.collectErr, resolveErr)
	}
	return a.projectPhase(state, started, decision, resolveErr)
}

// preparedRequest snapshots the frozen request fact observed at the policy
// boundary. The wire and record use the same final frozen parameter slots.
func preparedRequest(method string, snapshot json.RawMessage) *rpc.PreparedRequest {
	return &rpc.PreparedRequest{Method: method, Params: snapshot}
}

func collectionFaultList(collectErr error) []error {
	if collectErr == nil {
		return nil
	}
	return []error{fmt.Errorf("collect: %w", collectErr)}
}
