// Package runtime assembles and owns the execution graph for one client.
package runtime

import (
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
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
	// FullCoreDiagnostics is an internal opt-in. Controlled construction
	// requires every configured workset to declare its complete extra work.
	FullCoreDiagnostics bool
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
	r := &Runtime{pool: in.Pool}
	if err := r.initCallMemory(in.CallMemory, in.FullCoreDiagnostics); err != nil {
		return nil, err
	}
	stage := NewReferenceStage(ReferenceStageConfig{
		Pool:           in.Pool,
		Timeout:        in.CollectTimeout,
		Recorder:       in.Recorder,
		ProcessingGate: r.processing,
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
		read.WithProjectors(projectors),
	}
	if in.FullCoreDiagnostics {
		readOptions = append(readOptions, read.WithFullCoreDiagnostics())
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

// The projector registry binds the runtime-owned semantic projectors by the
// projector ID the specs declare. The binding lives outside the execution
// plans on purpose: a plan names its projector as a business identity —
// two methods sharing one observation shape share one ID, and a registry
// rename or alias cannot silently detach a method's projection — and this
// assembly decides what each ID resolves to, so internal/rpccall/methods stays clear of
// the projection and typed layers. A plan with an empty projector ID stays
// unprojected by name.

// projectionSchemas pairs each projector ID with the registered method whose
// official result schema the projection derives from. One ID per schema
// family: methods that share a result shape (both block methods) share the
// ID and the projector.
func projectionSchemas() []struct {
	id     string
	schema string
} {
	return []struct {
		id     string
		schema string
	}{
		{methods.ProjectorBlock, methods.MethodGetBlockByNumber},
		{methods.ProjectorReceipt, methods.MethodGetTransactionReceipt},
		{methods.ProjectorBlockReceipts, methods.MethodGetBlockReceipts},
		{methods.ProjectorTransaction, methods.MethodGetTransactionByHash},
		{methods.ProjectorLogs, methods.MethodGetLogs},
		{methods.ProjectorFeeHistory, methods.MethodFeeHistory},
		{methods.ProjectorSyncing, methods.MethodSyncing},
		{methods.ProjectorSimulateV1, methods.MethodSimulateV1},
	}
}

// buildProjectorRegistry assembles the observation projectors the default
// composition binds, keyed by the projector IDs the specs declare.
func buildProjectorRegistry() (map[string]adjudication.ObservationProjector, error) {
	projectors := map[string]adjudication.ObservationProjector{
		methods.ProjectorScalarStandard: fieldprojection.ScalarStandardProjector(),
	}
	for _, binding := range projectionSchemas() {
		projector, err := fieldprojection.NewSchemaProjector(binding.schema)
		if err != nil {
			return nil, fmt.Errorf("build %s projector: %w", binding.schema, err)
		}
		projectors[binding.id] = projector
	}
	return projectors, nil
}
