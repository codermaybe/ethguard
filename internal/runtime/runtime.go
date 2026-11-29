// Package runtime assembles and owns the execution graph for one client.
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

// Runtime owns the assembled execution graph for one client.
type Runtime struct {
	pool           *pool.Pool
	corroboration  rpcengine.Corroboration
	reference      *ReferenceService
	plans          map[string]rpcengine.ReadPlan
	aggregator     *aggregator.Aggregator
	collectTimeout time.Duration
}

// Build assembles the method catalog, the reference stage, typed observation
// projectors, and the aggregator. Method binding lives here; the
// establishment algorithms remain owned by their respective modules. The
// default registry drives every registered read from its explicit execution
// plan. Business and strict reference reads consume the invocation's frozen
// rule; each requested tag retains its own common-path evidence.
func Build(in Inputs) (*Runtime, error) {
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
	return &Runtime{
		pool:           in.Pool,
		plans:          plans,
		corroboration:  in.Corroboration,
		reference:      NewReferenceService(stage, in.Corroboration),
		collectTimeout: in.CollectTimeout,
		aggregator: aggregator.New(in.Pool, in.Corroboration,
			aggregator.WithRecorder(in.Recorder),
			aggregator.WithCollectTimeout(in.CollectTimeout),
			aggregator.WithReferenceStage(stage),
			aggregator.WithPlans(plans),
			aggregator.WithProjectors(projectors)),
	}, nil
}
