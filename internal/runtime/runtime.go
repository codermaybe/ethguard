// Package runtime assembles and owns the execution graph for one client.
package runtime

import (
	"fmt"
	"sync/atomic"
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
	MaxMemoryBytes uint64
}

// Runtime owns the assembled execution graph for one client.
type Runtime struct {
	pool           *pool.Pool
	corroboration  adjudication.Corroboration
	reference      *ReferenceService
	aggregator     *read.Aggregator
	plans          map[string]adjudication.ReadPlan
	collectTimeout time.Duration
	limiter        *Limiter
	decodeGate     *decodeGate
	subBytes       atomic.Int64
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
	r := &Runtime{
		pool:       in.Pool,
		limiter:    NewLimiter(in.MaxMemoryBytes),
		decodeGate: newDecodeGate(),
	}
	stage := NewReferenceStage(ReferenceStageConfig{
		Pool:     in.Pool,
		Timeout:  in.CollectTimeout,
		Recorder: in.Recorder,
	})
	plans, err := buildMethodRegistry(methods.Specs())
	if err != nil {
		return nil, fmt.Errorf("runtime: %w", err)
	}
	r.plans = plans
	r.corroboration = in.Corroboration
	r.reference = NewReferenceService(stage, in.Corroboration)
	r.collectTimeout = in.CollectTimeout
	r.aggregator = read.New(in.Pool, in.Corroboration,
		read.WithRecorder(in.Recorder),
		read.WithDecodeGate(r.decodeGate),
		read.WithCollectTimeout(in.CollectTimeout),
		read.WithReferenceStage(stage),
	)
	return r, nil
}

// buildMethodRegistry validates and installs each declaration once.
func buildMethodRegistry(declarations []adjudication.ReadPlan) (map[string]adjudication.ReadPlan, error) {
	plans := make(map[string]adjudication.ReadPlan, len(declarations))
	for _, plan := range declarations {
		if _, exists := plans[plan.Method]; exists {
			return nil, fmt.Errorf("duplicate read method %q", plan.Method)
		}
		if err := plan.ValidateExecution(); err != nil {
			return nil, fmt.Errorf("plan for %s: %w", plan.Method, err)
		}
		switch plan.Workload {
		case adjudication.WorkloadSmall, adjudication.WorkloadDynamic, adjudication.WorkloadHeavy:
		default:
			return nil, fmt.Errorf("plan for %s has no supported workload", plan.Method)
		}
		plans[plan.Method] = plan
	}
	for _, descriptor := range methods.Catalog() {
		if descriptor.Kind == methods.RegisteredMethod {
			if _, exists := plans[descriptor.Name]; !exists {
				return nil, fmt.Errorf("registered method %q has no execution plan", descriptor.Name)
			}
		}
	}
	return plans, nil
}
