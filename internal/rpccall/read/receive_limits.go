package read

import (
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// ReceiveLimits is the root owner's immutable receive ceiling for one call.
// Business and identity ceilings must be positive for a bounded call. The zero value preserves
// ordinary execution. These limits are not proof of resource admission.
type ReceiveLimits struct {
	Request                 adjudication.RequestLimits
	FieldAggregation        adjudication.FieldAggregationLimits
	ResponseLimit           int64
	IdentityResponseLimit   int64
	ReferenceResponseLimit  int64
	DependencyResponseLimit int64
	// MaxRetainedResponseBytes bounds the conservative cumulative successful
	// chunks of one source-local composite read. Zero keeps ordinary behavior.
	MaxRetainedResponseBytes int64
	// EvidenceCollector is the exact collector declared by consumeCall for
	// this root, including zero-retention shells. A context pointer alone is
	// not admission. Direct internal Aggregator callers own their declaration.
	EvidenceCollector *sourcecapture.Capture
}

// checkFullDiagnosticsDeclaration runs before voting-basis capture. A root
// declares all full-diagnostic work before request freezing or network I/O;
// merely supplying limits never turns on the internal diagnostics option.
func (a *Aggregator) checkFullDiagnosticsDeclaration(limits ReceiveLimits) error {
	if limits == (ReceiveLimits{}) {
		return nil
	}
	if err := limits.FieldAggregation.Validate(); err != nil {
		return err
	}
	declared := limits.FieldAggregation != (adjudication.FieldAggregationLimits{})
	if a.fullCoreDiagnostics != declared {
		return fmt.Errorf("rpc: full diagnostics option and reservation must agree: %w", transport.ErrBoundedReadUnsupported)
	}
	if declared {
		_, err := adjudication.FieldAggregationWorksetBytes(limits.FieldAggregation, a.pool.Len(), max(limits.ResponseLimit, limits.MaxRetainedResponseBytes))
		return err
	}
	return nil
}

func (l ReceiveLimits) ReferenceCeiling() int64 {
	if l.ReferenceResponseLimit != 0 {
		return l.ReferenceResponseLimit
	}
	return l.ResponseLimit
}

func (l ReceiveLimits) DependencyCeiling() int64 {
	if l.DependencyResponseLimit != 0 {
		return l.DependencyResponseLimit
	}
	return l.ResponseLimit
}

func (l ReceiveLimits) validateAdditional() error {
	if l.ReferenceResponseLimit < 0 || l.ReferenceResponseLimit > jsonsafe.MaxBodyBytes ||
		l.DependencyResponseLimit < 0 || l.DependencyResponseLimit > jsonsafe.MaxBodyBytes || l.MaxRetainedResponseBytes < 0 {
		return fmt.Errorf("rpc: invalid reference/dependency/retained response limits: %w", rpc.ErrInvalidRequest)
	}
	return nil
}

func (a *Aggregator) checkReferenceCapability(state *invocationState, req rpc.Request) error {
	if state.limits == (ReceiveLimits{}) {
		return nil
	}
	if _, needed := state.plan.ReferenceRequirement(state.plan.ApplyReferenceDefault(req)); needed {
		if _, ok := a.stage.(BoundedReferenceStage); !ok {
			return fmt.Errorf("rpc: reference stage has no bounded establishment contract: %w", transport.ErrBoundedReadUnsupported)
		}
	}
	return nil
}

// checkReceiveLimits runs before preparation, serialization or reference I/O.
// Runtime owns admission; this check prevents an unsupported read shape from
// bypassing bounded reception through a reference or method callback.
func (a *Aggregator) checkReceiveLimits(state *invocationState, req rpc.Request) error {
	if state.limits == (ReceiveLimits{}) {
		return nil
	}
	if err := state.ctx.Err(); err != nil {
		return err
	}
	if err := state.limits.validateAdditional(); err != nil {
		return err
	}
	if err := a.pool.CheckBoundedRead(state.limits.ResponseLimit, state.limits.IdentityResponseLimit); err != nil {
		return err
	}
	switch state.plan.Workload {
	case adjudication.WorkloadQuantityNoParams:
		if len(req.Params) != 0 {
			return fmt.Errorf("rpc: quantity workload requires no parameters: %w", rpc.ErrInvalidRequest)
		}
	case adjudication.WorkloadSmall, adjudication.WorkloadDynamic, adjudication.WorkloadHeavy:
		if state.limits.MaxRetainedResponseBytes <= 0 {
			return fmt.Errorf("rpc: declared workload requires a retained-response ceiling: %w", rpc.ErrInvalidRequest)
		}
		if err := state.checkRequestInput(req); err != nil {
			return err
		}
	default:
		return fmt.Errorf("rpc: read has no supported workload declaration: %w", transport.ErrBoundedReadUnsupported)
	}
	if err := a.checkReferenceCapability(state, req); err != nil {
		return err
	}
	return state.plan.ValidateExecution()
}

func (state *invocationState) checkRequestInput(req rpc.Request) error {
	if state.limits.Request == (adjudication.RequestLimits{}) {
		return nil
	}
	facts, err := adjudication.CheckRequestInput(req.Params, state.limits.Request)
	if err != nil {
		return err
	}
	if state.plan.RequestFacts != nil {
		extra, err := state.plan.RequestFacts(req)
		if err != nil {
			return err
		}
		if extra.Items > state.limits.Request.MaxItems-facts.Items || extra.Dependencies > state.limits.Request.MaxDependencies {
			return fmt.Errorf("rpc: prepared request shape exceeds reserved workset: %w", rpc.ErrMemoryBudget)
		}
	}
	return nil
}
