// Package runtime assembles and owns the execution graph for one client.
package runtime

import (
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
)

// Inputs are the non-business dependencies required to assemble one client
// runtime. The reference stage is constructed here; method policies receive
// its consumption-only anchor readers.
type Inputs struct {
	Pool           *pool.Pool
	Recorder       observe.Recorder
	CollectTimeout time.Duration
	Corroboration  adjudication.Corroboration
	// CallMemory supplies the workset admission policy; nil leaves enforcement
	// disabled. Build owns a copy. Compose selects the public memory mode.
	CallMemory *CallMemoryPolicy
}

// Runtime owns the assembled execution graph for one client.
type Runtime struct {
	pool              *pool.Pool
	corroboration     adjudication.Corroboration
	reference         *ReferenceService
	plans             map[string]adjudication.ReadPlan
	aggregator        *read.Aggregator
	collectTimeout    time.Duration
	callPolicy        *CallMemoryPolicy
	observationPolicy *CallMemoryPolicy
	callMemory        *memoryBudget
	processing        adjudication.ProcessingGate
}

// Build assembles the method catalog, the reference stage and the aggregator. Method binding lives here; the
// establishment algorithms remain owned by their respective modules. The
// default registry drives every registered read from its explicit execution
// plan. Business and strict reference reads consume the invocation's frozen
// rule; each requested tag retains its own common-path evidence.
func Build(in Inputs) (*Runtime, error) {
	if in.Pool == nil {
		return nil, fmt.Errorf("runtime: nil pool")
	}
	r := &Runtime{pool: in.Pool}
	if err := r.initCallMemory(in.CallMemory); err != nil {
		return nil, err
	}
	stage := NewReferenceStage(ReferenceStageConfig{
		Pool:           in.Pool,
		Timeout:        in.CollectTimeout,
		Recorder:       in.Recorder,
		ProcessingGate: r.processing,
	})
	// The plan registry is assembled from the frozen MethodSpec inventory:
	// one explicit plan per registered method. The coverage gate holds the
	// catalog to its plans; a method
	// without a plan cannot fall through to transparent forwarding.
	plans, err := buildMethodRegistry()
	if err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	if err := methods.ValidatePlanCoverage(plans); err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	r.plans = plans
	r.corroboration = in.Corroboration
	r.reference = NewReferenceService(stage, in.Corroboration)
	r.collectTimeout = in.CollectTimeout
	readOptions := []read.Option{
		read.WithRecorder(in.Recorder),
		read.WithProcessingGate(r.processing),
		read.WithCollectTimeout(in.CollectTimeout),
		read.WithReferenceStage(stage),
		read.WithPlans(plans),
	}
	r.aggregator = read.New(in.Pool, in.Corroboration, readOptions...)
	if err := r.attachConnectionMemory(); err != nil {
		return nil, err
	}
	return r, nil
}

// The method registry is the ReadPlan registry of the default composition:
// one explicit execution plan per registered read method, compiled from the
// frozen spec inventory. A spec that cannot compose fails the build, so a
// method that lost its plan can never fall through to transparent
// forwarding.

// buildMethodRegistry compiles the registered catalog into execution plans.
func buildMethodRegistry() (map[string]adjudication.ReadPlan, error) {
	plans := make(map[string]adjudication.ReadPlan, len(methods.Specs()))
	for _, spec := range methods.Specs() {
		plan, err := methods.CompilePlan(spec)
		if err != nil {
			return nil, fmt.Errorf("plan for %s: %w", spec.Method, err)
		}
		plans[spec.Method] = plan
	}
	return plans, nil
}
