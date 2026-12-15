package methods

import (
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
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

// MethodSpec names a read plan at its declaration site. CompilePlan validates
// it before registration without duplicating its fields or execution hooks.
type MethodSpec = adjudication.ReadPlan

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
