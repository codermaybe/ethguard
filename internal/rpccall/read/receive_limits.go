package read

import (
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// ReceiveLimits is the root owner's immutable receive ceiling for one call.
// A bounded call declares its request limits, response ceilings and retained
// response limit. These limits are not proof of resource admission.
type ReceiveLimits struct {
	Request                 adjudication.RequestLimits
	ResponseLimit           int64
	IdentityResponseLimit   int64
	ReferenceResponseLimit  int64
	DependencyResponseLimit int64
	// MaxRetainedResponseBytes bounds the conservative cumulative successful
	// chunks of one source-local composite read.
	MaxRetainedResponseBytes int64
}

// TestReceiveLimits returns generous valid ReceiveLimits suitable for tests.
func TestReceiveLimits() ReceiveLimits {
	return ReceiveLimits{
		Request: adjudication.RequestLimits{
			MaxBytes:        1 << 20,
			MaxItems:        16384,
			MaxDepth:        32,
			MaxDependencies: 1024,
		},
		ResponseLimit:            8 << 20,
		IdentityResponseLimit:    4 << 10,
		ReferenceResponseLimit:   1 << 20,
		DependencyResponseLimit:  8 << 20,
		MaxRetainedResponseBytes: 32 << 20,
	}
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

// checkReceiveLimits runs before preparation, serialization or reference I/O.
// Runtime owns admission; this check prevents an unsupported read shape from
// bypassing bounded reception through a reference or method callback.
func (a *Aggregator) checkReceiveLimits(state *invocationState) error {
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
	case adjudication.WorkloadSmall, adjudication.WorkloadDynamic, adjudication.WorkloadHeavy:
		if err := state.limits.Request.Validate(); err != nil {
			return err
		}
		if state.limits.MaxRetainedResponseBytes <= 0 {
			return fmt.Errorf("rpc: declared workload requires a retained-response ceiling: %w", rpc.ErrInvalidRequest)
		}
	default:
		return fmt.Errorf("rpc: read has no supported workload declaration: %w", transport.ErrBoundedReadUnsupported)
	}
	return state.plan.ValidateExecution()
}

func (state *invocationState) checkRequestInput(frozen *adjudication.FrozenRequest) error {
	req := frozen.Request()
	facts, err := adjudication.CheckRequestInput(req.Params, state.limits.Request)
	if err != nil {
		return err
	}
	// Items include object keys. A count above the document limit might still
	// fit, so validate the changed snapshot against the exact JSON value count.
	if facts.Items > jsonsafe.MaxValues {
		if _, _, err := frozen.Wire(); err != nil {
			return err
		}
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
