package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// ResolverKind names the resolution algorithm compiled for a method.
type ResolverKind string

const (
	ResolverStrict     ResolverKind = "strict"
	ResolverMedian     ResolverKind = "median"
	ResolverLocal      ResolverKind = "local"
	ResolverCallRevert ResolverKind = "call-revert"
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

	Resolver ResolverKind

	// Normalize is the standalone comparison-key function. Canonical execution
	// exposes it for diagnostics without invoking it. Encode, when set, is the
	// canonical value encoder. KeySource is the frozen three-state
	// declaration (rpc.RuleKeyCanonicalBytes | rpc.RuleKeyNormalizer | ""):
	// canonical-bytes pairs with WithCanonicalValue, normalizer-with-encoder
	// pairs with WithCanonicalObject, and an empty declaration has no
	// encoder (raw results, local and median sampling).
	Normalize func(json.RawMessage) (string, error)
	Encode    func(json.RawMessage) (json.RawMessage, error)
	KeySource string

	CompareKind string

	Reference ReferenceSpec
	Pending   PendingSpec

	// Prepare runs before reference establishment. Canonical processing owns
	// collected response admission and same-source dependency checks.
	Prepare        func(context.Context, rpc.Request) (rpc.Request, error)
	PrepareBounded func(context.Context, rpc.Request, adjudication.RequestLimits, *adjudication.ProcessingScope) (rpc.Request, error)

	// ProcessCanonical selects the processed-only execution contract. It
	// requires Strict and canonical-bytes, excludes raw Encode, preserves
	// the pending declaration, and leaves Normalize independently available.
	ProcessCanonical adjudication.CanonicalProcessor

	// ProcessChecked interprets an admitted response once, producing both its
	// standalone comparison key and the optional canonical delivery value.
	// Normalize and Encode remain independent raw-input offline capabilities.
	ProcessChecked adjudication.CheckedProcessor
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
