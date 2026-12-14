package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// PendingMode declares a method's pending handling at one position.
type PendingMode = adjudication.PendingMode

const (
	PendingNone    = adjudication.PendingNone
	PendingObserve = adjudication.PendingObserve
	PendingRefuse  = adjudication.PendingRefuse
)

// PendingSpec is one method's pending declaration.
type PendingSpec = adjudication.PendingSpec

// ReferenceShape names the request shape that can carry a moving tag.
type ReferenceShape = adjudication.ReferenceShape

const (
	ReferenceShapeNone           = adjudication.ReferenceShapeNone
	ReferenceShapeHashAt         = adjudication.ReferenceShapeHashAt
	ReferenceShapeHeightAt       = adjudication.ReferenceShapeHeightAt
	ReferenceShapeHeightFieldsAt = adjudication.ReferenceShapeHeightFieldsAt
)

// ReferenceSpec declares where a request can ride a moving tag. Declaring is
// all a method does: the aggregator establishes the reference through the
// reference stage on the invocation's frozen basis, and the plan rewrites
// from the established evidence. A zero spec needs no reference.
// See docs/design/codebase-topology.md.
type ReferenceSpec = adjudication.ReferenceSpec

// MethodSpec is the data form of one read method's contract: resolver, value
// domain, reference declaration, pending handling, workload shape, and hooks.
// Compile turns it into the read plan the runtime installs. Workload is a
// shared resource declaration, not a method-specific execution escape hatch;
// method-specific behavior continues to use the existing controlled seams.
type MethodSpec struct {
	ProjectReference func(rpc.ReferenceEvidence) (json.RawMessage, error)
	Method           string
	Workload         adjudication.WorkloadClass
	RequestFacts     func(rpc.Request) (adjudication.WorkloadFacts, error)
	Read             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, rpc.AdmissionCaller) (json.RawMessage, error)
	Bind             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, jsonsafe.Value, rpc.AdmissionCaller) error

	// Engine owns parsing, evaluation, and resolution. Its rule is the sole
	// declaration of comparison and delivery semantics.
	Engine adjudication.ReadEngine

	// Normalize is an optional offline comparison-key diagnostic. Execution
	// never invokes it or derives an engine from it.
	Normalize func(json.RawMessage) (string, error)

	Reference ReferenceSpec
	Pending   PendingSpec

	// Request validation and optional single-slot preparation run before
	// reference establishment.
	ValidateRequest func(context.Context, adjudication.RequestView) error
	PrepareParam    *adjudication.RequestParamPreparation
}

// SpecFor returns the registered spec for one method name. It is the lookup
// behind PlanFor and the coverage gates.
func SpecFor(method string) (MethodSpec, bool) {
	for _, spec := range Specs() {
		if spec.Method == method {
			return spec, true
		}
	}
	return MethodSpec{}, false
}

// PlanFor compiles the registered spec for one method. Tools and offline
// verifiers use it to run exactly the resolver the registry installs.
func PlanFor(method string) (adjudication.ReadPlan, error) {
	spec, ok := SpecFor(method)
	if !ok {
		return adjudication.ReadPlan{}, fmt.Errorf("methods: %s is not a registered read method", method)
	}
	return CompilePlan(spec)
}
