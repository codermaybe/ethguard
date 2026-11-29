// Package runtime owns the production composition of the source pool with its
// transport dialers, the corroboration policy, the reference establishment
// stage, the RPC method catalog, typed observation projectors, and the
// aggregate execution pipeline.
//
// It deliberately does not expose a public client. The ethguard facade parses
// business options and hands them to Compose; method binding, the reference
// stage, and the anchor readers all live here, which makes the assembly
// visible in the single Composition Root: method policies receive
// consumption-only anchor readers bound to the stage, so no method holds a
// callback that fans out its own network round.
package runtime

import (
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/aggregator"
	"github.com/codermaybe/ethguard/internal/methods"
	"github.com/codermaybe/ethguard/internal/pool"
	"github.com/codermaybe/ethguard/internal/rpcengine"
	"github.com/codermaybe/ethguard/observe"
)

// Inputs are the non-business dependencies required to assemble one client
// runtime. The reference stage is constructed here; method policies receive
// its consumption-only anchor readers.
type Inputs struct {
	Pool           *pool.Pool
	Recorder       observe.Recorder
	CollectTimeout time.Duration
	Corroboration  rpcengine.Corroboration
}

// Bundle is the internal execution graph consumed by the root facade. It is
// intentionally data-only: callers still use the facade's public Client.
// Build preserves the explicit corroboration rule used by its aggregator;
// Compose also fills the pool and standalone reference service.
type Bundle struct {
	Pool          *pool.Pool
	Corroboration rpcengine.Corroboration
	Reference     *ReferenceService
	Plans         map[string]rpcengine.ReadPlan
	Aggregator    *aggregator.Aggregator
	Stage         *ReferenceStage
}

// Build assembles the method catalog, the reference stage, typed observation
// projectors, and the aggregator. Method binding lives here; the
// establishment algorithms remain owned by their respective modules. The
// default registry drives every registered read from its explicit execution
// plan. Business and strict reference reads consume the invocation's frozen
// rule; each requested tag retains its own common-path evidence.
func Build(in Inputs) (*Bundle, error) {
	if in.Pool == nil {
		return nil, fmt.Errorf("runtime: nil pool")
	}
	stage := NewReferenceStage(ReferenceStageConfig{
		Pool:     in.Pool,
		Timeout:  in.CollectTimeout,
		Recorder: in.Recorder,
	})
	// The plan registry is assembled from the frozen MethodSpec inventory:
	// one explicit plan per registered method, and the projector binding the
	// plan's name. The coverage gate holds the catalog to its plans; a method
	// without a plan cannot fall through to transparent forwarding.
	plans, err := buildMethodRegistry()
	if err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	if err := methods.ValidatePlanCoverage(plans); err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	projectors, err := buildProjectorRegistry()
	if err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	return &Bundle{
		Plans:         plans,
		Corroboration: in.Corroboration,
		Aggregator: aggregator.New(in.Pool, in.Corroboration,
			aggregator.WithRecorder(in.Recorder),
			aggregator.WithCollectTimeout(in.CollectTimeout),
			aggregator.WithReferenceStage(stage),
			aggregator.WithPlans(plans),
			aggregator.WithProjectors(projectors)),
		Stage: stage,
	}, nil
}
